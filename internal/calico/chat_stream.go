package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------- streaming

const (
	streamChatSlowInterval   = 700 * time.Millisecond
	streamChatFastInterval   = 36 * time.Millisecond
	streamChatWriteKeepalive = 1500 * time.Millisecond
)

func isStreamChatFastStatus(status string) bool {
	return status == "working" || status == "starting"
}

func isStreamChatFast(status string, tr *transcript, lastWrite, now time.Time) bool {
	if tr == nil {
		return false
	}
	if isStreamChatFastStatus(status) {
		return true
	}
	return !lastWrite.IsZero() && now.Sub(lastWrite) < streamChatWriteKeepalive
}

var (
	startupShellPromptRe      = regexp.MustCompile(`^(?:[\w.-]+@[\w.-]+[:\s][^\n]*?[$%#❯›>]|\[[^\]]+\][$%#]|[$%#❯›>])\s*(.*)$`)
	startupUnixShellPromptRe  = regexp.MustCompile(`^(?:[\w.-]+@[\w.-]+[:\s][^\n]*?[$%#❯›>]|\[[^\]]+\][$%#]|[$%#])\s*\S`)
	startupLaunchFlagsRe      = regexp.MustCompile(`(?:--dangerously-skip-permissions|--dangerously-bypass-approvals-and-sandbox|--full-auto|--ask-for-approval|--sandbox\b|model_reasoning_effort=|check_for_update_on_startup=|--allowedTools|--disallowedTools|--permission-mode|--append-system-prompt|--output-format|--input-format|--session-id|--resume\b|--auto-approve|--approve\b|\bcalico\s+_bridge\b)`)
	startupCLIBinRe           = regexp.MustCompile(`^(?:(?:env|exec|nohup|cd\s+(?:'[^']*'|"[^"]*"|\S+)\s*&&)\s+)*(?:[A-Z_][A-Z0-9_]*=(?:'[^']*'|"[^"]*"|\S+)\s+)*(?:~?/[\w./-]+/)?(?:claude|codex|gemini|agy|antigravity|cursor-agent|cursor|doubao|pi|omp|oh-my-pi|calico)\b`)
	startupLaunchContRe       = regexp.MustCompile(`^(?:--?[\w-]+|['"\x60,/]|Bash\(|Read\b|Edit\b|Write\b|Grep\b|Glob\b)`)
	startupTrustPromptRe      = regexp.MustCompile(`(?i)(?:do you trust (?:the (?:files|contents) (?:in|of) )?this (?:folder|directory|workspace|project)|trust this (?:folder|directory|workspace|project)|yes,\s*(?:i\s+)?trust\s+this\s+folder|hooks\s+need\s+review|continue\s+without\s+trusting|quick safety check|do you want to (?:proceed|continue|allow|trust)|press enter to (?:continue|confirm)|enter to confirm|信任此文件夹|是否信任|确认继续|按回车继续)`)
	startupShellErrRe         = regexp.MustCompile(`(?i)(?:\b(?:command not found|no such file or directory|permission denied|exec format error|cannot execute|segmentation fault|cannot find module)\b|\bexited with code [1-9]\d*\b|^panic:|^traceback \(most recent call last\)|^(?:syntax|reference|type)error\s*:)`)
	startupShellInitLineRe    = regexp.MustCompile(`(?i)^(?:-?(?:ba|z|da|k|c|tc|fi)?sh:\s+|last login:\s)`)
	startupShellRCNoiseRe     = regexp.MustCompile(`(?i)^-?(?:ba|z|da|k|c|tc|fi)?sh:\s+(?:(?:[^:\s]*[/\\])?(?:\.(?:bash_profile|bash_aliases|bashrc|profile|zshrc|zprofile|zshenv|zlogin)|/etc/(?:profile(?:\.d/\S+)?|bash\.bashrc|bashrc|zshrc)):|(?:line\s+\d+:\s+)?(?:dircolors|mesg|tput|stty|compinit|complete|bind|shopt|locale|fortune|neofetch|fastfetch|direnv|starship|oh-my-posh|zoxide)\s*:\s*(?:command not found|no such file or directory)|command not found:\s*(?:dircolors|mesg|tput|stty|compinit|complete|bind|shopt|locale|fortune|neofetch|fastfetch|direnv|starship|oh-my-posh|zoxide)\b)`)
	startupBannerLineRe       = regexp.MustCompile(`(?i)^(?:claude code|>?_?\s*openai codex|gemini cli|antigravity|cursor agent|welcome to |loading\b|initializing\b|booting\b|starting\b|connecting\b|[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏]\s|\?\s*for shortcuts|shift\+tab)`)
	startupBootSpinnerLineRe  = regexp.MustCompile(`(?i)^[\x{2801}-\x{28ff}]\s*(?:loading|initializing|booting|starting|connecting|launching)\b`)
	startupAgentActivityRe    = regexp.MustCompile(`(?i)(?:^[○●]\s*(?:thought\s+for\s+\d|thinking\b|ran\s+(?:\d+\s+)?commands?\b|ran\s+\(|running\s+command|explored\s+\d+\s+files?\b|edited\s+\d+\s+files?\b|read\s+\d+\s+files?\b|searched\b)|(?:^|[\s·•第])\d+/\d+\s*(?:steps?\b|步)|\bctrl\+o\s+to\s+expand\b)`)
	startupArtLineRe          = regexp.MustCompile(`^[\s█▀▄▌▐░▒▓╔╗╚╝═║╭╮╰╯─━│┃┌┐└┘├┤┬┴┼·•~\x{2800}-\x{28ff}]+$`)
	startupZeroErrRe          = regexp.MustCompile(`(?i)\b0\s+errors?\b`)
	startupDetailQuotedFlagRe = regexp.MustCompile(`['"]--[A-Za-z][A-Za-z0-9_-]*(?:=[^'"]*)?['"]`)
	startupDetailFlagKVRe     = regexp.MustCompile(`(^|[\s(\[])(?:--[A-Za-z][A-Za-z0-9_-]*(?:=(?:'[^']*'|"[^"]*"|[^\s,;)'"]+)|\s+(?:'[^']*'|"[^"]*"))|--(?:api-key|token|auth-token|access-token|refresh-token|secret|password|passwd|key|header|allowedTools|disallowedTools|append-system-prompt|system-prompt|permission-mode|approval-mode|sandbox|ask-for-approval|output-format|input-format|session-id|resume|model|config|cwd|dir|profile|proxy|base-url|endpoint|mcp-config)\s+[^\s:,;)'"]+|-[mcHpk]\s+(?:[A-Za-z0-9_.-]+=(?:'[^']*'|"[^"]*"|\S+)|'[^']*'|"[^"]*"|[^\s:,;)'"]+))`)
	startupDetailFlagBareRe   = regexp.MustCompile(`(^|[\s(\[])--[A-Za-z][A-Za-z0-9_-]*`)
	startupDetailEnvSecRe     = regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:API_?KEY|TOKEN|SECRET|PASS(?:WORD)?|CREDENTIAL|COOKIE)[A-Z0-9_]*)\s*=\s*(?:'[^']*'|"[^"]*"|[^\s,;)'"]+)`)
	startupDetailBasicRe      = regexp.MustCompile(`(?i)\b(basic\s+)([A-Za-z0-9+/=]{8,})`)
	startupDetailJWTRe        = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}(?:\.[A-Za-z0-9_-]+)?\b`)
	startupDetailCloudKeyRe   = regexp.MustCompile(`\b(?:AIza[0-9A-Za-z_-]{20,}|AKIA[0-9A-Z]{16})\b`)
	startupDetailURLCredRe    = regexp.MustCompile(`(https?://)[^\s/@'"]+(:[^\s/@'"]*)?@`)
	startupDetailURLQueryRe   = regexp.MustCompile(`(https?://[^\s?#'"]+)\?[^\s#'")]+`)
	startupDetailHomeUnixRe   = regexp.MustCompile(`(?:/[A-Za-z0-9._-]+)?/(?:home|Users)/[^/\s:'")]+`)
	startupDetailHomeWinRe    = regexp.MustCompile(`(?i)[A-Za-z]:\\Users\\[^\\\s:'")]+`)
	startupDetailUnixPathRe   = regexp.MustCompile(`(^|[\s'"(=,:])((?:~|/[A-Za-z0-9._~@+-]+)(?:/[A-Za-z0-9._~@+-]+)+/?)`)
	startupDetailWinPathRe    = regexp.MustCompile(`(^|[\s'"(=,:])((?:~(?:\\[^\\\s:'")]+)+|[A-Za-z]:(?:\\[^\\\s:'")]+){2,})\\?)`)
	startupDetailEmptyWrapRe  = regexp.MustCompile(`(?:\(\s*\)|\[\s*\]|''|"")`)
	startupDetailColonGapRe   = regexp.MustCompile(`\s+([,:;])`)
)

const startupErrorDetailMaxRunes = 160

func hasHardStartupErrorPrefix(line string) bool {
	t := strings.TrimSpace(line)
	for _, p := range []string{"✗", "✘", "■"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func isStartupLaunchCmdLine(ln string) bool {
	body := ln
	if m := startupShellPromptRe.FindStringSubmatch(ln); len(m) > 1 {
		body = strings.TrimSpace(m[1])
	}
	if body != "" && startupCLIBinRe.MatchString(body) {
		return true
	}
	if !startupLaunchFlagsRe.MatchString(ln) {
		return false
	}
	lead := trimWorkerErrorLine(ln)
	if startupShellErrRe.MatchString(ln) ||
		(lead != "" && (startupShellErrRe.MatchString(lead) || workerSummaryLeadRe.MatchString(lead))) ||
		hasHardStartupErrorPrefix(ln) {
		return false
	}
	return true
}

func matchStartupErrorLine(ln, lead string) (bool, string) {
	if ln == "" {
		return false, ""
	}
	if startupShellErrRe.MatchString(ln) {
		if lead != "" {
			return true, lead
		}
		return true, ln
	}
	if lead != "" && startupShellErrRe.MatchString(lead) {
		return true, lead
	}
	if lead != "" && strings.HasPrefix(lead, "{") && hasExplicitErrorPrefix(ln) {
		if extracted, ok := extractCodexJSONError(lead); ok {
			return true, extracted
		}
	}
	if lead != "" && workerSummaryLeadRe.MatchString(lead) {
		return true, lead
	}
	if strings.HasPrefix(ln, "⚠") && lead != "" && workerQuotaRe.MatchString(lead) && !startupZeroErrRe.MatchString(ln) {
		return true, lead
	}
	if hasHardStartupErrorPrefix(ln) && lead != "" && !startupZeroErrRe.MatchString(ln) {
		return true, lead
	}
	return false, ""
}

// sanitizeStartupErrorDetail produces a single-line, redacted summary (<=160
// runes) of a startup error line with CLI flags, credentials/tokens, URL
// secrets, and sensitive directory prefixes removed.
func sanitizeStartupErrorDetail(raw string) string {
	s := stripANSI(raw)
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = trimWorkerErrorLine(s)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "{") {
		if extracted, ok := extractCodexJSONError(s); ok {
			s = extracted
		}
	}
	// Strip CLI flags and launch arguments (including quoted/key-value forms).
	s = startupDetailQuotedFlagRe.ReplaceAllString(s, " ")
	s = startupDetailFlagKVRe.ReplaceAllString(s, "${1}")
	s = startupDetailFlagBareRe.ReplaceAllString(s, "${1}")
	// Redact credentials, env secrets, tokens, and URL query/userinfo.
	s = startupDetailURLCredRe.ReplaceAllString(s, "${1}")
	s = startupDetailURLQueryRe.ReplaceAllString(s, "${1}")
	s = startupDetailEnvSecRe.ReplaceAllString(s, "${1}=[REDACTED]")
	s = redactPluginText(nil, s)
	s = startupDetailBasicRe.ReplaceAllString(s, "${1}[REDACTED]")
	s = startupDetailJWTRe.ReplaceAllString(s, "[REDACTED]")
	s = startupDetailCloudKeyRe.ReplaceAllString(s, "[REDACTED]")
	// Shorten user home prefixes and deep filesystem paths to …/<basename>.
	s = startupDetailHomeUnixRe.ReplaceAllString(s, "~")
	s = startupDetailHomeWinRe.ReplaceAllString(s, "~")
	s = startupDetailUnixPathRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := startupDetailUnixPathRe.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		prefix, p := sub[1], sub[2]
		trimmed := strings.TrimRight(p, "/")
		idx := strings.LastIndexByte(trimmed, '/')
		if idx < 0 || idx+1 >= len(trimmed) {
			return prefix + "…"
		}
		return prefix + "…/" + trimmed[idx+1:]
	})
	s = startupDetailWinPathRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := startupDetailWinPathRe.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		prefix, p := sub[1], sub[2]
		trimmed := strings.TrimRight(p, `\`)
		idx := strings.LastIndexByte(trimmed, '\\')
		if idx < 0 || idx+1 >= len(trimmed) {
			return prefix + "…"
		}
		return prefix + "…/" + trimmed[idx+1:]
	})
	// Normalize residual spacing/empty wrappers and enforce single-line rune cap.
	s = startupDetailEmptyWrapRe.ReplaceAllString(s, " ")
	s = strings.Join(strings.Fields(s), " ")
	s = startupDetailColonGapRe.ReplaceAllString(s, "$1")
	s = strings.TrimSpace(s)
	if len([]rune(strings.Trim(s, " \t:-–—·•,;()[]'\""))) < 2 {
		return ""
	}
	return clipRunes(s, startupErrorDetailMaxRunes)
}

func isStartupShellPreLaunchLine(rl string) bool {
	ln := strings.TrimSpace(rl)
	if ln == "" {
		return true
	}
	if m := startupShellPromptRe.FindStringSubmatch(ln); len(m) > 1 && strings.TrimSpace(m[1]) == "" {
		return true
	}
	return bareShellLineRe.MatchString(ln) || startupShellInitLineRe.MatchString(ln) || strings.ContainsAny(ln, "\ue0b0\ue0b2\ue0b4\ue0b6")
}

func isStartupLaunchResetBoundary(ln string, prevKept []string) bool {
	if len(prevKept) == 0 {
		return false
	}
	if startupUnixShellPromptRe.MatchString(ln) || startupLaunchFlagsRe.MatchString(ln) {
		return true
	}
	for _, prev := range prevKept {
		if !isStartupShellPreLaunchLine(prev) {
			return false
		}
	}
	return true
}

func isShellOnlyStartupError(ln, lead string) bool {
	if !(startupShellErrRe.MatchString(ln) || (lead != "" && startupShellErrRe.MatchString(lead))) {
		return false
	}
	if lead != "" && strings.HasPrefix(lead, "{") && hasExplicitErrorPrefix(ln) {
		if _, ok := extractCodexJSONError(lead); ok {
			return false
		}
	}
	if lead != "" && workerSummaryLeadRe.MatchString(lead) {
		return false
	}
	if hasHardStartupErrorPrefix(ln) && lead != "" && !startupZeroErrRe.MatchString(ln) {
		return false
	}
	return true
}

func isStartupAgentActivityLine(ln string) bool {
	if ln == "" {
		return false
	}
	lead := trimWorkerErrorLine(ln)
	if ok, _ := matchStartupErrorLine(ln, lead); ok {
		return false
	}
	if startupBootSpinnerLineRe.MatchString(ln) {
		return false
	}
	if activeInterruptRe.MatchString(ln) || brailleSpinnerRe.MatchString(ln) || startupAgentActivityRe.MatchString(ln) {
		return true
	}
	if activeGlyphSpinnerRe.MatchString(ln) {
		if completedSummaryRe.MatchString(ln) &&
			!strings.Contains(ln, "…") &&
			!strings.Contains(ln, "...") &&
			!strings.Contains(ln, "↓") {
			return false
		}
		return true
	}
	if strings.HasPrefix(ln, "•") || strings.HasPrefix(ln, "·") || strings.HasPrefix(ln, "*") {
		if _, meta, _ := splitCounters(ln); meta != "" {
			return true
		}
		if activeWorkingVerbRe.MatchString(ln) && (strings.Contains(ln, "…") || strings.Contains(ln, "...")) {
			return true
		}
	}
	return false
}

func isStartupAgentUILine(ln string) bool {
	if ln == "" {
		return false
	}
	return startupBannerLineRe.MatchString(ln) || idleFooterLineRe.MatchString(ln) || isStartupAgentActivityLine(ln)
}

func screenHasStartupActiveWork(screen string) bool {
	if strings.TrimSpace(screen) == "" || screenLooksLikeBareShell(screen) {
		return false
	}
	if screenLooksActivelyWorking(screen) || hasBackground(screen) {
		return true
	}
	for _, l := range bottomNonEmptyLines(screen, 15) {
		if gcActiveFooterRe.MatchString(l) || isStartupAgentActivityLine(l) {
			return true
		}
	}
	return false
}

// classifyStartupLog inspects raw terminal output captured before a worker's
// structured transcript appears. It filters out pre-launch shell profile/rc
// noise, shell prompts, and CLI launch command lines (e.g.
// --dangerously-skip-permissions --allowedTools ...) so startup flags or
// benign shell initialization output never trigger false alerts or leak as
// body text, and returns:
//   - bootOnly: true when only shell prompts, CLI launch commands, ASCII art,
//     or boot banners/spinners are present;
//   - alert: "prompt" | "auth" | "error" when an interactive trust/confirm
//     dialog, login/auth wall, or explicit startup error is detected;
//   - detail: single-line redacted error summary (<=160 runes) when alert=="error".
func classifyStartupLog(raw string) (bootOnly bool, alert, detail string) {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	rawLines := strings.Split(norm, "\n")
	var kept []string
	inLaunch := false
	var openQuote byte
	updateQuote := func(s string) {
		for i := 0; i < len(s); i++ {
			c := s[i]
			if openQuote == 0 {
				if c == '\'' || c == '"' {
					openQuote = c
				}
			} else if c == openQuote && (i == 0 || s[i-1] != '\\') {
				openQuote = 0
			}
		}
	}
	for _, rl := range rawLines {
		ln := strings.TrimSpace(rl)
		if ln == "" {
			inLaunch = false
			openQuote = 0
			continue
		}
		if isStartupLaunchCmdLine(ln) {
			if isStartupLaunchResetBoundary(ln, kept) {
				kept = kept[:0]
			}
			openQuote = 0
			updateQuote(ln)
			inLaunch = openQuote != 0 || strings.HasSuffix(ln, `\`) || strings.HasSuffix(ln, ",") || strings.HasSuffix(ln, "=") ||
				strings.Contains(ln, "--allowedTools") || strings.Contains(ln, "--append-system-prompt")
			continue
		}
		if inLaunch && !startupShellErrRe.MatchString(ln) && !startupTrustPromptRe.MatchString(ln) &&
			(openQuote != 0 || startupLaunchContRe.MatchString(ln) || startupLaunchFlagsRe.MatchString(ln)) {
			updateQuote(ln)
			if openQuote == 0 && !strings.HasSuffix(ln, `\`) && !strings.HasSuffix(ln, ",") && !strings.HasSuffix(ln, "=") {
				inLaunch = false
			}
			continue
		}
		inLaunch = false
		openQuote = 0
		if startupArtLineRe.MatchString(ln) && !brailleSpinnerRe.MatchString(ln) {
			continue
		}
		kept = append(kept, rl)
	}
	if len(kept) == 0 {
		return true, "", ""
	}
	body := strings.Join(kept, "\n")
	if _, ok := detectCLIAuthWall(body); ok {
		return false, "auth", ""
	}
	lastAgentUIIdx := -1
	lastActiveWorkIdx := -1
	lastTrustIdx := -1
	for i, rl := range kept {
		ln := strings.TrimSpace(rl)
		if startupTrustPromptRe.MatchString(ln) {
			lastTrustIdx = i
		}
		if isStartupAgentActivityLine(ln) {
			lastActiveWorkIdx = i
			lastAgentUIIdx = i
		} else if isStartupAgentUILine(ln) {
			lastAgentUIIdx = i
		}
	}
	if screenAsks(body) || (lastTrustIdx >= 0 && lastTrustIdx > lastActiveWorkIdx) {
		return false, "prompt", ""
	}
	bootOnly = true
	for i, rl := range kept {
		ln := strings.TrimSpace(rl)
		if startupShellRCNoiseRe.MatchString(ln) {
			continue
		}
		lead := trimWorkerErrorLine(ln)
		if ok, rawDetail := matchStartupErrorLine(ln, lead); ok {
			shellOnly := isShellOnlyStartupError(ln, lead)
			if i < lastActiveWorkIdx {
				bootOnly = false
				continue
			}
			if shellOnly && i < lastAgentUIIdx {
				continue
			}
			if shellOnly && lastActiveWorkIdx >= 0 && isToolOutputLine(rl) {
				bootOnly = false
				continue
			}
			return false, "error", sanitizeStartupErrorDetail(rawDetail)
		}
		if m := startupShellPromptRe.FindStringSubmatch(ln); len(m) > 1 && strings.TrimSpace(m[1]) == "" {
			continue
		}
		if bareShellLineRe.MatchString(ln) || startupBannerLineRe.MatchString(ln) || strings.ContainsAny(ln, "\ue0b0\ue0b2\ue0b4\ue0b6") {
			continue
		}
		bootOnly = false
	}
	return bootOnly, "", ""
}

// ctxReport is the context usage beside the composer: what the transcript last
// reported, Window only when the log itself names it; or for a self-built
// Claude pane, Claude's own latest report (Native: Used is the input
// it counts, Pct its share of a limit it doesn't name, Capacity the model's).
type ctxReport struct {
	Used        int     `json:"used"`
	Window      int     `json:"window,omitempty"`
	CompactedAt int64   `json:"compacted_at,omitempty"`
	Native      bool    `json:"native,omitempty"`
	Pct         float64 `json:"pct,omitempty"`
	Capacity    int     `json:"capacity,omitempty"`
}

// streamChat wraps an agent terminal as a conversation: structured messages
// from the agent's own transcript, plus a live card with what the terminal is
// showing right now (progress, or the question it is blocked on).
func (s *Server) streamChat(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	binding := r.URL.Query().Get("binding")
	sse, ok := newSSE(w)
	if !ok {
		return
	}
	cache := map[string]*transcript{}
	var (
		tr                    *transcript
		sl                    *statusLineCtx // Claude's own usage report, for a self-built Claude pane
		lastLive, lastLog     string
		lastAgentLogSig       string
		lastMeta              string
		lastKind              string
		nativeThread          string
		lastCtx               ctxReport
		agyUse                ctxUsage // Antigravity's usage: its database has it, not its log
		lastTasks             string   // the tasks its session proposes, as last sent
		lastTranscriptWriteAt time.Time
		kind, status          = "", "shell"
		beat                  = time.Now()
		nextPoll              time.Time
		ms                    msgSync
		timer                 *time.Timer
	)
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	send := func(ev string, v any) bool {
		b, _ := json.Marshal(v)
		beat = time.Now()
		return sse.send(ev, b) == nil
	}
	flushTranscript := func() bool {
		if tr == nil {
			return true
		}
		isInitial := lastLog == ""
		if isInitial {
			tr.openView()
			ms = msgSync{}
		}
		updated := tr.update()
		if nativeThread != "" {
			if plan := s.native.plan(nativeThread); plan != ms.livePlan {
				ms.livePlan, updated = plan, true
			}
		}
		if tr.setWriting(s.writings.of(id, tr.path, isStreamChatFastStatus(status), time.Now())) {
			updated = true
		}
		if updated && !isInitial {
			lastTranscriptWriteAt = time.Now()
		}
		if updated || isInitial {
			lastLog = "-"
			if p := ms.patch(tr); p != nil && !send("patch", p) {
				return false
			}
		}
		// A usage line (Codex token_count) shows no message, so it is
		// compared on its own rather than through updated.
		c := ctxReport{Used: tr.usage.Used, Window: tr.usage.Window, CompactedAt: tr.compactedAt}
		if tr.format == "agy" {
			c.Used, c.Window = agyUse.Used, agyUse.Window
		}
		if sl != nil {
			c = sl.report(c, time.Now())
		}
		if c != lastCtx {
			lastCtx = c
			return send("usage", c)
		}
		return true
	}
	for {
		now, news := time.Now(), s.writings.next()
		fullPoll := nextPoll.IsZero() || !now.Before(nextPoll)
		if !fullPoll { // another pane's news too: no poll for that
			if !flushTranscript() {
				return
			}
		} else {
			// Flush transcript updates BEFORE periodic herdr RPCs (agent.get / pane.read)
			// so slow RPC round-trips never block streaming text delivery.
			if tr != nil && lastLog != "" {
				if !flushTranscript() {
					return
				}
			}
			prevStatus := status
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			at := time.Now()
			if s.sup != nil {
				at = s.sup.now()
			}
			var info struct {
				Agent agentDetail `json:"agent"`
			}
			p := s.personalByID(id)
			var err error
			if strings.HasPrefix(id, "local-") {
				if p == nil || binding != "" && binding != p.Binding {
					cancel()
					send("gone", map[string]any{"error": "会话已关闭或更换"})
					return
				}
				binding = p.Binding
			} else {
				err = s.herdr.Call(ctx, "agent.get", map[string]any{"target": id}, &info)
			}
			kind, status = "", "shell"
			if p != nil {
				kind, status, nativeThread = p.Kind, p.Status, p.Session
				if len(s.nativeCodexQuestions(id)) > 0 {
					status = workerStatusBlocked
				}
				if tr == nil {
					tr = s.personalTranscript(*p)
				}
			} else if err == nil && info.Agent.Agent != nil {
				kind, status = *info.Agent.Agent, info.Agent.Status
				lastKind = kind
				// herdr says "idle" while a startup dialog is up (Codex's hooks
				// review, a folder trust); the header already shows it as needing
				// you, and the card with its choices belongs here too.
				if status == "idle" && s.herdr.idleButAsking(ctx, id) {
					status = "blocked"
				}
			} else if err == nil {
				if knownKind, knownStatus, ok := s.knownAgentPane(id); ok {
					kind, status = knownKind, knownStatus
					lastKind = kind
					if status == "idle" && s.herdr.idleButAsking(ctx, id) {
						status = "blocked"
					}
				}
			} else if err != nil {
				if _, e := s.herdr.Read(ctx, id, "visible", "text", 1); e != nil {
					cancel()
					send("gone", map[string]any{"error": e.Error()})
					return
				}
				// Transient agent.get RPC failure while the pane is still alive:
				// keep the previously detected agent kind or known worker kind
				// instead of falsely downgrading meta to status:"shell".
				if lastKind != "" {
					kind, status = lastKind, "working"
				} else if knownKind, knownStatus, ok := s.knownAgentPane(id); ok {
					kind, status = knownKind, knownStatus
					lastKind = kind
				}
			}
			silenced, displayStatus, waitsFor := false, status, ""
			if s.sup != nil && p == nil {
				obs := liveAgent{Pane: id, Name: deref(info.Agent.Name), Status: status}
				if session := info.Agent.Session; session != nil {
					obs.Session = sessionID(session.Kind, session.Value)
				}
				if display, ok := s.sup.workerPaneDisplay(obs, at, s.sup.now()); ok {
					status, silenced, displayStatus, waitsFor = display.status, display.askSilenced, display.display, display.blockedKind
				}
			}
			if !silenced && s.agentAskOf(id) != nil {
				status, displayStatus = "blocked", "blocked"
			}
			if isStreamChatFastStatus(prevStatus) && !isStreamChatFastStatus(status) && tr != nil {
				lastTranscriptWriteAt = time.Now()
			}

			if err == nil && info.Agent.Agent != nil && kind != "" {
				if next := s.transcriptFor(id, id, info.Agent, cache); next != tr && (next != nil || s.codexTitleLeft(id, tr)) {
					hadPrev := tr != nil
					tr, lastLog, lastAgentLogSig, sl = next, "", "", nil
					if tr != nil {
						sl = s.statusLineFor(id, tr)
					}
					lastCtx = ctxReport{} // the viewer drops its usage on reset
					lastTasks = ""        // it drops the previous list of proposals too
					lastTranscriptWriteAt = time.Time{}
					if hadPrev && !send("reset", map[string]any{}) {
						cancel()
						return
					}
				}
			}
			if tr != nil && tr.format == "agy" {
				agyUse = contextUsage(tr.path, tr.format, 0)
			}
			meta := kind + "|" + status + "|" + boolStr(tr != nil)
			if meta != lastMeta {
				lastMeta = meta
				detail := map[string]any{"kind": kind, "status": status, "structured": tr != nil}
				if p != nil {
					detail["binding"], detail["session"] = binding, p.Session
				}
				if !send("meta", detail) {
					cancel()
					return
				}
			}
			var detectRead bool
			var detectText string
			readDetection := func() (string, bool) {
				if p != nil {
					return "", false
				}
				if detectRead {
					return detectText, true
				}
				res, e := s.herdr.Read(ctx, id, "detection", "text", 0)
				if e != nil {
					return "", false
				}
				detectRead = true
				detectText = res.Text
				return detectText, true
			}

			if tr != nil {
				if !flushTranscript() {
					cancel()
					return
				}
			} else if p != nil {
				if lastAgentLogSig == "" {
					lastAgentLogSig = "ready"
					if !send("log", map[string]any{"ready": true}) {
						cancel()
						return
					}
				}
			} else if (status == "idle" || status == "done") && s.codexTitlePending(id) {
				// Its log is known in a moment: till then neither an empty session nor a failed start.
			} else if kind != "" {
				// Known agent/worker without a structured transcript yet: if the
				// session is already idle/done at an interactive prompt without an
				// auth wall, treat it as ready and waiting for the first message;
				// if it is already actively working in its TUI (without an auth
				// wall or interactive prompt), suppress stale startup errors;
				// otherwise classify startup alerts server-side and emit structured
				// status only — never stream raw terminal text into the chat feed.
				if res, e := s.startupLog(ctx, id, kind); e == nil {
					var ready, bootOnly bool
					var alert, detail string
					if (status == "idle" || status == "done") && screenLooksIdle(res.Text) {
						if _, authWall := detectCLIAuthWall(res.Text); !authWall {
							ready = true
						}
					}
					if !ready {
						if status == "working" {
							checkText := res.Text
							if dt, ok := readDetection(); ok && strings.TrimSpace(dt) != "" {
								checkText = dt
							}
							if screenHasStartupActiveWork(checkText) {
								if _, authWall := detectCLIAuthWall(checkText); authWall {
									alert = "auth"
								} else if screenAsks(checkText) {
									alert = "prompt"
								}
							} else {
								bootOnly, alert, detail = classifyStartupLog(res.Text)
							}
						} else {
							bootOnly, alert, detail = classifyStartupLog(res.Text)
						}
					}
					sig := boolStr(ready) + "|" + boolStr(bootOnly) + "|" + alert + "|" + detail
					if sig != lastAgentLogSig {
						lastAgentLogSig = sig
						payload := map[string]any{"text": "", "alert": alert}
						if ready {
							payload["ready"] = true
						}
						if bootOnly {
							payload["boot_only"] = true
						}
						if detail != "" {
							payload["detail"] = detail
						}
						if !send("log", payload) {
							cancel()
							return
						}
					}
				}
			} else if res, e := s.herdr.Read(ctx, id, "recent_unwrapped", "text", 400); e == nil && res.Text != lastLog {
				// Plain shell pane: keep raw terminal log fallback unchanged.
				lastLog = res.Text
				bootOnly, alert, detail := classifyStartupLog(res.Text)
				payload := map[string]any{"text": res.Text}
				if bootOnly {
					payload["boot_only"] = true
				}
				if alert != "" {
					payload["alert"] = alert
				}
				if detail != "" {
					payload["detail"] = detail
				}
				if !send("log", payload) {
					cancel()
					return
				}
			}

			// Live card: progress while working, the question while blocked,
			// the showing the to-do queue has (dialogOf).
			live := map[string]any{"status": status, "display_status": displayStatus}
			if status == "blocked" {
				if silenced {
					live["ask_silenced"] = true
					live["asking"] = false
				} else if a, told := s.dialogOf(id, kind, func() (*Approval, bool) {
					dt, ok := readDetection()
					if !ok {
						return nil, false
					}
					if a, ok := screenAsk(dt); ok {
						return &a, true
					}
					return nil, true
				}); told {
					live["asking"] = a != nil
					if a != nil {
						live["approval"] = a
						// A node has no main assistant and can't say who answers: its Hub's state does.
						if waitsFor = cmp.Or(a.Kind, waitsFor); waitsFor != "" || !s.node {
							live["blocked_kind"] = waitsFor
						}
					}
				}
			}
			if p != nil && len(s.threads.waiting(p.Session)) != 0 || p == nil && status != "shell" && s.threads.waits(id) {
				live["send_now"] = true
			}
			if p != nil && status == "working" {
				live["meta"], live["thinking"] = s.native.ran(p.Session) // no screen to read it off
			} else if status == "working" && err == nil && info.Agent.Agent != nil {
				if dt, ok := readDetection(); ok {
					live["tail"], live["meta"], live["thinking"] = activityLine(dt)
					if sendNowKeys(kind, dt) != nil {
						live["send_now"] = true
					}
					if kind == "claude" && tr != nil && len(tr.queued) > 0 && claudeQueueShown(dt) {
						live["withdraw"] = true
					}
				}
			}
			cancel()
			if b, _ := json.Marshal(live); string(b) != lastLive {
				lastLive = string(b)
				if sse.send("live", b) != nil {
					return
				}
				beat = time.Now()
			}
			if kind == "claude" && s.herdr.Born(id) {
				session := "" // as herdr names it, its log there yet or not, else the open log's
				if a := info.Agent.Session; a != nil {
					session = sessionID(a.Kind, a.Value)
				}
				if session == "" && tr != nil && tr.format == "claude" {
					session = claudeSessionID(tr.path)
				}
				if b, _ := json.Marshal(s.tasksShown(id, session)); string(b) != lastTasks {
					lastTasks = string(b)
					if sse.send("tasks", b) != nil {
						return
					}
					beat = time.Now()
				}
			}
			nextPoll = time.Now().Add(streamChatSlowInterval)
		}

		if time.Since(beat) > 15*time.Second {
			sse.comment()
			beat = time.Now()
		}
		wait := time.Until(nextPoll)
		if isStreamChatFast(status, tr, lastTranscriptWriteAt, time.Now()) && wait > streamChatFastInterval+5*time.Millisecond {
			wait = streamChatFastInterval
		}
		if wait <= 0 {
			select {
			case <-r.Context().Done():
				return
			default:
				continue
			}
		}
		if timer == nil {
			timer = time.NewTimer(wait)
		} else {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(wait)
		}
		select {
		case <-r.Context().Done():
			return
		case <-news:
		case <-timer.C:
		}
	}
}

// Herdr can leave a scrollback read unanswered while agent.prompt types
// into an idle Claude. Keep looking for login and trust prompts, but don't
// hold off the next transcript lookup for the full RPC deadline.
func (s *Server) startupLog(ctx context.Context, id, kind string) (ReadResult, error) {
	if kind == "claude" && isHubLocalPane(id) && s.herdr.Born(id) {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 150*time.Millisecond)
		defer cancel()
	}
	return s.herdr.Read(ctx, id, "recent_unwrapped", "text", 400)
}

func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// lastMessage returns the agent's latest reply (or its screen), for the hub's
// worker summaries. When since_ms or after_turn is supplied, only assistant
// messages produced after that baseline are returned (and old terminal screen
// lines are never substituted for missing new output).
func (s *Server) lastMessage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var base workerTurnBaseline
	if rawSince := strings.TrimSpace(r.URL.Query().Get("since_ms")); rawSince != "" {
		if ms, err := strconv.ParseInt(rawSince, 10, 64); err == nil && ms > 0 {
			base.deliveredAt = time.UnixMilli(ms)
		}
	}
	if afterTurn := strings.TrimSpace(r.URL.Query().Get("after_turn")); afterTurn != "" {
		base.lastTurnID = afterTurn
	}
	if rawLastAt := strings.TrimSpace(r.URL.Query().Get("after_ms")); rawLastAt != "" {
		if ms, err := strconv.ParseInt(rawLastAt, 10, 64); err == nil && ms > 0 {
			base.lastAssistantAt = ms
		}
	}
	if rawActAt := strings.TrimSpace(r.URL.Query().Get("after_activity_ms")); rawActAt != "" {
		if ms, err := strconv.ParseInt(rawActAt, 10, 64); err == nil && ms > 0 {
			base.lastActivityAt = ms
		}
	}
	if rawCnt := strings.TrimSpace(r.URL.Query().Get("after_count")); rawCnt != "" {
		if n, err := strconv.Atoi(rawCnt); err == nil && n > 0 {
			base.msgCount = n
		}
	}
	if rawRawCnt := strings.TrimSpace(r.URL.Query().Get("after_raw_assistant")); rawRawCnt != "" {
		if n, err := strconv.Atoi(rawRawCnt); err == nil && n > 0 {
			base.rawAssistantCount = n
		}
	}

	var info struct {
		Agent agentDetail `json:"agent"`
	}
	if s.herdr.Call(r.Context(), "agent.get", map[string]any{"target": id}, &info) == nil {
		if info.Agent.Agent == nil || strings.TrimSpace(*info.Agent.Agent) == "" {
			if hintKind := strings.TrimSpace(r.URL.Query().Get("kind")); hintKind != "" {
				info.Agent.Agent = &hintKind
			}
		}
		if info.Agent.Session == nil {
			if hint := strings.TrimSpace(r.URL.Query().Get("session")); hint != "" && !strings.ContainsAny(hint, "/*?[") {
				info.Agent.Session = &struct {
					Kind  string `json:"kind"`
					Value string `json:"value"`
				}{Kind: "id", Value: hint}
			}
		}
		if tr := s.transcriptFor("last:"+id, id, info.Agent, map[string]*transcript{}); tr != nil {
			tr.update()
			msgs := tr.view()
			if text, turnID, startedAt, ok := selectAssistantAfterBaseline(msgs, base); ok {
				writeJSON(w, 200, map[string]any{
					"text":                text,
					"turn_id":             turnID,
					"started_at":          startedAt,
					"has_transcript":      true,
					"msg_count":           len(msgs),
					"user_count":          tr.userCount,
					"raw_assistant_count": tr.rawAssistantCount,
				})
				return
			}
			act := selectTurnActivityAfterBaseline(msgs, tr, base)
			if base.active() || tr.lastBackgroundRaw > tr.lastForegroundRaw || act.hasActivity {
				writeJSON(w, 200, map[string]any{
					"text":                "",
					"stale":               true,
					"has_transcript":      true,
					"has_activity":        act.hasActivity,
					"has_user_turn":       act.hasUserTurn,
					"thought_count":       act.thoughts,
					"tool_count":          act.tools,
					"ask_count":           act.asks,
					"raw_assistant":       act.rawAssistant,
					"last_tool":           act.lastTool,
					"last_interim":        act.lastInterim,
					"activity_at":         act.latestAt,
					"activity_turn_id":    act.latestTurnID,
					"msg_count":           act.msgCount,
					"user_count":          act.userCount,
					"raw_assistant_count": act.rawAssistantCount,
				})
				return
			}
		}
	}
	if base.active() {
		writeJSON(w, 200, map[string]any{"text": "", "stale": true})
		return
	}
	if res, err := s.herdr.Read(r.Context(), id, "detection", "text", 0); err == nil {
		writeJSON(w, 200, map[string]any{"text": tailLines(res.Text, 14)})
		return
	}
	writeJSON(w, 404, map[string]any{"error": "pane not found"})
}

// paneAsk: the dialog a pane is showing, if any, with its showing
// (dialogNow), so it can be answered from Calico's conversation without
// opening the pane.
func (s *Server) paneAsk(w http.ResponseWriter, r *http.Request) {
	pane := r.PathValue("id")
	a, err := s.dialogNow(r.Context(), pane, s.paneKind(pane))
	if err != nil {
		fail(w, err)
		return
	}
	if a == nil {
		writeJSON(w, 200, map[string]any{"asking": false})
		return
	}
	status := workerStatusBlocked
	if s.agentAskOf(pane) != nil { // the assistant hears only of a worker herdr calls blocked
		_, status, _ = s.knownAgentPane(pane)
	}
	d, _ := s.sup.workerPaneDisplay(liveAgent{Pane: pane, Status: status}, time.Time{}, time.Now())
	writeJSON(w, 200, map[string]any{"asking": true, "approval": a, "blocked_kind": cmp.Or(a.Kind, d.blockedKind)})
}

// claudeAnswers gives m's questions the answers Claude Code recorded for them:
// {"answers": {question: answer}, "annotations": {question: {"notes": ...}}},
// an answer of several picks a list or joined already. A record with more words
// than those leaves them be: the result's own text, all of it, shows instead.
func (m *Message) claudeAnswers(result json.RawMessage) {
	var r map[string]json.RawMessage
	var answers map[string]json.RawMessage
	var notes map[string]struct {
		Notes string `json:"notes"`
	}
	if json.Unmarshal(result, &r) != nil || json.Unmarshal(r["answers"], &answers) != nil {
		return
	}
	for k, v := range r {
		var words string
		if k != "questions" && k != "answers" && k != "annotations" && json.Unmarshal(v, &words) == nil && strings.TrimSpace(words) != "" {
			return
		}
	}
	json.Unmarshal(r["annotations"], &notes)
	qa := slices.Clone(m.QA) // grouped copies of m share the one it has
	for q, v := range answers {
		var one string
		var picks []string
		if json.Unmarshal(v, &one) != nil && json.Unmarshal(v, &picks) == nil {
			one = strings.Join(picks, "、")
		}
		for i := range qa {
			if qa[i].Question == strings.TrimSpace(q) {
				qa[i].Answer = strings.TrimSpace(one + "\n" + notes[q].Notes)
			}
		}
	}
	m.QA = qa
}

// askOf turns a question to the human into an ask item: Claude's
// AskUserQuestion, Codex's request_user_input / request_user_input_async, or
// the Claude app's end-of-turn box (its wrap_up tool, whose buttons just send
// their label back as the human's reply).
func askOf(name string, raw json.RawMessage) *Message {
	// Codex function_call.arguments is commonly a JSON-encoded string ("{...}").
	var encoded string
	if json.Unmarshal(raw, &encoded) == nil {
		if trimmed := strings.TrimSpace(encoded); strings.HasPrefix(trimmed, "{") {
			raw = json.RawMessage(trimmed)
		}
	}
	switch {
	case name == "AskUserQuestion",
		name == "request_user_input",
		name == "message_user:request_user_input",
		name == "request_user_input_async",
		name == "message_user:request_user_input_async":
		var in struct {
			Questions []struct {
				askedID
				Question string            `json:"question"`
				Title    string            `json:"title"`
				Header   string            `json:"header"`
				Options  []json.RawMessage `json:"options"`
			} `json:"questions"`
		}
		if json.Unmarshal(raw, &in) != nil || len(in.Questions) == 0 {
			return nil
		}
		var qs []string
		m := &Message{Kind: "ask", Name: name}
		for _, q := range in.Questions { // a blank one keeps its place: answers go by it
			txt := orStr(strings.TrimSpace(q.Question), strings.TrimSpace(q.Title))
			if txt != "" {
				qs = append(qs, txt)
			}
			m.QA, m.asked = append(m.QA, askQA{Question: txt}), append(m.asked, q.askedID)
		}
		if len(qs) == 0 {
			return nil
		}
		m.Text = strings.Join(qs, "\n")
		if len(in.Questions) == 1 {
			for _, rawOpt := range in.Questions[0].Options {
				var s string
				if json.Unmarshal(rawOpt, &s) == nil {
					if s = strings.TrimSpace(s); s != "" {
						m.Options = append(m.Options, s)
					}
					continue
				}
				var obj struct {
					Label string `json:"label"`
					Title string `json:"title"`
					Text  string `json:"text"`
				}
				if json.Unmarshal(rawOpt, &obj) == nil {
					if lbl := orStr(strings.TrimSpace(obj.Label), orStr(strings.TrimSpace(obj.Title), strings.TrimSpace(obj.Text))); lbl != "" {
						m.Options = append(m.Options, lbl)
					}
				}
			}
		}
		return m
	case strings.HasSuffix(name, "__wrap_up"):
		var in wrapCall
		if !toolArgs(raw, &in) || (in.Ask == "" && in.Recap == "") {
			return nil
		}
		if in.Ask == "" {
			return &Message{Kind: "ask", Name: "recap", Input: in.Recap} // where the turn left things
		}
		m := &Message{Kind: "ask", Name: "wrap_up", Text: in.Ask, Input: in.Recap, Blocked: in.Blocked}
		for _, a := range in.Actions {
			switch label := strings.TrimSpace(a.Label); {
			case slices.Contains(wrapApps, a.Action):
				m.Actions = append(m.Actions, wrapAction{Action: a.Action})
			case a.Action != "": // the Claude app's alone: it keeps its place, and the page only says it
				m.Actions = append(m.Actions, wrapAction{Label: label, Action: a.Action})
			case label != "" && !runsAsCommand(label): // a log's word sends words, never a command
				m.Options = append(m.Options, label)
				m.Actions = append(m.Actions, wrapAction{Label: label})
			}
		}
		return m
	}
	return nil
}

// promptText reads a queued prompt: a string, or blocks of text and images
// (imgs of them).
func promptText(raw json.RawMessage) (text string, imgs int) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, 0
	}
	var blocks []struct {
		Type   string      `json:"type"`
		Text   string      `json:"text"`
		Source imageSource `json:"source"`
	}
	json.Unmarshal(raw, &blocks)
	var out []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if bt := unwrapPastedContent(b.Text); !noise(bt) {
				out = append(out, bt)
			}
		case "image":
			out = append(out, imageToken(b.Source))
			imgs++
		}
	}
	return strings.Join(out, "\n"), imgs
}

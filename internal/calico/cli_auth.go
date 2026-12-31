package calico

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// cliAuthSpec describes how a human signs in to an underlying agent CLI in
// their terminal — distinct from signing in to Calico itself.
type cliAuthSpec struct {
	WebKind     string
	DisplayName string
	Bin         string
	LoginCmd    string
}

func cliAuthSpecFor(kind string) cliAuthSpec {
	k := strings.ToLower(strings.TrimSpace(kind))
	switch k {
	case "antigravity", "agy":
		// Antigravity CLI (v1.5+) rejects `agy auth login` (exit 2) and opens
		// its interactive sign-in flow when launched directly as `agy`.
		return cliAuthSpec{
			WebKind:     "antigravity",
			DisplayName: "Antigravity",
			Bin:         "agy",
			LoginCmd:    "agy",
		}
	case "claude":
		return cliAuthSpec{
			WebKind:     "claude",
			DisplayName: "Claude Code",
			Bin:         "claude",
			LoginCmd:    "claude auth login",
		}
	case "codex":
		return cliAuthSpec{
			WebKind:     "codex",
			DisplayName: "Codex",
			Bin:         "codex",
			LoginCmd:    "codex login",
		}
	case "cursor", "cursor-agent":
		return cliAuthSpec{
			WebKind:     "cursor",
			DisplayName: "Cursor",
			Bin:         "cursor-agent",
			LoginCmd:    "cursor-agent login",
		}
	case "pi":
		return cliAuthSpec{
			WebKind:     "pi",
			DisplayName: "Pi",
			Bin:         "pi",
			LoginCmd:    "pi",
		}
	case "omp", "oh-my-pi":
		return cliAuthSpec{
			WebKind:     "omp",
			DisplayName: "Oh My Pi",
			Bin:         "omp",
			LoginCmd:    "omp",
		}
	case "gemini":
		return cliAuthSpec{
			WebKind:     "gemini",
			DisplayName: "Gemini CLI",
			Bin:         "gemini",
			LoginCmd:    "gemini",
		}
	case "opencode":
		return cliAuthSpec{
			WebKind:     "opencode",
			DisplayName: "OpenCode",
			Bin:         "opencode",
			LoginCmd:    "opencode auth login",
		}
	case "doubao":
		return cliAuthSpec{
			WebKind:     "doubao",
			DisplayName: "Doubao",
			Bin:         "doubao",
			LoginCmd:    "doubao",
		}
	case windowsCodexKind:
		return cliAuthSpec{
			WebKind:     windowsCodexKind,
			DisplayName: "Windows Codex",
			Bin:         "codex.exe",
			LoginCmd:    "codex.exe login",
		}
	default:
		canon := kinds[k]
		if canon == "" {
			canon = k
		}
		name := agentNames[canon]
		if name == "" {
			name = kind
		}
		bin := binForKind(canon)
		if bin == "" {
			bin = canon
		}
		return cliAuthSpec{
			WebKind:     normalizeRouterWebKind(kind),
			DisplayName: name,
			Bin:         bin,
			LoginCmd:    bin,
		}
	}
}

// CLIAuthRequiredError reports that an underlying agent CLI stopped on an
// interactive sign-in screen or OAuth browser-wait prompt instead of becoming
// ready. Distinct from Calico's own web/device authentication.
type CLIAuthRequiredError struct {
	Kind    string
	Reason  string
	Rule    string
	Waiting bool
}

func (e *CLIAuthRequiredError) Error() string {
	if e == nil {
		return ""
	}
	spec := cliAuthSpecFor(e.Kind)
	reason := strings.TrimSpace(e.Reason)
	if reason == "" {
		reason = "not signed in"
	}
	return fmt.Sprintf("underlying %s CLI (%s) is not signed in: %s", spec.DisplayName, spec.Bin, reason)
}

// cliAuthWall holds a matched interactive CLI sign-in screen or OAuth wait.
type cliAuthWall struct {
	Reason  string
	Rule    string // normalized rule name for sanitized cross-session summaries
	Waiting bool   // true when stuck waiting on an OAuth browser redirect ("Signing in...")
}

const (
	cliAuthRuleOAuthWait     = "oauth_wait"
	cliAuthRuleLoginTimeout  = "login_timeout"
	cliAuthRuleLoginBanner   = "login_banner"
	cliAuthRuleLoginSelector = "login_selector"
	cliAuthRuleSignInChooser = "signin_chooser"
	cliAuthRuleNotLoggedIn   = "not_logged_in"
	cliAuthRuleGeneric       = "cli_auth_required"
)

// cliAuthDetectOptions carries session context for detectCLIAuthWallEx so
// prompts/triggers delivered by Calico itself never self-trigger auth detection.
type cliAuthDetectOptions struct {
	// IgnoreSpans holds recently delivered prompt/trigger payloads for this
	// pane; matching lines and hard-wrapped continuations are excluded.
	IgnoreSpans []string
	// AnchorAfterRouterPrompt skips lines up through the latest Calico router
	// prompt delivery marker/footer so only fresh CLI output is scanned.
	AnchorAfterRouterPrompt bool
	columns                 int
}

var (
	// Unambiguous CLI-level sign-in banners that never appear in ordinary tool
	// approval prompts or normal assistant replies.
	cliAuthBannerRe = regexp.MustCompile(`(?i)^(?:` +
		`welcome\s+to\s+the\s+antigravity\s+cli\.?\s+you\s+are\s+currently\s+not\s+signed\s+in|` +
		`you\s+are\s+(?:currently\s+)?not\s+(?:signed|logged)\s+in|` +
		`please\s+(?:sign|log)\s*in\s+to\s+(?:view|continue|use)|` +
		`launch\s+the\s+cli\s+without\s+arguments\s+to\s+sign\s+in|` +
		`(?:(?:cursor|codex|claude|gemini|opencode|pi|omp)\s+)?authentication\s+required\.?\s*[:：]?\s*(?:please\s+)?(?:visit\s+the\s+url\s+to\s+log\s*in|run\s+['"]?(?:claude\s+auth\s+login|codex\s+login|(?:cursor-)?agent\s+login|pi\s+auth\s+login|opencode\s+auth\s+login|gemini\s+auth\s+login)['"]?)|` +
		`omp\s+authentication\s+or\s+model\s+error\b.*(?:no\s+api\s+key|login\s+state)|` +
		`login\s+(?:reached\s+its\s+time\s+limit|timed?\s*out|expired)\b|` +
		`(?:your\s+)?(?:login|session|oauth\s+token)\s+(?:has\s+)?(?:expired|timed?\s*out|reached\s+its\s+time\s+limit)\b|` +
		`(?:not\s+(?:logged|signed)\s+in|invalid\s+api\s+key)\s*[·.:]\s*(?:please\s+)?(?:run|type|use)\s+(?:/login\b|['"]?(?:claude\s+auth\s+login|codex\s+login|(?:cursor-)?agent\s+login|pi\s+auth\s+login|opencode\s+auth\s+login)['"]?)|` +
		`(?:please\s+)?(?:run|type|use)\s+/login\b|` +
		`run\s+['"]?(?:claude\s+auth\s+login|codex\s+login|(?:cursor-)?agent\s+login|pi\s+auth\s+login|opencode\s+auth\s+login)['"]?|` +
		`no\s+providers?\s+(?:is\s+)?configured\b.*(?:opencode\s+auth\s+login|/login)|` +
		`no\s+api\s+key(?:\s+(?:found|configured|for|set))\b|` +
		`登录(?:超时|已?过期|已?失效|态已?(?:失效|过期)|状态已?(?:失效|过期)|二维码已?过期)|请(?:重新|先|扫码)登录|未登录[，,。.：:\s]+请(?:运行|执行|先|重新|扫码)?登录` +
		`)`)

	cliAuthDiagnosticPrefixRe = regexp.MustCompile(`(?i)^(?:(?:api\s+)?error\s*[:：]\s*|(?:rpc|grpc)\s+error\s+-?\d+\s*[:：]\s*)+`)

	// Paired cues for TUI login-method selectors (Antigravity, Claude Code, Codex, Cursor, Gemini, OpenCode, Pi, Oh My Pi).
	cliAuthSelectHeaderRe = regexp.MustCompile(`(?i)^(?:select\s+(?:a\s+)?(?:login|auth(?:entication)?)\s+method|choose\s+(?:a\s+)?(?:login|auth(?:entication)?)\s+method|choose\s+how\s+(?:you(?:'d|\s+would)?\s+(?:want|like)\s+to|to)\s+(?:sign\s+in|log\s*in|authenticate|use\s+(?:codex|claude|gemini|cursor|antigravity|opencode|pi|oh\s+my\s+pi|omp))|how\s+would\s+you\s+like\s+to\s+(?:sign\s+in|log\s*in|authenticate)|(?:sign|log)\s*in\s+to\s+(?:antigravity|claude|codex|cursor|gemini|opencode|pi|oh\s+my\s+pi|omp)|connect\s+a\s+provider|select\s+(?:a\s+)?provider\s+to\s+(?:log\s*in|sign\s+in|authenticate|connect))\b`)
	cliAuthChoicePrefixRe = regexp.MustCompile(`^(?:[❯›▸>●◉○◯]\s*\d+[.)]\s+|[❯›▸>●◉○◯]\s+|\d+[.)]\s+)`)
	cliAuthCursorPrefixRe = regexp.MustCompile(`^[❯›▸>●◉○◯]\s+`)
	cliAuthSelectOptionRe = regexp.MustCompile(`(?i)^(?:google\s+oauth|continue\s+with\s+google|use\s+enterprise\s+sso|use\s+a\s+google\s+cloud\s+project|use\s+gemini\s+api\s+key|claude\s+account(?:\s+with\s+subscription)?|claude\s+pro(?:/max)?|anthropic\s+console\s+account|sign\s+in\s+with\s+(?:chatgpt|api\s+key|device\s+code|google|oauth|browser|claude|anthropic|openai|github|cursor)|log\s*in\s+with\s+(?:google|chatgpt|oauth|browser|api\s+key|device\s+code)|use\s+(?:an?\s+)?(?:gemini\s+)?api\s+key|(?:manually\s+)?enter\s+(?:an?\s+|your\s+)?api\s+key|create\s+an?\s+api\s+key|provide\s+your\s+own\s+api\s+key|device\s+code|(?:use\s+)?vertex\s+ai)\b`)

	// Paired cues for Codex / Claude / Gemini welcome sign-in screens without a "Select login method" title.
	cliAuthWelcomeSignInRe = regexp.MustCompile(`(?i)^(?:sign\s+in\s+with\s+(?:chatgpt|google|oauth|browser)|log\s*in\s+with\s+google|claude\s+account(?:\s+with\s+subscription)?)\b`)
	cliAuthAPIKeyOptionRe  = regexp.MustCompile(`(?i)^(?:sign\s+in\s+with\s+(?:an?\s+)?api\s+key|sign\s+in\s+with\s+device\s+code|use\s+(?:an?\s+)?(?:gemini\s+)?api\s+key|(?:manually\s+)?enter\s+(?:an?\s+|your\s+)?api\s+key|create\s+an?\s+api\s+key|provide\s+your\s+own\s+api\s+key|device\s+code|anthropic\s+console\s+account)\b`)

	// Paired cues for an interactive OAuth / device-code browser-wait screen ("Signing in...
	// Your browser should open automatically. If not: https://.../oauth2/auth?...").
	cliAuthWaitingHeaderRe = regexp.MustCompile(`(?i)^(?:signing\s+in\b|opening\s+(?:your\s+)?browser\s+to\s+(?:sign|log)\s*in|opening\s+(?:the\s+)?(?:authentication|auth|sign[- ]?in|login)\s+page|waiting\s+for\s+(?:browser\s+)?(?:authentication|authorization|sign[- ]?in|login)|browser\s+didn'?t\s+open|your\s+browser\s+should\s+open\s+automatically|follow\s+these\s+steps\s+to\s+(?:sign|log)\s*in|open\s+this\s+link\s+in\s+your\s+browser|finish\s+signing\s+in\s+via\s+your\s+browser)`)
	cliAuthURLPrefixRe     = regexp.MustCompile(`(?i)^(?:https?://|(?:url|link|go\s+to|visit|open(?:\s+in\s+(?:your\s+)?browser)?)\s*[:：]\s*https?://)`)
	cliAuthOAuthURLRe      = regexp.MustCompile(`(?i)(?:https?://[^\s]*(?:/o/oauth2/auth|/oauth/authorize|/oauth2/auth|/device|accounts\.google\.com/o/oauth|claude\.ai/oauth|auth\.openai\.com|cursor\.com/login|authenticator\.cursor\.sh)|your\s+browser\s+should\s+open\s+automatically)`)

	// Standalone "Not logged in" / "Not signed in" paired with a CLI login hint.
	cliAuthSignedInRe  = regexp.MustCompile(`(?i)^(?:⎿\s*)?login\s+successful\b`)
	cliAuthNotLoggedRe = regexp.MustCompile(`(?i)^not\s+(?:logged|signed)\s+in[.:·]?$`)
	cliAuthLoginCueRe  = regexp.MustCompile(`(?i)^(?:(?:please\s+)?(?:(?:run|type|use)\s+['"]?)?(?:/login\b|claude\s+auth\s+login\b|codex\s+login\b|(?:cursor-)?agent\s+login\b|pi\s+auth\s+login\b|opencode\s+auth\s+login\b|doubao\s+login\b)|(?:please\s+)?(?:sign\s+in|log\s*in)\s+to\s+continue\b)`)

	// Paired cues for interactive account-verification walls (e.g. Antigravity /
	// Google account "Verification Required" modal or stderr gate). Standalone
	// URLs are gated through cliAuthURLPrefixRe + narrow Google account paths
	// and paired within maxVerifyCueLineGap raw lines of the header.
	cliAuthVerifyHeaderRe = regexp.MustCompile(`(?i)^(?:account\s+)?verification\s+required(?:\s+(?:to|before|for)\b|\s*[:：.!]|$)`)
	cliAuthVerifyCueRe    = regexp.MustCompile(`(?i)(?:verify\s+account\s*[:：]\s*https?://\S+|verify\s+your\s+account\s+(?:to\s+continue|in\s+(?:your\s+)?browser)\b|(?:account\s+)?verification\s+in\s+(?:your\s+)?browser\b)`)
	cliAuthVerifyURLRe    = regexp.MustCompile(`(?i)https?://(?:accounts\.google\.com/(?:signin|AccountChooser|ServiceLogin|v3/signin|challenge)(?:[/?#]\S*|$)|myaccount\.google\.com/\S+)`)

	// Timeout/expiry qualifier for mapping banner hits to login_timeout vs login_banner.
	cliAuthTimeoutRuleRe = regexp.MustCompile(`(?i)(?:time\s+limit|timed?\s*out|expired|登录(?:超时|已?过期|已?失效|态已?(?:失效|过期)|状态已?(?:失效|过期)|二维码已?过期))`)

	// Used to classify whether an auth RouterErrorView specifically represents
	// "underlying CLI not signed in yet" versus an expired token / 401.
	cliAuthNotSignedInRe = regexp.MustCompile(`(?i)(?:not\s+signed\s+in|not\s+logged\s+in|select\s+(?:a\s+)?(?:login|auth(?:entication)?)\s+method|choose\s+how\s+you\s+want\s+to\s+use|how\s+would\s+you\s+like\s+to\s+(?:sign\s+in|log\s*in|authenticate)|sign\s+in\s+with\s+chatgpt|connect\s+a\s+provider|signing\s+in\.\.\.|your\s+browser\s+should\s+open\s+automatically|launch\s+the\s+cli\s+without\s+arguments\s+to\s+sign\s+in|authentication\s+required\.?\s*(?:[:：]\s*)?(?:please\s+)?(?:visit|run)|(?s:(?:account\s+)?verification\s+required\b.*(?:verify|browser|account))|verify\s+your\s+account\s+(?:to\s+continue|in\s+(?:your\s+)?browser)|please\s+(?:sign|log)\s*in|(?:please\s+)?(?:run|type|use)\s+/login\b|(?:pi|opencode)\s+auth\s+login\b|(?:cursor-)?agent\s+login\b|no\s+api\s+key(?:\s+(?:found|configured|for|set))\b|login\s+(?:reached\s+its\s+time\s+limit|timed?\s*out|expired)\b|尚未登录|未登录|登录(?:超时|已?过期|已?失效|二维码已?过期)|请(?:重新|先|扫码)登录)`)
)

var (
	cliAuthCodeLineRe   = regexp.MustCompile(`^(?://|/\*|\*\s|\+|-\s|\d+\s*[:│|-]\s|["'\x60])`)
	cliAuthMenuChoiceRe = regexp.MustCompile(`^[❯›▸>●◉○◯]\s*\d+[.)]\s`)
	// Matches detector/test source code lines, regex literals with metacharacters,
	// grep/ripgrep file:line: output, and multi-alternation search patterns.
	cliAuthRegexSourceRe          = regexp.MustCompile(`(?:regexp\.MustCompile\(|\\s[+*?]|\\S[+*?]|\\b|\\d[+*?]|\\w[+*?]|\(\?[imsU-]*:|\(\?i\)|[^\s|]+\|[^\s|]+\|[^\s|]+)`)
	cliAuthGrepLineRe             = regexp.MustCompile(`^(?:[A-Za-z0-9_./-]+\.[A-Za-z0-9_+-]+:\d+(?::\d+)?[:-]|[A-Za-z0-9_./-]+/[A-Za-z0-9_./-]+:\d+[:-])`)
	cliAuthTriggerHdrRe           = regexp.MustCompile(`^#t\d+\s*·`)
	cliAuthWorkerRelayRe          = regexp.MustCompile(`(?i)^worker\s+\S+\s+(?:stopped\s+(?:because|on\s+an\s+)|is\s+blocked\s+on\s+a\s+dialog|failed(?:\s+to\s+start)?\s*:|finished\s+a\s+turn)`)
	cliAuthRelayMetaRe            = regexp.MustCompile(`(?i)(?:^\s*(?:[❯›>]\s*)?\[calico\]\s+\d+\s+new\s+event|^\s*report\s+from\s+\S+\s*:|^\s*local\s+collaboration\s+notes\b|^\s*\[approval_token:|^\s*quoted\s+context:|^\s*follow-ups?\s*\(|^\s*ref\s+#t\d+\s*:|\(screen:\s|\(summary:\s*rule=|\(this\s+is\s+the\s+cli\s+(?:login|account),\s*not\s+calico\s+itself\)|do\s+not\s+retry\s+\S+\s+or\s+answer\s+|this\s+is\s+the\s+underlying\s+.+\s+cli\s+\([^)]+\)\s+(?:login|account)\s+on\s+that\s+machine|你已登录\s*Calico，但底层|底层\s+.+\s+CLI（[^）]+）尚未登录)`)
	cliAuthRouterFootRe           = regexp.MustCompile("(?i)^use\\s+`[^`]*\\breply`\\s+only\\s+when\\s+the\\s+human\\s+needs\\s+a\\s+response\\b")
	cliAuthRouterFootStartRe      = regexp.MustCompile("(?i)^use\\s+`")
	cliAuthLegacyReplyFootRe      = regexp.MustCompile("(?i)^reply\\s+with\\s+`?(?:[^\\s`]+\\s+)?reply`?(?:\\b|[.\\s]|$)")
	cliAuthLegacyReplyFootStartRe = regexp.MustCompile(`(?i)^reply\s+with\b`)
	cliAuthLegacyFootTailRe       = regexp.MustCompile(`(?i)^\(usually\s*[≤<=]\s*\d+\s*chars?\s+for\s+plain\s+updates\)\.?$`)
	topLevelCalicoBatchHdrRe      = regexp.MustCompile(`^\[calico\]\s+\d+\s+new\s+events?\b`)
	cliAuthUnindentedLeadRe       = regexp.MustCompile(`(?i)^(?:signing\s+in\.{0,3}|opening\s+(?:your\s+)?browser\s+to\s+(?:sign|log)\s*in|opening\s+(?:the\s+)?(?:authentication|auth|sign[- ]?in|login)\s+page|waiting\s+for\s+(?:browser\s+)?(?:authentication|authorization|sign[- ]?in|login)|follow\s+these\s+steps\s+to\s+(?:sign|log)\s*in|open\s+this\s+link\s+in\s+your\s+browser|choose\s+(?:a\s+)?(?:login|auth(?:entication)?)\s+method|choose\s+how\s+(?:you(?:'d|\s+would)?\s+(?:want|like)\s+to|to)\s+(?:sign\s+in|log\s*in|authenticate|use\s+(?:codex|claude|gemini|cursor|antigravity|opencode|pi|oh\s+my\s+pi|omp))|how\s+would\s+you\s+like\s+to\s+(?:sign\s+in|log\s*in|authenticate)|(?:sign|log)\s*in\s+to\s+(?:antigravity|claude|codex|cursor|gemini|opencode|pi|oh\s+my\s+pi|omp)|connect\s+a\s+provider|sign\s+in\s+with\s+chatgpt)\b`)
	cliAuthUnindentedErrCodeRe    = regexp.MustCompile(`(?i)^(?:400|401|403|429|500|502|503|504|529)\s+(?:resource_exhausted|rate[\s_-]*limit(?:ed|_error|exceeded)?|too\s+many\s+requests|overloaded(?:_error)?|unauthori[sz]ed|unauthenticated|forbidden|permission_denied|failed_precondition|bad[\s_-]+gateway|service[\s_-]+unavailable|gateway[\s_-]+timeout|internal[\s_-]+server[\s_-]+error|unavailable)\b`)
	cliAuthNotLoggedLeadRe        = regexp.MustCompile(`(?i)^(?:not\s+logged\s+in|not\s+signed\s+in|please\s+sign\s+in|authentication\s+required)\b`)
	cliAuthStatusFooterRe         = regexp.MustCompile(`(?i)^\s*(?:\?\s*for shortcuts\b|.*%\s+left\b|.*shift\+tab\s+to\s+cycle\b|.*ask\s+codex\s+to\s+do\s+anything\b)`)
	cliAuthEscFooterRe            = regexp.MustCompile(`(?i)(?:\([^)]*\besc\s+to\s+(?:interrupt|cancel)\b|[·•]\s*esc\s+to\s+(?:interrupt|cancel)\b|^esc\s+to\s+(?:interrupt|cancel)(?:\s{2,}|\s*[·•]|$))`)
)

func isCodeOrDiffLine(s string) bool {
	return cliAuthCodeLineRe.MatchString(strings.TrimSpace(s))
}

func isDetectorSourceOrGrepLine(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	if cliAuthGrepLineRe.MatchString(t) || cliAuthRegexSourceRe.MatchString(t) {
		return true
	}
	// Tool invocation lines rendered with checkmark/cross prefixes (e.g. "✓ Bash: ...", "✗ Command: ...").
	if isToolCallHeaderLine(t) {
		return true
	}
	return false
}

func stripTopLevelPromptGlyph(raw string) (rest string, hadGlyph bool, ok bool) {
	if raw == "" || raw[0] == ' ' || raw[0] == '\t' {
		return "", false, false
	}
	t := strings.TrimSpace(raw)
	for _, g := range []string{"❯ ", "› ", "> "} {
		if strings.HasPrefix(t, g) {
			return strings.TrimSpace(strings.TrimPrefix(t, g)), true, true
		}
	}
	return t, false, true
}

func isLegacyRouterFooterLine(raw string) bool {
	rest, _, ok := stripTopLevelPromptGlyph(raw)
	if !ok || rest == "" {
		return false
	}
	return cliAuthRouterFootRe.MatchString(rest) || cliAuthLegacyReplyFootRe.MatchString(rest)
}

func isTopLevelCalicoHeaderLine(raw string) bool {
	rest, hadGlyph, ok := stripTopLevelPromptGlyph(raw)
	if !ok || rest == "" {
		return false
	}
	if topLevelCalicoBatchHdrRe.MatchString(rest) ||
		strings.HasPrefix(rest, routerRetryMark) ||
		strings.HasPrefix(rest, "[calico] Handover.") {
		return true
	}
	// ACP bridges (Cursor / Pi / OMP) echo single-line turn anchors as "> [calico] ...".
	if hadGlyph && strings.HasPrefix(raw, "> ") && strings.HasPrefix(rest, "[calico] ") {
		return true
	}
	return false
}

func isCalicoWorkerRelayStart(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	return strings.HasPrefix(trimmed, "report from ") ||
		strings.HasPrefix(trimmed, workerBriefFooterHeading) ||
		strings.HasPrefix(trimmed, "Follow-up (ref #") ||
		strings.HasPrefix(trimmed, "Follow-ups (")
}

func isCalicoRelayEnvelopeStart(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	unpref := strings.TrimSpace(strings.TrimLeft(t, "❯›> "))
	return topLevelCalicoBatchHdrRe.MatchString(unpref) ||
		strings.HasPrefix(unpref, routerRetryMark) ||
		strings.HasPrefix(unpref, "[calico] Handover.") ||
		cliAuthTriggerHdrRe.MatchString(unpref) ||
		isCalicoWorkerRelayStart(unpref)
}

func isCalicoRelayOrMetaLine(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	if isCalicoRelayEnvelopeStart(t) || cliAuthRouterFootRe.MatchString(t) {
		return true
	}
	unpref := strings.TrimSpace(strings.TrimLeft(t, "❯›> "))
	return cliAuthWorkerRelayRe.MatchString(unpref) || cliAuthRelayMetaRe.MatchString(t)
}

func isRouterPromptAnchorLine(s string) bool {
	return isLegacyRouterFooterLine(s) || isTopLevelCalicoHeaderLine(s)
}

func stripLeadingSpinnerRune(trimmed string) (rest string, isBraille, hadSpinner bool) {
	if trimmed == "" {
		return "", false, false
	}
	r, size := utf8.DecodeRuneInString(trimmed)
	braille := r >= 0x2800 && r <= 0x28FF
	spinner := braille || r == '◐' || r == '◓' || r == '◑' || r == '◒' || r == '⏳' || r == '🔄' ||
		r == '✻' || r == '✶' || r == '✳' || r == '✢' || r == '·'
	if !spinner {
		return trimmed, false, false
	}
	tail := trimmed[size:]
	if tail != "" && tail[0] != ' ' && tail[0] != '\t' {
		return trimmed, false, false
	}
	return strings.TrimSpace(tail), braille, true
}

func isUnindentedHardErrorOrAuthStart(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	if hasExplicitErrorPrefix(trimmed) {
		return true
	}
	if agentErrPrefixRe.MatchString(trimmed) ||
		workerSummaryLeadRe.MatchString(trimmed) ||
		routerAssistantFatalLeadRe.MatchString(trimmed) ||
		matchCLIAuthBannerLine(trimmed) != "" ||
		cliAuthUnindentedLeadRe.MatchString(trimmed) ||
		cliAuthUnindentedErrCodeRe.MatchString(trimmed) ||
		cliAuthNotLoggedLeadRe.MatchString(trimmed) ||
		cliAuthVerifyHeaderRe.MatchString(trimmed) {
		return true
	}
	if rest, isBraille, hadSpinner := stripLeadingSpinnerRune(trimmed); hadSpinner {
		if isBraille {
			return true
		}
		if rest != "" && (cliAuthWaitingHeaderRe.MatchString(rest) ||
			matchCLIAuthBannerLine(rest) != "" ||
			cliAuthUnindentedLeadRe.MatchString(rest) ||
			cliAuthNotLoggedLeadRe.MatchString(rest)) {
			return true
		}
	}
	return false
}

func isUnindentedCLIErrorOrAuthStart(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "⎿") {
		return true
	}
	return isUnindentedHardErrorOrAuthStart(trimmed)
}

func isUnindentedEnvelopeBoundaryLine(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	return isRouterPromptChromeLine(trimmed) ||
		isUserPromptInputLine(trimmed) ||
		isToolCallHeaderLine(trimmed) ||
		isCLIAuthFooterLine(trimmed) ||
		isUnindentedCLIErrorOrAuthStart(trimmed)
}

// isCLIAuthMenuChoiceLine reports whether a trimmed TUI line is a numbered menu
// item (`❯ 1. ...`, `● 1. ...`) or an unnumbered cursor-highlighted auth option
// (`› Sign in with ChatGPT`, `▸ Use an API key`, `● Login with Google`), so
// interactive sign-in selectors are never mistaken for echoed user input or
// assistant reply bullets.
func isCLIAuthMenuChoiceLine(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	if cliAuthMenuChoiceRe.MatchString(trimmed) {
		return true
	}
	if !cliAuthCursorPrefixRe.MatchString(trimmed) {
		return false
	}
	body := cliAuthCursorPrefixRe.ReplaceAllString(trimmed, "")
	return cliAuthSelectOptionRe.MatchString(body) ||
		cliAuthWelcomeSignInRe.MatchString(body) ||
		cliAuthAPIKeyOptionRe.MatchString(body)
}

// unwrapTUIBoxLine strips a single-column closed TUI border (`│ ... │` or
// `┃ ... ┃`) without matching multi-column tables (`│ col1 │ col2 │`) or
// left-only tool-tree prefixes (`│ stdout`).
func unwrapTUIBoxLine(trimmed string) (string, bool) {
	if len(trimmed) < 2 {
		return "", false
	}
	first, firstSize := utf8.DecodeRuneInString(trimmed)
	if first != '│' && first != '┃' {
		return "", false
	}
	last, lastSize := utf8.DecodeLastRuneInString(trimmed)
	if last != first || firstSize+lastSize > len(trimmed) {
		return "", false
	}
	mid := trimmed[firstSize : len(trimmed)-lastSize]
	if strings.ContainsRune(mid, '│') || strings.ContainsRune(mid, '┃') {
		return "", false
	}
	return strings.TrimSpace(mid), true
}

func isUserPromptInputLine(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	if isCLIAuthMenuChoiceLine(t) {
		return false
	}
	return strings.HasPrefix(t, "❯ ") || strings.HasPrefix(t, "› ") || strings.HasPrefix(t, "> ") || t == "❯" || t == "›" || t == ">"
}

func isCLIAuthFooterLine(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	return cliAuthStatusFooterRe.MatchString(t) || cliAuthEscFooterRe.MatchString(t)
}

// parseCodeFenceLine parses a markdown fenced code block delimiter (``` or ~~~).
func parseCodeFenceLine(s string) (marker byte, length int, info string, ok bool) {
	t := strings.TrimSpace(s)
	if len(t) < 3 {
		return 0, 0, "", false
	}
	ch := t[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	n := 0
	for n < len(t) && t[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	return ch, n, strings.TrimSpace(t[n:]), true
}

func compactRunes(s string) []rune {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if !unicode.IsSpace(r) {
			out = append(out, r)
		}
	}
	return out
}

func runesHasPrefix(s, prefix []rune) bool {
	if len(prefix) > len(s) {
		return false
	}
	for i := range prefix {
		if s[i] != prefix[i] {
			return false
		}
	}
	return true
}

func indexRunesFrom(haystack, needle []rune, from int) int {
	if len(needle) == 0 || from < 0 || from+len(needle) > len(haystack) {
		return -1
	}
	limit := len(haystack) - len(needle)
	first := needle[0]
	for i := from; i <= limit; i++ {
		if haystack[i] != first {
			continue
		}
		if runesHasPrefix(haystack[i:], needle) {
			return i
		}
	}
	return -1
}

// compactRunesAfterTUIPrefix strips optional TUI frame/prompt chrome (a box
// border `│`/`┃` and/or a single leading `❯`/`›`/`>` prompt glyph) when that
// prefix does not match expectedNext in the delivered prompt.
func compactRunesAfterTUIPrefix(raw string, expectedNext rune) (runes []rune, blankBox bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, false
	}
	stripped := false
	// Optional vertical box border (`│ ... │` / `┃ ... ┃`).
	if r, size := utf8.DecodeRuneInString(s); (r == '│' || r == '┃') && r != expectedNext {
		s = strings.TrimSpace(s[size:])
		if strings.HasSuffix(s, "│") || strings.HasSuffix(s, "┃") {
			s = strings.TrimSpace(strings.TrimRight(s, "│┃"))
		}
		stripped = true
		if s == "" {
			return nil, true
		}
	}
	// Optional single prompt glyph (`❯ `, `› `, `> `) before the delivered text.
	if r, size := utf8.DecodeRuneInString(s); (r == '❯' || r == '›' || r == '>') && r != expectedNext {
		rest := s[size:]
		if rest == "" || rest[0] == ' ' || rest[0] == '\t' {
			s = strings.TrimSpace(rest)
			stripped = true
		}
	}
	if !stripped {
		return nil, false
	}
	return compactRunes(s), false
}

func leadingIndentCols(raw string) int {
	cols := 0
	for _, r := range raw {
		switch r {
		case ' ':
			cols++
		case '\t':
			cols += 4
		default:
			return cols
		}
	}
	return cols
}

func displayRuneWidth(r rune) int {
	if r == '\t' {
		return 4
	}
	if unicode.In(r, unicode.Han, unicode.Hangul, unicode.Hiragana, unicode.Katakana) ||
		(r >= 0x3000 && r <= 0x303F) || (r >= 0xFF01 && r <= 0xFF60) || (r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x1F300 && r <= 0x1FAFF) {
		return 2
	}
	return 1
}

func displayCols(s string) int {
	cols := 0
	for _, r := range s {
		cols += displayRuneWidth(r)
	}
	return cols
}

func firstWordCols(trimmed string) int {
	if trimmed == "" {
		return 0
	}
	cols := 0
	for _, r := range trimmed {
		if unicode.IsSpace(r) {
			break
		}
		cols += displayRuneWidth(r)
	}
	return cols
}

func atScreenMargin(raw string, columns int) bool {
	width := displayCols(strings.TrimRight(raw, " \t"))
	return width >= columns-1 && width <= columns
}

func endsWithWrapPunct(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	switch trimmed[len(trimmed)-1] {
	case '\\', '|', ',', ':', '=', '/', '-', '(', '{', '[':
		return true
	}
	return false
}

// inferredScreenWrapWidth estimates the terminal wrap width from actual
// wrapped line pairs (for narrow terminals 24..51 cols) or wide lines (>=52
// cols), avoiding false wrap inference from two unrelated short lines of
// similar length.
func inferredScreenWrapWidth(rawLines []string) int {
	maxPairW := 0
	maxWideW := 0
	for i, raw := range rawLines {
		r := strings.TrimRight(raw, " \t")
		t := strings.TrimSpace(r)
		if t == "" || strings.Trim(t, "─━═-_=*·•") == "" {
			continue
		}
		w := displayCols(r)
		if w >= 52 && w > maxWideW {
			maxWideW = w
		}
		if i+1 < len(rawLines) {
			nextRaw := rawLines[i+1]
			nextTrim := strings.TrimSpace(nextRaw)
			if nextTrim != "" &&
				nextRaw == strings.TrimLeft(nextRaw, " \t") &&
				!isTopLevelCalicoHeaderLine(nextRaw) &&
				!cliAuthTriggerHdrRe.MatchString(nextTrim) &&
				!isUnindentedEnvelopeBoundaryLine(nextTrim) &&
				w >= 24 && w > maxPairW {
				maxPairW = w
			}
		}
	}
	if maxPairW >= 24 {
		return maxPairW
	}
	return maxWideW
}

func prevLineWrappedAtMargin(prevRaw, prevTrim, nextTrim string, wrapW int) bool {
	if prevTrim == "" {
		return false
	}
	if hasUnclosedDelimiters(prevTrim) || endsWithWrapPunct(prevTrim) {
		return true
	}
	prevCols := displayCols(strings.TrimRight(prevRaw, " \t"))
	if wrapW >= 24 {
		if prevCols >= wrapW-1 {
			return true
		}
		if prevCols >= wrapW-12 && nextTrim != "" {
			if fw := firstWordCols(nextTrim); fw > 0 && prevCols+1+fw > wrapW {
				return true
			}
		}
	}
	return false
}

func prevLineWrappedIntoNext(prevRaw, prevTrim, nextTrim string, wrapW int) bool {
	if prevLineWrappedAtMargin(prevRaw, prevTrim, nextTrim, wrapW) {
		return true
	}
	return lineLooksHardWrapped(prevRaw, prevTrim)
}

func nextNonBlankContinuesEnvelope(rawLines []string, idx int) bool {
	for j := idx + 1; j < len(rawLines); j++ {
		raw := rawLines[j]
		t := strings.TrimSpace(raw)
		if t == "" {
			return false
		}
		if raw != strings.TrimLeft(raw, " \t") {
			return true
		}
		return cliAuthTriggerHdrRe.MatchString(t)
	}
	return false
}

// matchLegacyRouterFooterAt matches a pre-upgrade top-level router delivery
// footer (`Use \`... reply\` only when the human needs a response (usually ≤N
// chars for plain updates).` or legacy `Reply with ...`) even when hard-wrapped
// across multiple short-width terminal lines.
func matchLegacyRouterFooterAt(rawLines []string, start int) (end int, ok bool) {
	if start < 0 || start >= len(rawLines) {
		return -1, false
	}
	rest0, _, ok0 := stripTopLevelPromptGlyph(rawLines[start])
	if !ok0 || rest0 == "" {
		return -1, false
	}
	isUse := cliAuthRouterFootStartRe.MatchString(rest0)
	isReplyWith := cliAuthLegacyReplyFootStartRe.MatchString(rest0)
	if !isUse && !isReplyWith {
		return -1, false
	}
	joinedSp := rest0
	joinedTight := rest0
	matchedCore := cliAuthRouterFootRe.MatchString(rest0) || cliAuthLegacyReplyFootRe.MatchString(rest0)
	bestEnd := -1
	if matchedCore {
		bestEnd = start
	}
	for k := start + 1; k < len(rawLines) && k < start+6; k++ {
		raw := rawLines[k]
		t := strings.TrimSpace(raw)
		if t == "" || raw != strings.TrimLeft(raw, " \t") {
			break
		}
		if _, hadGlyph, _ := stripTopLevelPromptGlyph(raw); hadGlyph {
			break
		}
		if isTopLevelCalicoHeaderLine(raw) || cliAuthTriggerHdrRe.MatchString(t) || isUnindentedEnvelopeBoundaryLine(t) {
			break
		}
		candSp := joinedSp + " " + t
		candTight := joinedTight + t
		if !matchedCore {
			if cliAuthRouterFootRe.MatchString(candSp) || cliAuthRouterFootRe.MatchString(candTight) ||
				cliAuthLegacyReplyFootRe.MatchString(candSp) || cliAuthLegacyReplyFootRe.MatchString(candTight) {
				matchedCore = true
				bestEnd = k
				joinedSp = candSp
				joinedTight = candTight
				continue
			}
			// Only keep accumulating before core match while still within the
			// known footer prefix structure (avoid swallowing arbitrary prose).
			lowCand := strings.ToLower(candSp)
			if isUse && (strings.Contains(lowCand, "reply") || strings.Contains(lowCand, "only") || strings.Count(candSp, "`") < 2) {
				joinedSp = candSp
				joinedTight = candTight
				continue
			}
			if isReplyWith && strings.Count(candSp, "`") < 2 {
				joinedSp = candSp
				joinedTight = candTight
				continue
			}
			break
		}
		// Core footer already matched: consume wrapped parenthetical tail
		// `(usually ≤N chars for plain updates).` cleanly, stopping once closed.
		if isUse {
			tailStart := strings.Index(strings.ToLower(joinedSp), "needs a response")
			if tailStart >= 0 {
				afterResp := strings.TrimSpace(joinedSp[tailStart+len("needs a response"):])
				if afterResp != "" && strings.Contains(afterResp, ")") {
					break
				}
				candTail := strings.TrimSpace(afterResp + " " + t)
				if afterResp == "" {
					candTail = t
				}
				if cliAuthLegacyFootTailRe.MatchString(candTail) {
					bestEnd = k
					joinedSp = candSp
					break
				}
				if strings.HasPrefix(strings.ToLower(candTail), "(usually") && !strings.Contains(candTail, ")") {
					bestEnd = k
					joinedSp = candSp
					continue
				}
			}
		}
		break
	}
	if !matchedCore || bestEnd < start {
		return -1, false
	}
	return bestEnd, true
}

func hasAnglePrefix(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if r, size := utf8.DecodeRuneInString(s); r == '│' || r == '┃' {
		s = strings.TrimSpace(s[size:])
	}
	return strings.HasPrefix(s, "> ")
}

func isPromptEchoStart(raw string) bool {
	t := strings.TrimSpace(raw)
	t = strings.TrimSpace(strings.TrimLeft(t, "│┃"))
	return isUserPromptInputLine(t) || isCalicoRelayEnvelopeStart(t)
}

// A bridge prints one preview of clip(oneLine(prompt), bridgePromptPreviewBytes).
// Validate the physical rows and the final clip marker before interpreting any
// of the text as a diagnostic. The clip can round back by up to three UTF-8
// bytes, and a text capture can trim a space at the end of each wrapped row.
func matchClippedACPEcho(lines []string, start, columns int) (int, bool) {
	first := lines[start]
	if !strings.HasPrefix(first, "> [calico] ") {
		return 0, false
	}
	if columns <= 0 {
		columns = displayCols(first)
	}
	bytes := -len("> ")
	for i := start; i < len(lines); i++ {
		raw := lines[i]
		trimmed := strings.TrimRight(raw, " \t")
		if trimmed == "" || (i > start && isUserPromptInputLine(trimmed)) {
			break
		}
		body, clipped := strings.CutSuffix(trimmed, " …")
		if trimmed == "…" {
			body, clipped = "", true
		}
		if clipped {
			n := bytes + len(body)
			if n <= bridgePromptPreviewBytes && n >= bridgePromptPreviewBytes-3-(i-start)-1 {
				return i, true
			}
		}
		bytes += len(raw)
		if bytes > bridgePromptPreviewBytes+1 || !atScreenMargin(raw, columns) {
			break
		}
	}
	return 0, false
}

func matchPromptAt(lineCompacts [][]rune, rawLines []string, startIdx int, target []rune, targetOffset int, requireAnglePrefix bool, maxStartIndent int) (endIdx int, nonEmptyMatched int, ok bool) {
	if startIdx < 0 || startIdx >= len(lineCompacts) {
		return -1, 0, false
	}
	if targetOffset == 0 {
		if requireAnglePrefix && !hasAnglePrefix(rawLines[startIdx]) {
			return -1, 0, false
		}
		if maxStartIndent >= 0 && leadingIndentCols(rawLines[startIdx]) > maxStartIndent {
			return -1, 0, false
		}
	}
	pos := targetOffset
	lastMatched := -1
	for i := startIdx; i < len(lineCompacts) && pos < len(target); i++ {
		lr := lineCompacts[i]
		if len(lr) == 0 {
			if lastMatched < 0 {
				return -1, 0, false
			}
			continue
		}
		cand := lr
		if !runesHasPrefix(target[pos:], cand) {
			alt, blankBox := compactRunesAfterTUIPrefix(rawLines[i], target[pos])
			if blankBox && lastMatched >= 0 {
				continue
			}
			if len(alt) == 0 || !runesHasPrefix(target[pos:], alt) {
				return -1, 0, false
			}
			cand = alt
		}
		pos += len(cand)
		lastMatched = i
		nonEmptyMatched++
	}
	if pos == len(target) && lastMatched >= startIdx {
		return lastMatched, nonEmptyMatched, true
	}
	return -1, 0, false
}

const (
	minDeliveredPromptMatchRunes = 8
	minScrolledSuffixMatchRunes  = 16
)

type deliveredTarget struct {
	runes              []rune
	requireAnglePrefix bool
	isCalicoPrompt     bool
}

func deliveredPromptTargets(prompt string) []deliveredTarget {
	norm := strings.ReplaceAll(prompt, "\r\n", "\n")
	full := compactRunes(norm)
	if len(full) < minDeliveredPromptMatchRunes {
		return nil
	}
	trimmedNorm := strings.TrimSpace(norm)
	isCalico := strings.HasPrefix(trimmedNorm, "[calico] ") ||
		strings.HasPrefix(trimmedNorm, routerRetryMark) ||
		strings.Contains(norm, "\n[calico] ")
	targets := []deliveredTarget{{runes: full, isCalicoPrompt: isCalico}}
	// Fresh router prompts prepend sessionPreamble before "\n[calico] ". Include
	// the [calico] batch tail as a secondary target in case the preamble scrolled
	// off or was rendered separately.
	if idx := strings.Index(norm, "\n[calico] "); idx >= 0 {
		if tail := compactRunes(norm[idx+1:]); len(tail) >= minDeliveredPromptMatchRunes && len(tail) < len(full) {
			targets = append(targets, deliveredTarget{runes: tail, isCalicoPrompt: true})
		}
	}
	// ACP / Pi RPC bridges echo prompts as a single flattened line clipped to
	// 120 bytes with a trailing " …": `> <clip(oneLine(prompt), 120)>`.
	one := oneLine(norm)
	if clipped := clip(one, bridgePromptPreviewBytes); clipped != "" && clipped != one {
		if cr := compactRunes(clipped); len(cr) >= minDeliveredPromptMatchRunes {
			targets = append(targets, deliveredTarget{
				runes:              cr,
				requireAnglePrefix: true,
				isCalicoPrompt:     isCalico,
			})
		}
	}
	return targets
}

func looksLikeStandaloneCLIAuthOrErrLine(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	return isUnindentedCLIErrorOrAuthStart(trimmed) ||
		cliAuthBannerRe.MatchString(trimmed) ||
		cliAuthNotLoggedRe.MatchString(trimmed) ||
		cliAuthWaitingHeaderRe.MatchString(trimmed) ||
		cliAuthSelectHeaderRe.MatchString(trimmed) ||
		cliAuthWelcomeSignInRe.MatchString(trimmed) ||
		isAgentErrLine(trimmed)
}

// scrolledSuffixHasVerifiableEchoBoundary requires concrete Calico/TUI echo
// structure on a top-scrolled prompt tail so a bare post-scroll CLI login wall
// (e.g. standalone "Not logged in · Please run /login") that happens to match
// an older prompt's last line is never swallowed.
func scrolledSuffixHasVerifiableEchoBoundary(rawLines []string, start, end int) bool {
	if start < 0 || end < start || end >= len(rawLines) {
		return false
	}
	nonEmpty := 0
	hasCalicoMarker := false
	hasEchoIndent := false
	hasEchoChrome := false
	hasNonErrLine := false
	for k := start; k <= end; k++ {
		raw := rawLines[k]
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		nonEmpty++
		if isTopLevelCalicoHeaderLine(raw) || isLegacyRouterFooterLine(raw) || cliAuthTriggerHdrRe.MatchString(t) {
			hasCalicoMarker = true
		}
		if raw != strings.TrimLeft(raw, " \t") && !looksLikeStandaloneCLIAuthOrErrLine(t) {
			hasEchoIndent = true
		}
		if r, _ := utf8.DecodeRuneInString(t); r == '❯' || r == '›' || r == '>' || r == '│' || r == '┃' {
			hasEchoChrome = true
		}
		if !looksLikeStandaloneCLIAuthOrErrLine(t) {
			hasNonErrLine = true
		}
	}
	if nonEmpty == 0 {
		return false
	}
	if hasCalicoMarker {
		return true
	}
	firstRaw := rawLines[start]
	firstTrim := strings.TrimSpace(firstRaw)
	firstIndented := firstRaw != strings.TrimLeft(firstRaw, " \t")
	firstHasChrome := false
	if r, _ := utf8.DecodeRuneInString(firstTrim); r == '❯' || r == '›' || r == '>' || r == '│' || r == '┃' {
		firstHasChrome = true
	}
	if !firstIndented && !firstHasChrome && looksLikeStandaloneCLIAuthOrErrLine(firstTrim) {
		return false
	}
	return (hasEchoIndent || hasEchoChrome) && hasNonErrLine
}

type calicoInputBoundary struct {
	scanStart  int
	relayLines []bool
	toolLines  []bool
}

func (b calicoInputBoundary) ignored(i int) bool { return b.relayLines[i] || b.toolLines[i] }

// analyzeCalicoInputBoundary performs a single sequential top-to-bottom pass
// over rawLines shared by routerScreenErrorWithBoundary, detectCLIAuthWallEx,
// and markCalicoRelayLines.
//
// Tool blocks, delivered prompt spans (including ACP truncated single-line
// echoes and verifiable top-scrolled tails), wrapped legacy router footers,
// and structural [calico]/#t envelopes are classified in one unified order so:
//  1. Prompts printed inside tool stdout stay classified as toolLines and
//     never move scanStart.
//  2. Quoted tool headers (e.g. `  ⏺ Bash(...)`) inside a delivered event body
//     stay classified as relayLines (never toolLines) and never leak tool state.
//  3. Bare post-event errors (`429 RESOURCE_EXHAUSTED`, `API Error: ...`,
//     spinner OAuth waits, `Not logged in · Please run /login`) exit fallback
//     envelopes immediately and are never swallowed by stale prompt history.
func analyzeCalicoInputBoundary(rawLines []string, opts cliAuthDetectOptions) calicoInputBoundary {
	n := len(rawLines)
	relayLines := make([]bool, n)
	toolLines := make([]bool, n)
	lineCompacts := make([][]rune, n)
	firstNonEmpty := -1
	for i, raw := range rawLines {
		lr := compactRunes(raw)
		lineCompacts[i] = lr
		if len(lr) > 0 && firstNonEmpty < 0 {
			firstNonEmpty = i
		}
	}
	if firstNonEmpty < 0 {
		return calicoInputBoundary{relayLines: relayLines, toolLines: toolLines}
	}

	allTargets := make([][]deliveredTarget, len(opts.IgnoreSpans))
	for pi, prompt := range opts.IgnoreSpans {
		allTargets[pi] = deliveredPromptTargets(prompt)
	}
	wrapW := opts.columns
	if wrapW <= 0 {
		wrapW = inferredScreenWrapWidth(rawLines)
	}

	tryFullDeliveredMatch := func(startIdx int) int {
		bestEnd := -1
		bestLen := 0
		for pi := len(allTargets) - 1; pi >= 0; pi-- {
			for _, tgt := range allTargets[pi] {
				maxIndent := -1
				if tgt.isCalicoPrompt || opts.AnchorAfterRouterPrompt {
					maxIndent = 2
				}
				if e, _, hit := matchPromptAt(lineCompacts, rawLines, startIdx, tgt.runes, 0, tgt.requireAnglePrefix, maxIndent); hit {
					if len(tgt.runes) > bestLen {
						bestEnd = e
						bestLen = len(tgt.runes)
					}
				}
			}
		}
		return bestEnd
	}

	tryScrolledSuffixMatch := func(startIdx int) int {
		if len(allTargets) == 0 {
			return -1
		}
		firstLineCandidates := [][]rune{lineCompacts[startIdx]}
		if alt, _ := compactRunesAfterTUIPrefix(rawLines[startIdx], 0); len(alt) > 0 {
			firstLineCandidates = append(firstLineCandidates, alt)
		}
		bestEnd := -1
		bestSuffixLen := 0
		for pi := len(allTargets) - 1; pi >= 0; pi-- {
			if len(allTargets[pi]) == 0 {
				continue
			}
			target := allTargets[pi][0].runes
			for _, fl := range firstLineCandidates {
				if len(fl) == 0 {
					continue
				}
				for off := 1; off < len(target); {
					idx := indexRunesFrom(target, fl, off)
					if idx < 0 {
						break
					}
					suffixLen := len(target) - idx
					if suffixLen >= 10 {
						if e, nonEmpty, hit := matchPromptAt(lineCompacts, rawLines, startIdx, target, idx, false, -1); hit {
							if (suffixLen >= minScrolledSuffixMatchRunes || nonEmpty >= 2) &&
								suffixLen > bestSuffixLen &&
								scrolledSuffixHasVerifiableEchoBoundary(rawLines, startIdx, e) {
								bestEnd = e
								bestSuffixLen = suffixLen
							}
						}
					}
					off = idx + 1
				}
			}
		}
		return bestEnd
	}

	var ts workerToolBlockScanner
	scanStart := 0
	inEnvelope := false
	inPara := false
	hadBlank := false
	prevWasHeader := false
	prevRaw := ""
	prevTrimmed := ""

	for i := 0; i < n; i++ {
		raw := rawLines[i]
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			hadBlank = true
			ts.reset()
			continue
		}

		// Active tool output cannot advance the prompt boundary.
		if ts.tryContinue(raw, trimmed) {
			toolLines[i] = true
			hadBlank = false
			continue
		}

		// A tracked echo needs an input marker, or a verifiable suffix at the
		// top of the capture. A coincidentally identical output line stays visible.
		end := -1
		if !inEnvelope && !inPara {
			if isPromptEchoStart(raw) {
				end = tryFullDeliveredMatch(i)
			}
			if end < 0 && i == firstNonEmpty {
				end = tryScrolledSuffixMatch(i)
			}
		}
		isIndented := raw != strings.TrimLeft(raw, " \t")
		if end < 0 && !isIndented {
			if k, ok := matchClippedACPEcho(rawLines, i, opts.columns); ok {
				end = k
			} else if k, ok := matchLegacyRouterFooterAt(rawLines, i); ok {
				end = k
			}
		}
		if end >= i {
			for k := i; k <= end; k++ {
				relayLines[k] = true
			}
			if opts.AnchorAfterRouterPrompt {
				scanStart = end + 1
			}
			ts.reset()
			inEnvelope, inPara, hadBlank, prevWasHeader = false, false, false, false
			i = end
			continue
		}

		if !isIndented && isTopLevelCalicoHeaderLine(raw) {
			relayLines[i] = true
			if opts.AnchorAfterRouterPrompt {
				scanStart = i + 1
			}
			rest, hadGlyph, _ := stripTopLevelPromptGlyph(raw)
			// A flattened bridge echo already includes its trigger on this row.
			flattened := hadGlyph && strings.HasPrefix(raw, "> ") && strings.Contains(rest, "#t")
			inPara = strings.HasPrefix(rest, routerRetryMark) || strings.HasPrefix(rest, "[calico] Handover.")
			inEnvelope = !flattened && !inPara
			prevWasHeader = inEnvelope
			hadBlank = false
			prevRaw, prevTrimmed = raw, trimmed
			continue
		}

		// A trigger header also opens an envelope when its batch header scrolled off.
		if !isIndented && cliAuthTriggerHdrRe.MatchString(trimmed) {
			relayLines[i] = true
			inEnvelope = true
			inPara = false
			hadBlank = false
			prevWasHeader = true
			prevRaw = raw
			prevTrimmed = trimmed
			continue
		}

		// Inside a structural [calico]/#t fallback envelope.
		if inEnvelope {
			if isIndented {
				relayLines[i] = true
				hadBlank = false
				prevWasHeader = false
				prevRaw = raw
				prevTrimmed = trimmed
				continue
			}
			wrappedCont := false
			if !hadBlank {
				if strings.HasPrefix(trimmed, "⎿") {
					// A col-0 `⎿ ...` line right after an indented body line is
					// treated as a wrapped body continuation only when the
					// previous body line wrapped at the terminal margin / wrap
					// punctuation or subsequent lines clearly continue the batch.
					wrappedAtMargin := prevLineWrappedAtMargin(prevRaw, prevTrimmed, trimmed, wrapW)
					if opts.columns > 0 {
						wrappedAtMargin = atScreenMargin(prevRaw, opts.columns)
					}
					wrappedCont = !prevWasHeader && (nextNonBlankContinuesEnvelope(rawLines, i) || wrappedAtMargin)
				} else if !isUnindentedEnvelopeBoundaryLine(trimmed) {
					wrappedCont = (prevWasHeader && cliAuthTriggerHdrRe.MatchString(prevTrimmed) && prevLineWrappedIntoNext(prevRaw, prevTrimmed, trimmed, wrapW)) ||
						(!prevWasHeader && prevLineWrappedIntoNext(prevRaw, prevTrimmed, trimmed, wrapW))
				}
			}
			if !wrappedCont {
				inEnvelope = false
				inPara = false
				hadBlank = false
				prevWasHeader = false
			} else {
				relayLines[i] = true
				hadBlank = false
				prevWasHeader = false
				prevRaw = raw
				prevTrimmed = trimmed
				continue
			}
		}

		// Inside a non-indented retry/handover/worker-relay paragraph.
		if inPara {
			if hadBlank || (!isIndented && isUnindentedEnvelopeBoundaryLine(trimmed)) ||
				(!isIndented && !prevLineWrappedIntoNext(prevRaw, prevTrimmed, trimmed, wrapW) && !strings.HasPrefix(trimmed, "- ")) {
				inPara = false
				hadBlank = false
			} else {
				relayLines[i] = true
				hadBlank = false
				prevRaw = raw
				prevTrimmed = trimmed
				continue
			}
		}

		// Start tool blocks outside input envelopes, where tool-like lines are
		// quoted prompt text. Single-column closed TUI frames (`│ ... │`) are
		// panels rather than left-only tool-tree stdout and must not open a
		// synthetic tool block on their own.
		if _, inBox := unwrapTUIBoxLine(trimmed); !inBox && ts.tryStart(raw, trimmed) {
			toolLines[i] = true
			hadBlank = false
			continue
		}

		// Standalone unindented worker relay or metadata outside a tool block.
		if !isIndented && (isCalicoWorkerRelayStart(trimmed) || isCalicoRelayOrMetaLine(trimmed)) {
			relayLines[i] = true
			inPara = true
			hadBlank = false
			prevRaw = raw
			prevTrimmed = trimmed
			continue
		}
		hadBlank = false
	}

	return calicoInputBoundary{
		scanStart: scanStart, relayLines: relayLines, toolLines: toolLines,
	}
}

// markCalicoRelayLines flags lines that belong to a Calico-delivered trigger
// batch or worker relay message (including terminal hard-wrapped continuation
// lines) using the unified single-pass screen classifier.
func markCalicoRelayLines(scanned []screenLineInfo, deliveredPrompts ...string) []bool {
	if len(scanned) == 0 {
		return nil
	}
	rawLines := make([]string, 0, len(scanned)*2)
	scanToRaw := make([]int, len(scanned))
	for i, info := range scanned {
		if info.hadBlankBefore && len(rawLines) > 0 {
			rawLines = append(rawLines, "")
		}
		scanToRaw[i] = len(rawLines)
		rawLines = append(rawLines, info.raw)
	}
	boundary := analyzeCalicoInputBoundary(rawLines, cliAuthDetectOptions{IgnoreSpans: deliveredPrompts})
	flags := make([]bool, len(scanned))
	for i, rawIdx := range scanToRaw {
		flags[i] = boundary.relayLines[rawIdx]
	}
	return flags
}

func matchCLIAuthBannerLine(line string) string {
	cleaned := trimWorkerErrorLine(line)
	body := cliAuthDiagnosticPrefixRe.ReplaceAllString(cleaned, "")
	if cliAuthBannerRe.MatchString(body) {
		return cleaned
	}
	return ""
}

// classifyCLIAuthRule maps a raw screen reason or existing rule name into a
// stable, sanitized rule identifier so cross-session triggers never echo raw
// terminal login banners.
func classifyCLIAuthRule(reasonOrRule string) string {
	s := strings.TrimSpace(reasonOrRule)
	switch s {
	case cliAuthRuleOAuthWait, cliAuthRuleLoginTimeout, cliAuthRuleLoginBanner,
		cliAuthRuleLoginSelector, cliAuthRuleSignInChooser, cliAuthRuleNotLoggedIn, cliAuthRuleGeneric:
		return s
	}
	if s == "" {
		return cliAuthRuleGeneric
	}
	cue, _, _ := stripLeadingSpinnerRune(s)
	cue = cliAuthChoicePrefixRe.ReplaceAllString(cue, "")
	clean := cliAuthDiagnosticPrefixRe.ReplaceAllString(trimVerifyLine(s), "")
	low := strings.ToLower(s)
	switch {
	case cliAuthWaitingHeaderRe.MatchString(cue) || cliAuthOAuthURLRe.MatchString(cue) || strings.Contains(low, "visit the url to log in"):
		return cliAuthRuleOAuthWait
	case cliAuthTimeoutRuleRe.MatchString(s):
		return cliAuthRuleLoginTimeout
	case cliAuthSelectHeaderRe.MatchString(cue):
		return cliAuthRuleLoginSelector
	case cliAuthWelcomeSignInRe.MatchString(cue):
		return cliAuthRuleSignInChooser
	case matchCLIAuthBannerLine(s) != "" || cliAuthVerifyHeaderRe.MatchString(clean):
		return cliAuthRuleLoginBanner
	case cliAuthNotLoggedRe.MatchString(cue):
		return cliAuthRuleNotLoggedIn
	default:
		return cliAuthRuleGeneric
	}
}

// detectCLIAuthWall inspects a terminal pane screen and reports whether the
// underlying CLI is sitting on an interactive sign-in wall or OAuth browser
// wait. Indented tool output, JSON lines, code/diff lines, Calico relay text,
// detector source/regex lines, and normal assistant prose are ignored so
// ordinary coding sessions discussing OAuth or login never trigger.
func detectCLIAuthWall(screen string) (cliAuthWall, bool) {
	return detectCLIAuthWallEx(screen, cliAuthDetectOptions{})
}

// detectCLIAuthWallEx is the context-aware entry point for CLI sign-in wall
// detection. Callers with delivered prompts/triggers pass them in opts so
// echoed delivery text and router prompt batches can never self-trigger.
func detectCLIAuthWallEx(screen string, opts cliAuthDetectOptions) (cliAuthWall, bool) {
	if strings.TrimSpace(screen) == "" {
		return cliAuthWall{}, false
	}
	rawLines := strings.Split(strings.ReplaceAll(screen, "\r\n", "\n"), "\n")
	boundary := analyzeCalicoInputBoundary(rawLines, opts)
	return detectCLIAuthWallWithBoundary(rawLines, boundary, boundary.scanStart)
}

const maxVerifyCueLineGap = 6

// trimVerifyLine is trimWorkerErrorLine for a line led by the emoji ⚠️ too.
// Upstream has that for every error line; an agent's own closing words often
// open so ("⚠️ 额度已用完，worker 已停。"), and are no error of its CLI.
func trimVerifyLine(s string) string {
	return trimWorkerErrorLine(strings.NewReplacer("\ufe0f", "", "\ufe0e", "").Replace(s))
}

func isCLIAuthVerifyHeaderLine(line string) bool {
	clean := cliAuthDiagnosticPrefixRe.ReplaceAllString(trimVerifyLine(line), "")
	return cliAuthVerifyHeaderRe.MatchString(clean)
}

func isCLIAuthAssistantBreakLine(trimmed string) bool {
	if hasExplicitErrorPrefix(trimmed) || isCLIAuthVerifyHeaderLine(trimmed) {
		return true
	}
	if rest, _, spinner := stripLeadingSpinnerRune(trimmed); spinner && cliAuthWaitingHeaderRe.MatchString(rest) {
		return true
	}
	return false
}

// detectCLIAuthWallWithBoundary: a menu on screen is a sign-in page by what it
// has to choose from (signInMenu). An approval or a question may say any of
// the words scanCLIAuthWall looks for.
func detectCLIAuthWallWithBoundary(lines []string, boundary calicoInputBoundary, start int) (cliAuthWall, bool) {
	wall, ok := scanCLIAuthWall(lines, boundary, start)
	if ok {
		if a, asks := screenAsk(strings.Join(lines, "\n")); asks && len(a.Choices) > 1 && !a.SignIn {
			return cliAuthWall{}, false
		}
	}
	return wall, ok
}

// signInMenu: dialog a has the CLI's ways to sign in to choose from: some
// choice is one known, or it is what the line right above them asks, whose
// ways may be new. Claude's question box is never its sign-in page, whatever
// it asks about.
func signInMenu(a *Approval) bool {
	if len(a.Choices) < 2 || questionDialog(a) {
		return false
	}
	q := strings.TrimSpace(a.Question)
	return cliAuthSelectHeaderRe.MatchString(strings.TrimSpace(q[strings.LastIndex(q, "\n")+1:])) ||
		slices.ContainsFunc(a.Choices, func(c Choice) bool {
			return cliAuthSelectOptionRe.MatchString(c.Label) || cliAuthAPIKeyOptionRe.MatchString(c.Label)
		})
}

func scanCLIAuthWall(lines []string, boundary calicoInputBoundary, start int) (cliAuthWall, bool) {
	// Walk the full active tail to retain fence and assistant state, even
	// when a reply is long enough that its first lines cannot be candidates.
	type visibleLine struct {
		text   string
		rawIdx int
	}
	var visible []visibleLine
	candidateStart := len(lines)
	for count := 0; candidateStart > start && count < 32; {
		candidateStart--
		if strings.TrimSpace(lines[candidateStart]) != "" {
			count++
		}
	}
	inAssistantReply := false
	var fenceMarker byte
	fenceLen := 0
	for i := start; i < len(lines); i++ {
		raw := lines[i]
		isIndented := raw != strings.TrimLeft(raw, " \t")
		t := strings.TrimSpace(raw)
		if cliAuthSignedInRe.MatchString(t) { // since what is above it
			visible = visible[:0]
			continue
		}
		if t == "" || boundary.ignored(i) {
			if boundary.relayLines[i] || isToolCallHeaderLine(t) {
				inAssistantReply = false
			}
			continue
		}
		if fenceMarker != 0 {
			if marker, n, rest, ok := parseCodeFenceLine(t); ok && marker == fenceMarker && n >= fenceLen && rest == "" {
				fenceMarker, fenceLen = 0, 0
			}
			continue
		}
		if marker, n, rest, ok := parseCodeFenceLine(t); ok {
			if marker == '~' || !strings.ContainsRune(rest, '`') {
				fenceMarker, fenceLen = marker, n
			}
			continue
		}
		if !inAssistantReply {
			if inner, ok := unwrapTUIBoxLine(t); ok {
				if inner == "" {
					continue
				}
				t = inner
			}
		} else if !isIndented {
			if inner, ok := unwrapTUIBoxLine(t); ok {
				if inner == "" || isCalicoRelayOrMetaLine(inner) || looksLikeToolJSONLine(inner) || isCodeOrDiffLine(inner) || isDetectorSourceOrGrepLine(inner) {
					continue
				}
				if isCLIAuthAssistantBreakLine(inner) {
					inAssistantReply = false
					t = inner
				}
			}
		}
		if isCalicoRelayOrMetaLine(t) || isToolOutputLine(t) || looksLikeToolJSONLine(t) || isCodeOrDiffLine(t) || isDetectorSourceOrGrepLine(t) {
			continue
		}
		if isUserPromptInputLine(t) || isCLIAuthFooterLine(t) {
			inAssistantReply = false
			continue
		}
		if (!isCLIAuthMenuChoiceLine(t) && hasRouterAssistantBullet(t)) || strings.HasPrefix(t, "⎿") {
			if matchCLIAuthBannerLine(t) != "" {
				inAssistantReply = false
				if i >= candidateStart {
					visible = append(visible, visibleLine{text: t, rawIdx: i})
				}
			} else if !strings.HasPrefix(t, "⎿") {
				inAssistantReply = true
				visible = visible[:0]
			}
			continue
		}
		if !isIndented && isCLIAuthAssistantBreakLine(t) {
			inAssistantReply = false
		}
		if !inAssistantReply && i >= candidateStart {
			visible = append(visible, visibleLine{text: t, rawIdx: i})
		}
	}

	var banner, waiting, selector, chooser, notLogged, verify string
	var oauthCue, selectorChoice, keyChoice, loginCue, verifyCue bool
	lastVerifyHeader := ""
	lastVerifyIdx := -1
	for _, entry := range visible {
		line := entry.text
		cue, _, _ := stripLeadingSpinnerRune(line)
		cue = cliAuthChoicePrefixRe.ReplaceAllString(cue, "")
		clean := cliAuthDiagnosticPrefixRe.ReplaceAllString(trimVerifyLine(line), "")
		if cliAuthWaitingHeaderRe.MatchString(cue) {
			waiting = firstNonEmpty(waiting, line)
			oauthCue = oauthCue || cliAuthOAuthURLRe.MatchString(cue)
		} else if cliAuthURLPrefixRe.MatchString(cue) {
			oauthCue = oauthCue || cliAuthOAuthURLRe.MatchString(cue)
		}
		if m := matchCLIAuthBannerLine(line); m != "" {
			banner = firstNonEmpty(banner, m)
		}
		if !verifyCue {
			if cliAuthVerifyHeaderRe.MatchString(clean) {
				lastVerifyHeader = trimVerifyLine(line)
				lastVerifyIdx = entry.rawIdx
				if cliAuthVerifyCueRe.MatchString(clean) || cliAuthVerifyURLRe.MatchString(clean) {
					verify = lastVerifyHeader
					verifyCue = true
				}
			} else if lastVerifyIdx >= 0 && entry.rawIdx-lastVerifyIdx <= maxVerifyCueLineGap {
				if cliAuthVerifyCueRe.MatchString(clean) || (cliAuthURLPrefixRe.MatchString(clean) && cliAuthVerifyURLRe.MatchString(clean)) {
					verify = lastVerifyHeader
					verifyCue = true
				}
			}
		}
		if cliAuthSelectHeaderRe.MatchString(cue) {
			selector = firstNonEmpty(selector, line)
		}
		if cliAuthWelcomeSignInRe.MatchString(cue) {
			chooser = firstNonEmpty(chooser, line)
		}
		if cliAuthNotLoggedRe.MatchString(cue) {
			notLogged = firstNonEmpty(notLogged, line)
		}
		selectorChoice = selectorChoice || cliAuthSelectOptionRe.MatchString(cue)
		keyChoice = keyChoice || cliAuthAPIKeyOptionRe.MatchString(cue)
		loginCue = loginCue || cliAuthLoginCueRe.MatchString(cue)
	}
	switch {
	case waiting != "" && oauthCue:
		return cliAuthWall{Reason: clip(waiting, 180), Rule: cliAuthRuleOAuthWait, Waiting: true}, true
	case banner != "":
		if strings.Contains(strings.ToLower(banner), "visit the url to log in") {
			return cliAuthWall{Reason: clip(banner, 180), Rule: cliAuthRuleOAuthWait, Waiting: true}, true
		}
		rule := cliAuthRuleLoginBanner
		if cliAuthTimeoutRuleRe.MatchString(banner) {
			rule = cliAuthRuleLoginTimeout
		}
		return cliAuthWall{Reason: clip(banner, 180), Rule: rule}, true
	case verify != "" && verifyCue:
		return cliAuthWall{Reason: clip(verify, 180), Rule: cliAuthRuleLoginBanner}, true
	case selector != "" && selectorChoice:
		return cliAuthWall{Reason: clip(selector, 180), Rule: cliAuthRuleLoginSelector}, true
	case chooser != "" && keyChoice:
		return cliAuthWall{Reason: clip(chooser, 180), Rule: cliAuthRuleSignInChooser}, true
	case len(visible) <= 12 && notLogged != "" && loginCue:
		return cliAuthWall{Reason: clip(notLogged, 180), Rule: cliAuthRuleNotLoggedIn}, true
	}
	return cliAuthWall{}, false
}

func isCLIAuthNotSignedIn(detail string) bool {
	return cliAuthNotSignedInRe.MatchString(strings.TrimSpace(detail))
}

func newCLIAuthRouterError(kind, detail string) *RouterErrorView {
	spec := cliAuthSpecFor(kind)
	clean := strings.TrimSpace(detail)
	if clean == "" {
		clean = fmt.Sprintf("underlying %s CLI (%s) is not signed in", spec.DisplayName, spec.Bin)
	}
	return &RouterErrorView{
		Code:     "auth",
		Reason:   "not_signed_in",
		Kind:     spec.WebKind,
		LoginCmd: spec.LoginCmd,
		Detail:   clipRunes(clean, 2000),
		At:       time.Now(),
		Retries:  0,
	}
}

// formatRouterCLIAuthNotice builds a single plain-language main-chat event
// distinguishing Calico itself from the underlying CLI that still needs login.
func formatRouterCLIAuthNotice(kind string) string {
	spec := cliAuthSpecFor(kind)
	return fmt.Sprintf(
		"你已登录 Calico，但底层 %s CLI（%s）尚未登录：请在终端运行 %s 完成登录，再点「我已登录，重试」，或在左上角切换其他引擎",
		spec.DisplayName, spec.Bin, spec.LoginCmd,
	)
}

func formatWorkerCLIAuthError(kind string) string {
	spec := cliAuthSpecFor(kind)
	return fmt.Sprintf("底层 %s CLI（%s）尚未登录：请在终端运行 %s 完成登录", spec.DisplayName, spec.Bin, spec.LoginCmd)
}

func formatWorkerCLIAuthTrigger(workerName, kind string, reasons ...string) string {
	spec := cliAuthSpecFor(kind)
	rule := cliAuthRuleGeneric
	if len(reasons) > 0 && strings.TrimSpace(reasons[0]) != "" {
		rule = classifyCLIAuthRule(reasons[0])
	}
	return fmt.Sprintf(
		"worker %s stopped on an underlying CLI auth gate (summary: rule=%s, kind=%s; %s/%s; this is the CLI account, NOT Calico itself). Do not retry %s or answer pane prompts; terminal login: `%s`.",
		workerName, rule, spec.WebKind, spec.DisplayName, spec.Bin, spec.Bin, spec.LoginCmd,
	)
}

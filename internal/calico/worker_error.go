package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"regexp"
	"strings"
	"time"
)

// workerRetryWait defines the exponential backoff delays before each automatic
// retry of a worker turn that stopped on a transient model API error (including
// 5xx/stream interruptions and transient region-restricted 400 proxy egress
// drift). Tests can override Super.workerRetryWaits per instance.
var workerRetryWait = []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second}

// workerRateLimitRetryWait defines longer RPM-window-friendly backoff delays
// before each automatic retry of a worker turn stopped on HTTP 429 / rate-limit
// errors (including CLI "exceeded retry limit, last status: 429 Too Many
// Requests" exits when Retry-After is absent). Tests can override
// Super.workerRateLimitRetryWaits per instance.
var workerRateLimitRetryWait = []time.Duration{30 * time.Second, 60 * time.Second, 120 * time.Second}

const (
	defaultWorkerFastSettleDelay     = 4 * time.Second
	defaultWorkerBgRecheckInterval   = 5 * time.Second
	defaultWorkerWaitingConfirmDelay = 4 * time.Second
	// workerRetryMark starts every automatic worker retry prompt. It intentionally
	// contains no API error keywords or bracketed control prefix so wrapped prompt
	// lines on the terminal never self-trigger error detection or safety filters,
	// and serves as the screen-scan anchor.
	workerRetryMark   = "Retrying after a temporary model interruption"
	workerRetryPrompt = workerRetryMark + " — please continue your previous task from where you left off."
)

type workerAPIError struct {
	Message        string
	Retryable      bool
	RateLimit      bool
	Network        bool
	ContentBlocked bool
	MaxRetries     int
}

const workerTransientNotFoundPhrase = "NOT_FOUND (code 404): Requested entity was not found."

func isTransientNotFoundError(msg string) bool {
	return strings.Contains(msg, workerTransientNotFoundPhrase)
}

// workerStaleWorkingMark tracks a worker whose herdr pane still reports
// "working" (for example due to a leftover Braille spinner glyph in OSC title
// after a mid-response API error) while the live terminal screen is idle on
// an API error or resend prompt.
type workerStaleWorkingMark struct {
	paneID    string
	since     time.Time
	retriedAt time.Time
	hash      string
	lastErr   string
}

const (
	workerStaleAPIErrorRule       = "stale-working-api-error"
	workerStaleRetryStuckTimeout  = 10 * time.Second
	workerResendFallbackErrorText = "API Error: Server error mid-response. The response above may be incomplete."
)

// workerResendPromptRe matches Claude Code's post-error resend prompt placeholder
// in the bottom composer area ("❯ Resend your message to try again").
var workerResendPromptRe = regexp.MustCompile(`(?i)^\s*[❯›>]\s+resend\s+your\s+message\s+to\s+try\s+again\b`)

// workerHardQuotaZh matches Chinese hard-quota exhaustion phrasing that some
// providers attach to HTTP 429 responses (e.g. "已达到 模型套餐 用量上限").
// It is spliced into the quota/error regexes below so such responses classify
// as deterministic (non-retryable) quota exhaustion.
//
// The verb before "上限" is required (and must be an affirmative exhaustion
// verb) AND a quota/usage/billing/token/rate noun must qualify "上限" so
// unrelated domain prose (e.g. "超过 128 核上限", "未达到用量上限",
// "已接近用量上限", or "查询 模型套餐 用量上限") never reads as exhaustion.
// The affirmative verb may also precede the noun ("已达到 模型套餐 用量上限")
// or follow "上限" ("用量上限已达到").
const workerHardQuotaZh = `(?:额度|用量|配额)(?:已|已经)?(?:用完|用尽|耗尽|超限|封顶|满)|(?:已达到|已达|超出|超过|突破|用满|用尽|用完)(?:了)?[^，。；！\n]{0,24}(?:额度|用量|配额|积分|余额|次数|请求|调用|频次|速率|套餐|消费|费用|账单|预算|Token|token|(?:今日|当日|本日|本周|本月|每[日天周月]|免费|试用|当前|账户|账号|套餐|模型|API|api)[^，。；！\n]{0,6}使用)[^，。；！\n]{0,8}上限|您(?:已|已经)?(?:达到|达|超出|超过|突破|用满|用尽|用完)(?:了)?[^，。；！\n]{0,12}使用[^，。；！\n]{0,6}上限|(?:额度|用量|配额)(?:已|已经)?(?:达到|达|超出|超过|突破|用满|用尽|用完)(?:了)?上限|(?:额度|用量|配额)上限(?:已|已经)?(?:达到|超出|超过|用尽|用完|封顶)`

// workerHardQuotaNegZhRe vetoes an otherwise-matching Chinese limit phrase when
// it sits behind a negation or neutral verb ("没有超过用量上限", "查询用量上限"),
// while workerHardQuotaExplicitZhRe keeps explicit exhaustion ("额度已用完")
// authoritative even if the same line later contains a negation.
//
// Similarly, workerHardQuotaNegEnRe vetoes English negations ("no usage limit
// reached", "haven't hit your limit"), and workerHardQuotaStatusEnRe vetoes
// English availability/remaining-capacity prose ("at 67% remaining", "80% left",
// "available", "approaching") unless accompanied by an explicit English
// exhaustion predicate.
var (
	workerHardQuotaNegZhRe      = regexp.MustCompile(`(?:未|没有|没|尚未|还没|并非|不是|不|别|无需|不必|接近|查询|查看|了解|咨询|关于)[^。；！\n]{0,12}(?:额度|用量|配额)?[^。；！\n]{0,6}上限`)
	workerHardQuotaExplicitZhRe = regexp.MustCompile(`(?:额度|用量|配额)(?:已|已经)?(?:用完|用尽|耗尽|超限|封顶|满|不足)`)
	workerHardQuotaNegEnRe      = regexp.MustCompile(`(?i)(?:\b(?:no|not|never|haven'?t|hasn'?t|didn'?t|won'?t|without)\s+(?:yet\s+)?(?:hit|reached|exceeded|exhausted|at|near|over)?\s*(?:your|the|any|a)?\s*(?:[a-z0-9_-]+\s+){0,2}(?:quota|usage\s+limit|spending\s+limit|billing\s+limit|(?:daily|weekly|monthly|5[\s-]*hour)\s+limit|rate[\s-]*limit|limit)\b|\b(?:quota|usage\s+limit|spending\s+limit|billing\s+limit|(?:daily|weekly|monthly|5[\s-]*hour)\s+limit|limit)\s+(?:is|are|was|has|have)\s+(?:not|never|n't)\s+(?:been\s+)?(?:reached|exceeded|exhausted|hit|full)\b)`)
	workerHardQuotaStatusEnRe   = regexp.MustCompile(`(?i)(?:\b(?:remaining|remains?\s+available|available|left|approaching|healthy|plenty)\b|\bat\s+[1-9]\d*(?:\.\d+)?%|\b[1-9]\d*(?:\.\d+)?%\s*(?:remaining|left|available|used|free)\b)`)
	workerHardQuotaExplicitEnRe = regexp.MustCompile(`(?i)(?:\b(?:quota|limit)\s+(?:reached|exceeded|exhausted)\b|\bexceeded\s+your(?:\s+[\w-]+){0,3}\s+quota\b|\binsufficient[_\s-]+quota\b|\b(?:you'?ve\s+|you\s+have\s+)?(?:hit|reached)\s+your(?:\s+[\w-]+){0,3}\s+limit\b|\bcredit\s+balance(?:\s+is)?\s+too\s+low\b|\binsufficient\s+(?:balance|credits?)\b|\bout\s+of\s+credits?\b)`)
)

// hardQuotaLineMatches reports whether one line is a deterministic hard-quota
// exhaustion line rather than negation/near-miss/status prose.
func hardQuotaLineMatches(s string) bool {
	if !strongQuotaExhaustedRe.MatchString(s) {
		return false
	}
	if workerHardQuotaNegZhRe.MatchString(s) && !workerHardQuotaExplicitZhRe.MatchString(s) {
		return false
	}
	if workerHardQuotaNegEnRe.MatchString(s) {
		return false
	}
	if workerHardQuotaStatusEnRe.MatchString(s) && !workerHardQuotaExplicitEnRe.MatchString(s) {
		return false
	}
	return true
}

// networkTransportErrPattern is the single source of truth for transient
// transport, DNS, proxy, and socket disconnect errors across Router and Worker.
const networkTransportErrPattern = `connection\s+reset(?:\s+by\s+peer)?|\beconnreset\b|connection\s+refused|\beconnrefused\b|\berrno\s*111\b|` +
	`\bdial\s+tcp\b|no\s+such\s+host|\benotfound\b|temporary\s+failure\s+in\s+name\s+resolution|network\s+is\s+unreachable|\benetunreach\b|\behostunreach\b|` +
	`broken\s+pipe|unexpected\s+eof|tls\s+handshake\s+timeout|i/o\s+timeout|deadline[_\s]+exceeded|context\s+deadline\s+exceeded|(?:request|connect(?:ion)?|upstream)\s+timed?\s*out|\betimedout\b|` +
	`socket\s+hang\s+up|fetch\s+failed|connection\s+closed|网络连接|连接超时|连接失败|连接被拒绝|无法连接|断网|域名解析`

var networkTransportErrRe = regexp.MustCompile(`(?i)(?:` + networkTransportErrPattern + `)`)

// workerQuotaRe matches explicit model API, auth, quota, and HTTP status
// errors emitted by agent CLIs. Kept generic and open-source neutral.
// Broad network phrases stay out of workerQuotaRe so normal assistant prose
// never pollutes workerSummaryError; transport errors require an explicit CLI
// error banner (⚠/■) or structured error lead (workerSummaryLeadRe).
var workerQuotaRe = regexp.MustCompile(`(?i)(usage limit|spending limit|billing limit|free trial|limit reached|hit your( \w+)? limit|reached your( \w+)? limit|quota (?:exceeded|reached|exhausted|limit)|exceeded your( current)? quota|insufficient[_\s-]+quota|resource.?exhausted|daily limit|weekly limit|monthly limit|rate[_\s-]*limit(?:ed|_error|exceeded)?\b|\bendpoint[_\s-]*rpm[_\s-]*exceeded\b|too many (?:active )?requests|\(\s*429\s*\)|exceeded\s+retry\s+limit\b|exceeds?\s+(?:the\s+)?context\s+window\b|context[_\s-]+(?:length|window)[_\s-]+exceeded\b|maximum\s+context\s+length\b|(?:input|prompt)\s+is\s+too\s+long\b|credit balance|insufficient (?:balance|credits?)|out of credits?|(?:please\s+)?(?:run|type|use)\s+/login\b|login\s+(?:reached\s+its\s+time\s+limit|timed?\s*out|expired|failed|required)\b|authentication\s+timed?\s*out\b|(?:oauth\s+)?token(?:\s+has)?\s+expired\b|(?:your\s+)?(?:login|session|credentials?)\s+(?:have\s+|has\s+)?(?:expired|timed?\s*out|reached\s+its\s+time\s+limit)\b|failed\s+to\s+authenticate\b|could\s+not\s+authenticate\b|run ['"]?(?:claude\s+auth\s+login|codex\s+login|(?:cursor-)?agent\s+login|pi\s+auth\s+login)['"]?|cursor login|not logged in|not signed in|please sign in|select login method|launch the cli without arguments to sign in|not authenticated|authentication required|authentication failed|unauthori[sz]ed|\bunauthenticated\b|\bpermission_denied\b|invalid api key|no api key|missing api key|api key is invalid|credentials or api key are invalid|failed to initialize session services|invalid model|unsupported model|unknown model|model not found|no models? (?:available|configured)|has no llm config\b|no provider is configured\b|rpc error\s+-32000\b|(?:\bapi error:\s*\d{3}\b|^api error\s*[:：])|server\s+error\s+mid-response|upstream stream error|stream error:\s*(?:unexpected status|.+)|failed_precondition|user\s+location\s+is\s+not\s+supported|region\s+is\s+not\s+supported|unsupported\s+region|not\s+available\s+in\s+your\s+(?:country|region)|country,\s*region,\s*or\s*territory\s+not\s+supported|service[\s_-]+unavailable|bad[\s_-]+gateway|gateway[\s_-]+timeout|temporarily unavailable|overloaded(?:_error)?\b|connection reset(?:\s+by\s+peer)?|\beconnreset\b|unexpected status \d{3}|(?:http(?:\s+error)?\s+|status(?:\s+code)?[\s:=]+)(?:401|403|404|429|500|502|503|504|529)\b|\bnot_found\s*\(\s*code\s+404\s*\)|\bagent\s+execution\s+terminated\s+due\s+to\s+error\b|\b(?:401\s+unauthorized|403\s+forbidden|429\s+too many (?:active )?requests|500\s+internal server error|502\s+bad gateway|503\s+service unavailable|504\s+gateway timeout|529\s+overloaded)\b|try again (?:at|in) |auth_unavailable|登录(?:超时|已?过期|已?失效|态已?(?:失效|过期)|状态已?(?:失效|过期))|未登录|请重新登录|账号被禁用|账号异常|` + workerContentBlockPattern + `|` + workerHardQuotaZh + `|额度已?(?:用完|耗尽|满)|配额(?:不足|已?用完|已?耗尽|已?满)|余额不足|登录二维码已过期|请求频率过高|触发限流|当前(?:网络出口落在了该引擎不支持的)?地区不支持|所在地区不支持)`)

// matchesWorkerErrorLine reports whether clean is a recognized CLI/API error, or
// a network transport failure framed by an explicit CLI error banner (⚠/■) or
// structured error lead (Error:/API Error:/Request failed...).
func matchesWorkerErrorLine(raw, clean string) bool {
	if workerQuotaRe.MatchString(clean) {
		return true
	}
	return (hasExplicitErrorPrefix(raw) || workerSummaryLeadRe.MatchString(clean)) &&
		networkTransportErrRe.MatchString(clean)
}

// workerSummaryLeadRe identifies lines in a worker's assistant transcript or
// terminal stop area that are structured CLI/API error outputs rather than
// normal prose or tool stdout discussing status codes or rate limits.
var workerSummaryLeadRe = regexp.MustCompile(`(?i)^(?:api error\b|error(?:\s+from\b|\s*[:：])|fatal\s*[:：]|rpc error\b|grpc error\b|request failed\b|api request failed\b|request\s+blocked\s+due\s+to\b|output\s+blocked\s+by\s+content\s+filtering\s+policy\b|prohibited_content\b|an error occurred\b|agent\s+execution\s+terminated\s+due\s+to\s+error\b|upstream stream error\b|stream error\b|server\s+error\s+mid-response\b|exceeded\s+retry\s+limit\b|your\s+input\s+exceeds\b|exceeds?\s+(?:the\s+)?context\s+window\b|context[_\s-]+(?:length|window)[_\s-]+exceeded\b|maximum\s+context\s+length\b|(?:input|prompt)\s+is\s+too\s+long\b|invalidparameter\b|failed_precondition\b|not_found\s*\(\s*code\s+404\s*\)|user\s+location\s+is\s+not\s+supported\b|region\s+is\s+not\s+supported\b|unsupported\s+region\b|resource_exhausted\b|unauthenticated\b|permission_denied\b|unavailable\b|service[\s_-]+unavailable\b|bad[\s_-]+gateway\b|gateway[\s_-]+timeout\b|too many (?:active )?requests\b|rate[_\s-]*limit(?:ed|_error|exceeded|\s+exceeded|\s+reached)?\b|endpoint[_\s-]*rpm[_\s-]*exceeded\b|overloaded(?:_error)?\b|connection reset\b|unexpected status\s+\d{3}\b|http(?:\s+error)?\s+(?:400|401|403|404|422|429|500|502|503|504|529)\b|status(?:\s+code)?[\s:=]+(?:400|401|403|404|422|429|500|502|503|504|529)\b|(?:401|403|429|500|502|503|504|529)\s+(?:unauthorized|forbidden|too many (?:active )?requests|internal server error|bad gateway|service unavailable|gateway timeout|overloaded)\b|invalid api key\b|no api key\b|missing api key\b|invalid model\b|unsupported model\b|unknown model\b|model not found\b|has no llm config\b|no provider is configured\b|authentication\s+(?:failed|required|timed?\s*out)\b|not authenticated\b|failed\s+to\s+authenticate\b|could\s+not\s+authenticate\b|not logged in\b|not signed in\b|please sign in\b|welcome to the antigravity cli\b|select login method\b|login\s+(?:reached\s+its\s+time\s+limit|timed?\s*out|expired|failed|required)\b|your\s+(?:login|session|token|oauth\s+token)\s+(?:has\s+)?(?:expired|timed?\s*out|reached\s+its\s+time\s+limit)\b|(?:oauth\s+)?token(?:\s+has)?\s+expired\b|(?:session|credentials?)\s+(?:have\s+|has\s+)?expired\b|(?:oauth|login)\s+error\b|unauthori[sz]ed\b|(?:third[\s-]*party\s+)?quota\s+(?:exceeded|reached|exhausted|limit)\b|insufficient[_\s-]+quota\b|exceeded your\b|usage limit\b|spending limit\b|billing limit\b|rate\s*/\s*usage\s+limit\b|you'?ve hit your\b|you have reached your\b|credit balance\b|insufficient (?:balance|credits?)\b|out of credits?\b|(?:please\s+)?(?:run|type|use)\s+/login\b|/login\s+(?:required|to\s+(?:sign\s+in|log\s*in|authenticate|continue))\b|run\s+['"]?(?:claude\s+auth\s+login|codex\s+login|(?:cursor-)?agent\s+login|pi\s+auth\s+login)['"]?|auth_unavailable\b|failed to (?:call|connect|initialize|stream|send|complete)\b|登录(?:超时|已?过期|已?失效|态已?(?:失效|过期)|状态已?(?:失效|过期))|未登录|请重新登录|账号被禁用|账号异常|触发风控|内容审核|敏感内容|` + workerHardQuotaZh + `|额度已?(?:用完|耗尽|满)|配额(?:不足|已?用完|已?耗尽|已?满)|余额不足|登录二维码已过期|请求频率过高|触发限流|当前(?:网络出口落在了该引擎不支持的)?地区不支持|所在地区不支持)`)

// workerNonRetryableRe matches permanent auth, permission, model, precondition,
// context-window, or quota errors that should fail immediately without backoff
// retries. Note: bare "exceeded retry limit" is intentionally NOT matched here
// so HTTP 429 / RPM rate-limit and 5xx variants can route into backoff retry,
// while non-429/5xx variants still fall through to non-retryable failure.
var workerNonRetryableRe = regexp.MustCompile(`(?i)(api error:\s*(?:400|401|403|404|422)\b|unexpected status\s*(?:400|401|403|404|422)\b|(?:http(?:\s+error)?\s+|status(?:\s+code)?[\s:=]+)(?:400|401|403|404|422)\b|\bnot_found\s*\(\s*code\s+404\s*\)|\b(?:401\s+unauthorized|403\s+forbidden)\b|exceeds?\s+(?:the\s+)?context\s+window\b|context[_\s-]+(?:length|window)[_\s-]+exceeded\b|maximum\s+context\s+length\b|(?:input|prompt)\s+is\s+too\s+long\b|\binvalidparameter\b|invalid api key|no api key|missing api key|api key is invalid|credentials or api key are invalid|(?:please\s+)?(?:run|type|use)\s+/login\b|login\s+(?:reached\s+its\s+time\s+limit|timed?\s*out|expired|failed|required)\b|authentication\s+timed?\s*out\b|(?:oauth\s+)?token(?:\s+has)?\s+expired\b|(?:your\s+)?(?:login|session|credentials?)\s+(?:have\s+|has\s+)?(?:expired|timed?\s*out|reached\s+its\s+time\s+limit)\b|failed\s+to\s+authenticate\b|could\s+not\s+authenticate\b|run ['"]?(?:claude\s+auth\s+login|codex\s+login|(?:cursor-)?agent\s+login|pi\s+auth\s+login)['"]?|cursor login|not logged in|not signed in|please sign in|select login method|launch the cli without arguments to sign in|not authenticated|authentication required|authentication failed|\bunauthori[sz]ed\b|\bunauthenticated\b|\bpermission_denied\b|auth_unavailable|invalid model|unsupported model|unknown model|model not found|no models? (?:available|configured)|has no llm config\b|no provider is configured\b|invalid_request_error|usage limit|spending limit|billing limit|free trial|hit your( \w+)? limit|reached your( \w+)? limit|quota (?:exceeded|reached|exhausted|limit)|exceeded your( current)? quota|insufficient[_\s-]+quota|daily limit|weekly limit|monthly limit|credit balance|insufficient (?:balance|credits?)|out of credits?|failed to initialize session services|登录(?:超时|已?过期|已?失效|态已?(?:失效|过期)|状态已?(?:失效|过期))|未登录|请重新登录|账号被禁用|账号异常|触发风控|内容审核|` + workerHardQuotaZh + `|额度已?(?:用完|耗尽|满)|配额(?:不足|已?用完|已?耗尽|已?满)|余额不足|登录二维码已过期)`)

// workerRateLimitRe matches transient HTTP 429 / RPM / rate-limit errors
// (including parenthesized "(429)", "too many active requests", RateLimitExceeded,
// and EndpointRPMExceeded) that benefit from longer jittered RPM-window backoff
// retries instead of failing immediately.
var workerRateLimitRe = regexp.MustCompile(`(?i)(?:(?:api error:\s*|unexpected status\s*|http(?:\s+error)?\s+|(?:last\s+)?status(?:\s+code)?[\s:=]+|code[\s:=]+)429\b|\(\s*429\s*\)|\b429\s+too\s+many\s+(?:active\s+)?requests\b|\btoo\s+many\s+(?:active\s+)?requests\b|\brate[_\s-]*limit(?:ed|_error|exceeded|\s+exceeded|\s+reached)?\b|\bendpoint[_\s-]*rpm[_\s-]*exceeded\b|请求频率过高|触发限流)`)

func isWorkerRateLimitError(msg string) bool {
	return workerRateLimitRe.MatchString(strings.TrimSpace(msg))
}

// workerCLIAuthErrRe matches CLI login/session expiry failures so worker error
// triggers give the router and human an explicit re-authentication hint.
var workerCLIAuthErrRe = regexp.MustCompile(`(?i)((?:please\s+)?(?:run|type|use)\s+/login\b|/login\b|login\s+(?:reached\s+its\s+time\s+limit|timed?\s*out|expired|failed|required)\b|authentication\s+timed?\s*out\b|(?:oauth\s+)?token(?:\s+has)?\s+expired\b|(?:your\s+)?(?:login|session|credentials?)\s+(?:have\s+|has\s+)?(?:expired|timed?\s*out|reached\s+its\s+time\s+limit)\b|not logged in|not signed in|please sign in|select login method|signing\s+in\.{0,3}|your\s+browser\s+should\s+open\s+automatically|launch\s+the\s+cli\s+without\s+arguments\s+to\s+sign\s+in|run\s+['"]?(?:claude\s+auth\s+login|codex\s+login|(?:cursor-)?agent\s+login|pi\s+auth\s+login)['"]?|cursor login|登录(?:超时|已?过期|已?失效|态已?(?:失效|过期)|状态已?(?:失效|过期))|未登录|请重新登录)`)

// workerRegionRestrictedRe matches geographic/region-restricted API rejections
// (e.g. HTTP 400 FAILED_PRECONDITION + "User location is not supported for the
// API use") that commonly occur on transient proxy node drift and deserve one
// short silent retry before surfacing a plain-language notice.
var workerRegionRestrictedRe = regexp.MustCompile(`(?i)(?:user\s+location\s+is\s+not\s+supported(?:\s+for\s+the\s+api\s+use)?|location\s+is\s+not\s+supported|region\s+is\s+not\s+supported|unsupported\s+region|not\s+available\s+in\s+your\s+(?:country|region)|country,\s*region,\s*or\s*territory\s+not\s+supported|location_not_supported|region_restricted|当前网络出口落在了该引擎不支持的地区|当前地区不支持|所在地区不支持)`)

func isRegionRestrictedError(msg string) bool {
	return workerRegionRestrictedRe.MatchString(strings.TrimSpace(msg))
}

func isWorkerCLIAuthError(msg string) bool {
	return workerCLIAuthErrRe.MatchString(strings.TrimSpace(msg))
}

// workerRetryableRe matches transient upstream, overload, rate-limit, and
// transport errors eligible for bounded exponential-backoff retry.
var workerRetryableRe = regexp.MustCompile(`(?i)(api error:\s*(?:429|500|502|503|504|529)\b|unexpected status\s*(?:429|500|502|503|504|529)\b|(?:http(?:\s+error)?\s+|status(?:\s+code)?[\s:=]+)(?:429|500|502|503|504|529)\b|\(\s*429\s*\)|\b(?:429|500|502|503|504|529)\b(?:\s*(?:too many (?:active )?requests|internal server error|bad gateway|service unavailable|gateway timeout|overloaded))?|upstream stream error|stream error|server\s+error\s+mid-response|the\s+response\s+above\s+may\s+be\s+incomplete|api\s+error:\s*server\s+error\b|internal\s+server\s+error|overloaded(?:_error)?\b|rate[_\s-]*limit(?:ed|_error|exceeded|\s+exceeded|\s+reached)?\b|\bendpoint[_\s-]*rpm[_\s-]*exceeded\b|too many (?:active )?requests|service[\s_-]+unavailable|\btemporarily unavailable\b|bad[\s_-]+gateway|gateway[\s_-]+timeout|` + networkTransportErrPattern + `|请求频率过高|触发限流)`)

// quotaResetHint captures an extracted quota reset duration or clock time from
// a provider error message (e.g. "Resets in 4h 12m" or "Resets at 15:00 UTC").
type quotaResetHint struct {
	Text    string
	IsClock bool // true for wall-clock times ("15:00 UTC"), false for relative durations ("4h 12m")
}

// strongQuotaExhaustedRe matches unambiguous deterministic quota, usage-window,
// billing, or credit exhaustion errors that can never be resolved by short
// backoff retries.
var strongQuotaExhaustedRe = regexp.MustCompile(`(?i)(?:quota\s+(?:reached|exceeded|exhausted|limit)|exceeded\s+your(?:\s+\w+){0,2}\s+quota|\binsufficient[_\s-]+quota\b|usage\s+limit|spending\s+limit|billing\s+limit|(?:daily|weekly|monthly|5[\s-]*hour)\s+limit|free\s+trial(?:\s+(?:ended|expired|limit|quota))?|(?:rate\s*/\s*usage|plan|account|model|third[\s-]*party)\s+(?:quota|limit)\s+(?:reached|exceeded|exhausted)|(?:you'?ve\s+|you\s+have\s+)?(?:hit|reached)\s+your(?:\s+\w+){0,2}\s+limit|credit\s+balance(?:\s+is)?\s+too\s+low|\bcredit\s+balance\b|insufficient\s+(?:balance|credits?)|out\s+of\s+credits?|\bresets?\s+in\s+\d+\s*(?:d|days?|h|hrs?|hours?|m|mins?|minutes?)\b|` + workerHardQuotaZh + `|额度已?(?:用完|耗尽|满|不足|达到上限)|配额(?:不足|已?用完|已?耗尽|已?满)|余额不足|积分不足)`)

// genericLimitReachedRe catches generic "limit reached" messages (e.g.
// "rate/usage limit reached", "plan limit reached") while transientRateBurstRe
// excludes short per-second/per-minute RPM/TPM burst limits that are still
// eligible for short backoff retry.
var (
	genericLimitReachedRe = regexp.MustCompile(`(?i)\blimit\s+reached\b`)
	transientRateBurstRe  = regexp.MustCompile(`(?i)(?:requests?\s+per\s+(?:min(?:ute)?|sec(?:ond)?)|tokens?\s+per\s+(?:min(?:ute)?|sec(?:ond)?)|\b(?:rpm|tpm|qps)\b|try\s+again\s+in\s+\d+\s*s(?:ec(?:ond)?s?)?\b)`)
	quotaResetInRe        = regexp.MustCompile(`(?i)\bresets?\s+in\s+(\d+\s*(?:d|days?|h|hrs?|hours?|m|mins?|minutes?)(?:\s*,?\s*(?:and\s+)?\d+\s*(?:h|hrs?|hours?|m|mins?|minutes?|s|secs?|seconds?))?)`)
	quotaResetParenInRe   = regexp.MustCompile(`(?i)\bresets?\s*\(\s*(?:in\s+)?(\d+\s*(?:d|days?|h|hrs?|hours?|m|mins?|minutes?)(?:\s*,?\s*(?:and\s+)?\d+\s*(?:h|hrs?|hours?|m|mins?|minutes?|s|secs?|seconds?))?)\s*\)`)
	quotaResetAtRe        = regexp.MustCompile(`(?i)\bresets?\s+(?:at\s+)?(\d{1,2}(?::\d{2})?\s*(?:am|pm)(?:\s+[A-Z]{2,5})?|\d{1,2}:\d{2}(?:\s+[A-Z]{2,5})?)`)
	quotaResetParenAtRe   = regexp.MustCompile(`(?i)\bresets?\s*\(\s*(?:at\s+)?(\d{1,2}(?::\d{2})?\s*(?:am|pm)(?:\s+[A-Z]{2,5})?|\d{1,2}:\d{2}(?:\s+[A-Z]{2,5})?)\s*\)`)
	quotaResetZhInRe      = regexp.MustCompile(`(?:预计|将在)?\s*(\d+\s*(?:天|小时|分钟)(?:\s*\d+\s*(?:小时|分钟))?)\s*后重置`)
)

// isQuotaExhaustedError reports whether msg represents a deterministic quota,
// usage-window, or credit exhaustion failure (as opposed to transient 5xx,
// transport, overload, or short per-minute rate-limit bursts).
func isQuotaExhaustedError(msg string) bool {
	s := strings.TrimSpace(msg)
	if s == "" {
		return false
	}
	if hardQuotaLineMatches(s) {
		return true
	}
	if genericLimitReachedRe.MatchString(s) && !transientRateBurstRe.MatchString(s) && !workerHardQuotaNegEnRe.MatchString(s) {
		return true
	}
	return false
}

// extractQuotaResetHint parses a concise reset window or clock time from a
// provider quota-exhausted message (e.g. "Resets in 4h 12m" -> "4h 12m").
func extractQuotaResetHint(msg string) quotaResetHint {
	s := strings.TrimSpace(msg)
	if s == "" {
		return quotaResetHint{}
	}
	if m := quotaResetInRe.FindStringSubmatch(s); len(m) > 1 {
		v := strings.TrimSpace(strings.Join(strings.Fields(m[1]), " "))
		v = strings.TrimRight(v, ".,;。；")
		if v != "" {
			return quotaResetHint{Text: clip(v, 36), IsClock: false}
		}
	}
	if m := quotaResetParenInRe.FindStringSubmatch(s); len(m) > 1 {
		v := strings.TrimSpace(strings.Join(strings.Fields(m[1]), " "))
		v = strings.TrimRight(v, ".,;。；")
		if v != "" {
			return quotaResetHint{Text: clip(v, 36), IsClock: false}
		}
	}
	if m := quotaResetZhInRe.FindStringSubmatch(s); len(m) > 1 {
		v := strings.TrimSpace(strings.Join(strings.Fields(m[1]), " "))
		if v != "" {
			return quotaResetHint{Text: clip(v, 36), IsClock: false}
		}
	}
	if m := quotaResetAtRe.FindStringSubmatch(s); len(m) > 1 {
		v := strings.TrimSpace(strings.Join(strings.Fields(m[1]), " "))
		v = strings.TrimRight(v, ".,;。；")
		if v != "" {
			return quotaResetHint{Text: clip(v, 36), IsClock: true}
		}
	}
	if m := quotaResetParenAtRe.FindStringSubmatch(s); len(m) > 1 {
		v := strings.TrimSpace(strings.Join(strings.Fields(m[1]), " "))
		v = strings.TrimRight(v, ".,;。；")
		if v != "" {
			return quotaResetHint{Text: clip(v, 36), IsClock: true}
		}
	}
	return quotaResetHint{}
}

// classifyRouterQuotaError distinguishes deterministic quota exhaustion (which
// should skip backoff retries immediately) from transient network/5xx/rate
// jitter, and extracts any reset-time hint present in the error message. Claude
// Code's "Context limit reached" is no quota: it gets a fresh session.
func classifyRouterQuotaError(msg string) (bool, quotaResetHint) {
	if contextLimitBannerRe.MatchString(msg) || !isQuotaExhaustedError(msg) {
		return false, quotaResetHint{}
	}
	return true, extractQuotaResetHint(msg)
}

// workerHardQuotaRule is the confirmation key used to gate a hard-quota
// terminal abort through the same short re-scan window as CLI auth walls, so a
// quota line that scrolls past within one tick never kills a live worker.
const workerHardQuotaRule = "hard-quota"

var (
	// workerCLIRetryLoopRe matches an explicit CLI retry banner ("Retrying…",
	// "attempt 2/10", "retry in 30s", "正在重试"), not the bare word "retry" that
	// appears in code, diffs, docs, and test logs.
	workerCLIRetryLoopRe = regexp.MustCompile(`(?i)(?:\bretrying\b|\bretry(?:ing)?\s+(?:in|after|attempt)\b|\bretry\s+\d+\s*(?:/|of)\s*\d+\b|\battempt\s+\d+\s*(?:/|of)\s*\d+\b|\bretry\s+in\s+\d+\s*(?:s|sec|seconds?|m|min|minutes?)\b|重试\s*\d+\s*(?:/|of)\s*\d+|正在重试|自动重试|重试中)`)
	// workerHardQuotaContextRe requires explicit error context near the
	// hard-quota phrase so ordinary prose about quotas is not read as a CLI
	// terminal error.
	workerHardQuotaContextRe = regexp.MustCompile(`(?i)(?:429|api\s*error|error\s*[:：]|请求失败|request\s+failed)`)
	// workerStartupQuotaContextRe matches deterministic CLI fatal/error context
	// emitted during worker initialization (before any assistant turn exists).
	workerStartupQuotaContextRe = regexp.MustCompile(`(?i)(?:429|api\s*error|error\s*[:：]|fatal\s*[:：]|rpc\s+error|⚠\s*error|请求失败|request\s+failed|insufficient[_\s-]+quota|resource_exhausted|quota[_\s-]+exceeded|credit\s+balance)`)
)

// WorkerQuotaExhaustedError reports deterministic (non-retryable) quota
// exhaustion detected while initializing or starting a worker, carrying
// structured metadata so the Hub aborts fast instead of waiting out startup
// timeouts and gives the Router actionable engine-switch context.
type WorkerQuotaExhaustedError struct {
	Kind      string         `json:"kind"`
	Reason    string         `json:"reason"`
	ResetHint quotaResetHint `json:"reset_hint,omitempty"`
	Phase     string         `json:"phase,omitempty"`
}

func (e *WorkerQuotaExhaustedError) Error() string {
	if e == nil {
		return ""
	}
	msg := strings.TrimSpace(e.Reason)
	if msg == "" {
		msg = "quota exhausted"
	}
	phase := orStr(strings.TrimSpace(e.Phase), "startup")
	if e.ResetHint.Text != "" {
		return fmt.Sprintf("%s quota exhausted during %s (resets %s): %s", orStr(e.Kind, "worker"), phase, e.ResetHint.Text, msg)
	}
	return fmt.Sprintf("%s quota exhausted during %s: %s", orStr(e.Kind, "worker"), phase, msg)
}

func workerQuotaTriggerMeta(w *Worker, kind, summary string, reset quotaResetHint, phase string) map[string]string {
	meta := workerTriggerMeta(w, workerTriggerError, summary)
	meta["error_kind"] = "quota_exhausted"
	meta["quota_exhausted"] = "true"
	meta["non_retryable"] = "true"
	if canon := canonicalEngineKind(kind); canon != "" {
		meta["engine"] = canon
	}
	if phase != "" {
		meta["phase"] = phase
	}
	if reset.Text != "" {
		meta["reset_hint"] = reset.Text
	}
	return meta
}

func lineEchoesIgnoreSpan(line string, spans []string) bool {
	normLine := strings.ToLower(strings.Join(strings.Fields(line), " "))
	if normLine == "" {
		return false
	}
	for _, raw := range spans {
		normSpan := strings.ToLower(strings.Join(strings.Fields(raw), " "))
		if len(normSpan) < 12 {
			continue
		}
		if strings.Contains(normLine, normSpan) || (len(normLine) >= 16 && strings.Contains(normSpan, normLine)) {
			return true
		}
	}
	return false
}

// quotaExhaustedDialog represents a live interactive CLI menu presented after
// hitting a deterministic quota, usage-window, or AI-credits limit (such as
// Antigravity's "Quota limit reached" -> Add AI credits / Switch model / Not
// now / Wait until quota resets ..., or equivalent Claude/Codex/Gemini quota
// limit popups).
type quotaExhaustedDialog struct {
	Reason        string
	Context       string
	ResetHint     quotaResetHint
	DismissChoice *Choice
}

var (
	// quotaDialogMetaProseRe rejects human design/task/test prompts that merely
	// discuss quota dialogs (e.g. "Design choice for Quota limit reached menu").
	quotaDialogMetaProseRe = regexp.MustCompile(`(?i)(?:^\s*(?:how\s+should|what\s+should|which\s+|should\s+we|do\s+you\s+want|would\s+you\s+like\s+to\s+(?:implement|design|fix|test|handle))\b|\b(?:design\s+choice|implement|refactor|unit\s+test|regression|bug\s+fix|pull\s+request|issue\s+#)\b|(?:如何处理|怎么处理|方案选择|实现思路|测试用例))`)
	// quotaDialogPermVetoRe strictly excludes tool-permission, folder-trust, and
	// hooks-review confirmations so ask-before-tool dialogs are never touched.
	quotaDialogPermVetoRe = regexp.MustCompile(`(?i)(?:\brun\s+this\s+command\b|\brequesting\s+permission\s+for\b|\bdo\s+you\s+want\s+to\s+(?:proceed|run)\b|\ballow\s+(?:this\s+command|access\s+to|calling\s+this\s+tool)\b|\bpermission\s+to\s+(?:run|read|write|edit)\b|\btrust\s+(?:this\s+folder|the\s+contents|hooks)\b|\bhooks\s+need\s+review\b|\bcontinue\s+without\s+trusting\b|\breview\s+hooks\b)`)
	// quotaDialogQuestionBoxRe matches Codex's question box (request_user_input).
	quotaDialogQuestionBoxRe = regexp.MustCompile(`(?im)^\s*Question \d+/\d+\b|\benter to submit (?:answer|all)\b|\btab to add notes\b`)
	// quotaDialogPermChoiceRe vetoes menus whose choices are tool/trust approvals.
	quotaDialogPermChoiceRe = regexp.MustCompile(`(?i)(?:^yes,\s*(?:run|allow|proceed|trust|and\s+always\s+allow|and\s+don't\s+ask)|\balways\s+allow\b|\ballow\s+once\b|\btrust\s+and\s+continue\b|\bcontinue\s+without\s+trusting\b|\breview\s+hooks\b)`)
	// quotaDialogStrongChoiceRe matches unmistakable quota-recovery actions:
	// buying credits / upgrading plan, switching or falling back to another
	// model/tier, or waiting for quota reset. Generic "Switch to <env>" or
	// "Fall back to <cache>" choices are intentionally excluded.
	quotaDialogStrongChoiceRe = regexp.MustCompile(`(?i)(?:\badd\s+(?:ai\s+)?credits?\b|\b(?:buy|purchase)\s+(?:ai\s+)?credits?\b|\b(?:add\s+)?extra\s+usage\b|\bupgrade\s+(?:(?:your\s+)?(?:plan|account|subscription|tier)|to\s+(?:pro|max|ultra|plus|team|enterprise|paid|a\s+paid|higher)\b)|\bmanage\s+billing\b|\badd\s+billing\b|\bswitch\s+models?\b|\bchange\s+models?\b|\b(?:try|use|select|choose)\s+another\s+model\b|\b(?:switch|fall\s*back)\s+to\s+(?:another\s+model|a\s+(?:different|smaller|lighter|cheaper|faster|fallback)\s+model|(?:the\s+)?fallback\s+model|model\b|(?:claude|gemini|gpt|chatgpt|o[134]|sonnet|opus|haiku|flash|pro|mini|nano|codex|deepseek|qwen|kimi|glm|minimax|doubao|composer|free\s+tier|lower\s+tier)\b)|\bwait\s+until\s+(?:quota|limit|usage)\s+resets?\b|\bwait\s+for\s+(?:quota|limit|usage)(?:\s+to\s+reset)?\b|\bstop\s+and\s+wait\s+for\s+(?:limit|quota)\b|\bwait\s+until\b[^\n]{0,32}\bresets?\b|购买额度|充值额度|添加额度|升级套餐|切换模型|换个?模型|等待(?:额度|配额|用量)?重置)`)
	// quotaDialogDismissChoiceRe matches safe non-destructive menu dismissal options.
	quotaDialogDismissChoiceRe = regexp.MustCompile(`(?i)^(?:\s*)(?:not\s+now|dismiss|cancel|close|skip|stop|try\s+again\s+later|maybe\s+later|no\s+thanks|exit|暂不(?:处理|切换)?|稍后(?:再说|重试)?|取消|关闭|忽略)(?:\b|$|[\s(（·—\-])`)
	// quotaDialogPreferDismissRe prefers explicit "Not now"/"Dismiss"/"Cancel"
	// over generic "Stop"/"Skip" when selecting a dismiss choice.
	quotaDialogPreferDismissRe = regexp.MustCompile(`(?i)^(?:\s*)(?:not\s+now|dismiss|cancel|close|maybe\s+later|no\s+thanks|暂不(?:处理|切换)?|稍后(?:再说|重试)?|取消|关闭)(?:\b|$|[\s(（·—\-])`)
)

// quotaDialogQuestionVetoed performs a whole-question veto before line-by-line
// quota header matching. Any interrogative line, meta/design prose, or
// multi-select tab chrome (☐/☒) anywhere in the prompt rejects the entire
// dialog so multi-line business questions mentioning "daily limit" are never
// misclassified as CLI quota popups.
func quotaDialogQuestionVetoed(lines []string) bool {
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if approvalTabLineRe.MatchString(t) || strings.ContainsAny(t, "☐☒") {
			return true
		}
		clean := trimWorkerErrorLine(t)
		if clean == "" {
			continue
		}
		if strings.HasSuffix(clean, "?") || strings.HasSuffix(clean, "？") {
			return true
		}
		if quotaDialogMetaProseRe.MatchString(clean) {
			return true
		}
	}
	return false
}

func quotaDialogContextSnippet(lines []string, ignoreSpans []string) string {
	var parts []string
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if t == "" || isToolOutputLine(t) || looksLikeToolJSONLine(t) ||
			isCodeOrDiffLine(t) || isDetectorSourceOrGrepLine(t) ||
			lineEchoesIgnoreSpan(t, ignoreSpans) {
			continue
		}
		if clean := trimWorkerErrorLine(t); clean != "" {
			parts = append(parts, clean)
		}
	}
	return clip(strings.Join(parts, "\n"), 500)
}

func quotaDialogHeaderLine(lines []string, ignoreSpans []string) string {
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if t == "" || isToolOutputLine(t) || looksLikeToolJSONLine(t) ||
			isCodeOrDiffLine(t) || isDetectorSourceOrGrepLine(t) ||
			lineEchoesIgnoreSpan(t, ignoreSpans) {
			continue
		}
		clean := trimWorkerErrorLine(t)
		if clean == "" {
			continue
		}
		if strings.HasSuffix(clean, "?") || strings.HasSuffix(clean, "？") {
			continue
		}
		if quotaDialogMetaProseRe.MatchString(clean) || transientRateBurstRe.MatchString(clean) {
			continue
		}
		if isQuotaExhaustedError(clean) {
			return clip(clean, 200)
		}
	}
	return ""
}

// detectQuotaExhaustedDialog identifies a live interactive quota/credits limit
// popup (such as Antigravity's "Quota limit reached" -> Add AI credits / Switch
// model / Not now / Wait until quota resets ...). It requires BOTH a declarative
// quota-exhausted dialog header AND quota-recovery menu choices, while strictly
// rejecting tool/command permission prompts, folder-trust/hooks dialogs, and
// interrogative human questions.
func detectQuotaExhaustedDialog(screen string, opts cliAuthDetectOptions) (quotaExhaustedDialog, bool) {
	a, asks := screenAsk(screen)
	if !asks && a.cursors != 1 {
		return quotaExhaustedDialog{}, false
	}
	return quotaDialogIn(a, opts)
}

func quotaDialogIn(a Approval, opts cliAuthDetectOptions) (quotaExhaustedDialog, bool) {
	if a.idleBelow || a.after > maxBelowMenu || len(a.Choices) < 2 {
		return quotaExhaustedDialog{}, false
	}
	if _, isBypassPerm := bypassCommandChoice(a); isBypassPerm {
		return quotaExhaustedDialog{}, false
	}
	if quotaDialogPermVetoRe.MatchString(a.Question) {
		return quotaExhaustedDialog{}, false
	}
	if a.question || quotaDialogQuestionBoxRe.MatchString(a.Screen+"\n"+a.Hint) {
		return quotaExhaustedDialog{}, false // the agent asks the human, about quotas maybe
	}

	var strongCount, dismissCount int
	var preferDismiss, fallbackDismiss *Choice
	choiceTexts := make([]string, 0, len(a.Choices)*2)
	for i := range a.Choices {
		c := a.Choices[i]
		lbl := strings.TrimSpace(c.Label)
		desc := strings.TrimSpace(c.Desc)
		full := strings.TrimSpace(lbl + " " + desc)
		if lbl != "" {
			choiceTexts = append(choiceTexts, lbl)
		}
		if desc != "" {
			choiceTexts = append(choiceTexts, desc)
		}
		if quotaDialogPermChoiceRe.MatchString(lbl) {
			return quotaExhaustedDialog{}, false
		}
		if quotaDialogStrongChoiceRe.MatchString(full) {
			strongCount++
			continue
		}
		if quotaDialogDismissChoiceRe.MatchString(lbl) {
			dismissCount++
			cp := c
			if quotaDialogPreferDismissRe.MatchString(lbl) {
				if preferDismiss == nil {
					preferDismiss = &cp
				}
			} else if fallbackDismiss == nil {
				fallbackDismiss = &cp
			}
		}
	}
	if strongCount < 1 || (strongCount < 2 && dismissCount < 1) {
		return quotaExhaustedDialog{}, false
	}

	sLines := strings.Split(strings.ReplaceAll(a.Screen, "\r\n", "\n"), "\n")
	var screenHeader []string
	for _, l := range sLines {
		if numberedRe.MatchString(l) || cursorRe.MatchString(l) {
			break
		}
		if approvalTabLineRe.MatchString(strings.TrimSpace(l)) || strings.ContainsAny(l, "☐☒") {
			return quotaExhaustedDialog{}, false
		}
		screenHeader = append(screenHeader, l)
	}

	var headerLines []string
	if strings.TrimSpace(a.Question) != "" {
		headerLines = strings.Split(strings.ReplaceAll(a.Question, "\r\n", "\n"), "\n")
	} else {
		// Fallback when a titled frame wasn't extracted into a.Question: inspect
		// non-choice lines in a.Screen above the options.
		headerLines = screenHeader
	}
	if quotaDialogQuestionVetoed(headerLines) {
		return quotaExhaustedDialog{}, false
	}
	reason := quotaDialogHeaderLine(headerLines, opts.IgnoreSpans)
	if reason == "" {
		return quotaExhaustedDialog{}, false
	}
	if transientRateBurstRe.MatchString(a.Question) {
		return quotaExhaustedDialog{}, false
	}

	ctxSnippet := quotaDialogContextSnippet(headerLines, opts.IgnoreSpans)
	resetSource := firstNonEmpty(ctxSnippet, a.Question, reason) + "\n" + strings.Join(choiceTexts, "\n")
	reset := extractQuotaResetHint(resetSource)
	dismiss := preferDismiss
	if dismiss == nil {
		dismiss = fallbackDismiss
	}
	return quotaExhaustedDialog{
		Reason:        reason,
		Context:       firstNonEmpty(ctxSnippet, reason),
		ResetHint:     reset,
		DismissChoice: dismiss,
	}, true
}

func formatQuotaDialogLastError(dlg quotaExhaustedDialog) string {
	msg := strings.TrimSpace(dlg.Reason)
	if msg == "" {
		msg = "Quota limit reached"
	}
	if dlg.ResetHint.Text != "" && !strings.Contains(strings.ToLower(msg), strings.ToLower(dlg.ResetHint.Text)) {
		if dlg.ResetHint.IsClock {
			msg = fmt.Sprintf("%s (resets %s)", msg, dlg.ResetHint.Text)
		} else {
			msg = fmt.Sprintf("%s (resets in %s)", msg, dlg.ResetHint.Text)
		}
	}
	return clip(msg, 200)
}

func formatWorkerQuotaDialogTrigger(workerName, kind string, dlg quotaExhaustedDialog, dismissed bool) string {
	spec := cliAuthSpecFor(kind)
	resetNote := ""
	if dlg.ResetHint.Text != "" {
		if dlg.ResetHint.IsClock {
			resetNote = " (resets " + dlg.ResetHint.Text + ")"
		} else {
			resetNote = " (resets in " + dlg.ResetHint.Text + ")"
		}
	}
	state := "still open"
	if dismissed {
		state = "dismissed"
	}
	return fmt.Sprintf(
		"worker %s stopped on an error: quota limit reached (kind=%s, %s%s; non-retryable; quota dialog %s):\n%s\nSwitch model/engine or inform human.",
		workerName, spec.WebKind, spec.DisplayName, resetNote, state, clip(dlg.Reason, 400),
	)
}

// dismissQuotaExhaustedDialog exits a live CLI quota-limit popup via its
// "Not now" / "Dismiss" choice (falling back to Esc) and invalidates herdr's
// 3s screen-status cache so the pane stops reporting "blocked" immediately.
func (sp *Super) dismissQuotaExhaustedDialog(ctx context.Context, paneID, screen string, dlg quotaExhaustedDialog) bool {
	if sp == nil || sp.s == nil || sp.s.herdr == nil || strings.TrimSpace(paneID) == "" {
		return false
	}
	now := sp.now()
	sp.mu.Lock()
	if sp.lastAnswer == nil {
		sp.lastAnswer = map[string]time.Time{}
	}
	if prev := sp.lastAnswer[paneID]; !prev.IsZero() && now.Sub(prev) < 3*time.Second {
		sp.mu.Unlock()
		return false
	}
	sp.lastAnswer[paneID] = now
	sp.mu.Unlock()

	choice := Choice{Keys: []string{"esc"}}
	if dlg.DismissChoice != nil {
		choice = *dlg.DismissChoice
	}
	if err := sp.s.chooseShown(ctx, paneID, screen, choice); err != nil {
		log.Printf("quota dialog dismiss failed on %s: %v", paneID, err)
		return false
	}
	sp.s.herdr.invalidateScreenProbe(paneID)
	return true
}

// handleWorkerQuotaDialog fast-classifies a live quota-exhausted interactive
// menu on a worker pane: it immediately dismisses the popup, marks the worker
// as quota-exhausted error (skipping the 28s bypass dialog grace and avoiding
// false orange approval prompts), and immediately notifies the Router to switch
// model/engine. Returns true when screen matched a quota-exhausted popup.
func (sp *Super) handleWorkerQuotaDialog(ctx context.Context, obs workerObservation, paneID, screen, phase string) bool {
	if sp == nil || obs.name == "" || strings.TrimSpace(screen) == "" {
		return false
	}
	sp.mu.Lock()
	w := sp.observedWorkerLocked(obs)
	if w == nil {
		sp.mu.Unlock()
		return false
	}
	snapshot := Worker{Name: w.Name, Task: w.Task, Kind: w.Kind, PaneID: w.PaneID}
	sp.mu.Unlock()

	dlg, ok := detectQuotaExhaustedDialog(screen, sp.workerAuthDetectOptions(&snapshot))
	if !ok {
		return false
	}
	targetPane := firstNonEmpty(paneID, snapshot.PaneID, obs.paneID)
	if sp.s != nil && sp.s.tellsDialogs(targetPane) {
		return false // the agent asks this itself: a question for the human, whatever it is about
	}
	dismissed := sp.dismissQuotaExhaustedDialog(ctx, targetPane, screen, dlg)

	errMsg := formatQuotaDialogLastError(dlg)
	sp.mu.Lock()
	w = sp.observedWorkerLocked(obs)
	if w == nil {
		sp.mu.Unlock()
		return true
	}
	kind := w.Kind
	alreadyQuotaErr := w.Status == workerStatusError && isQuotaExhaustedError(w.LastError)
	if !alreadyQuotaErr {
		if !sp.transitionWorkerAPIErrorLocked(w, errMsg, false, 0) {
			sp.mu.Unlock()
			return true
		}
		sp.ingestLocked("worker", w.Thread, w.Name, formatWorkerQuotaDialogTrigger(w.Name, kind, dlg, dismissed), "", "", w.Name,
			workerQuotaTriggerMeta(w, kind, errMsg, dlg.ResetHint, orStr(phase, "turn")))
		sp.changedLocked()
	}
	sp.mu.Unlock()

	if !alreadyQuotaErr {
		if sp.s != nil {
			sp.s.onWorkerSettledQuota(kind)
		}
		log.Printf("worker %s: fast-classified quota-exhausted dialog (kind=%s, phase=%s, reset=%q): %s",
			obs.name, kind, orStr(phase, "turn"), dlg.ResetHint.Text, dlg.Reason)
	}
	return true
}

// detectWorkerStartupQuotaScreen scans a worker startup/init screen snapshot
// for deterministic (non-retryable) quota exhaustion — an interactive quota
// limit popup, an explicit CLI retry loop (workerHardQuotaLine), or a fatal
// init-time quota error line before any assistant reply exists — while ignoring
// task echoes, tool output, code, diffs, and transient per-minute rate bursts.
func detectWorkerStartupQuotaScreen(screen string, opts cliAuthDetectOptions) (string, quotaResetHint, bool) {
	if dlg, ok := detectQuotaExhaustedDialog(screen, opts); ok {
		return dlg.Reason, dlg.ResetHint, true
	}
	tail := workerActiveScreenLines(screen, opts)
	if msg, ok := workerHardQuotaLine(tail); ok && !lineEchoesIgnoreSpan(msg, opts.IgnoreSpans) {
		return msg, extractQuotaResetHint(msg), true
	}
	filtered := make([]screenLineInfo, 0, len(tail))
	for _, info := range tail {
		t := info.trimmed
		if info.isTool || isToolOutputLine(t) || looksLikeToolJSONLine(t) ||
			isCodeOrDiffLine(t) || isDetectorSourceOrGrepLine(t) ||
			lineEchoesIgnoreSpan(t, opts.IgnoreSpans) {
			continue
		}
		filtered = append(filtered, info)
	}
	for i, info := range filtered {
		line := trimWorkerErrorLine(info.trimmed)
		if line == "" || !hardQuotaLineMatches(line) {
			continue
		}
		lo, hi := max(0, i-2), min(len(filtered)-1, i+2)
		parts := make([]string, 0, hi-lo+1)
		for _, w := range filtered[lo : hi+1] {
			parts = append(parts, w.trimmed)
		}
		window := strings.Join(parts, "\n")
		if transientRateBurstRe.MatchString(window) || !workerStartupQuotaContextRe.MatchString(window) {
			continue
		}
		clipped := clip(line, 200)
		return clipped, extractQuotaResetHint(window), true
	}
	return "", quotaResetHint{}, false
}

// workerTaskEchoLine reports whether a screen line is just the worker's own task
// brief echoed back by the CLI (for example a prompt that literally mentions
// "usage limit" or "retry"), so a brief about quota detection never aborts its
// own worker.
// detectWorkerHardQuotaScreen scans the bottom active tail of a terminal screen
// snapshot for a deterministic hard-quota exhaustion error (e.g. HTTP 429 plus
// "已达到 模型套餐 用量上限", "insufficient_quota", or "Individual quota
// reached") while the CLI is stuck in its own retry loop, which can never
// succeed. It returns the matched error line; transient per-minute RPM bursts
// are left to the normal backoff path.
//
// To avoid killing a live worker whose screen merely contains code, diffs,
// detector source, test logs, or the worker's own brief, it:
//   - only inspects the tail after the last normal assistant reply (a past
//     turn's quota banner never leaks into a recovered turn);
//   - uses the shared screen boundary to drop tool output and task echoes,
//     and ignores code, diffs, and detector source;
//   - requires an explicit CLI retry banner in the same bottom window as the
//     hard-quota line.
func detectWorkerHardQuotaScreen(screen, task string) (string, bool) {
	return workerHardQuotaLine(workerActiveScreenLines(screen, cliAuthDetectOptions{IgnoreSpans: []string{task}}))
}

func workerHardQuotaLine(tail []screenLineInfo) (string, bool) {
	filtered := make([]screenLineInfo, 0, len(tail))
	for _, info := range tail {
		t := info.trimmed
		if info.isTool || isToolOutputLine(t) || looksLikeToolJSONLine(t) ||
			isCodeOrDiffLine(t) || isDetectorSourceOrGrepLine(t) {
			continue
		}
		filtered = append(filtered, info)
	}
	if len(filtered) == 0 {
		return "", false
	}

	for i, info := range filtered {
		line := trimWorkerErrorLine(info.trimmed)
		if line == "" || !hardQuotaLineMatches(line) {
			continue
		}
		lo, hi := i-2, i+2
		if lo < 0 {
			lo = 0
		}
		if hi >= len(filtered) {
			hi = len(filtered) - 1
		}
		parts := make([]string, 0, hi-lo+1)
		for _, w := range filtered[lo : hi+1] {
			parts = append(parts, w.trimmed)
		}
		window := strings.Join(parts, "\n")
		// The CLI retry banner must sit in the same bottom window as the quota
		// line: a retry banner elsewhere on screen does not prove this quota
		// failure is what the CLI keeps retrying.
		if !workerCLIRetryLoopRe.MatchString(window) {
			continue
		}
		if transientRateBurstRe.MatchString(window) || !workerHardQuotaContextRe.MatchString(window) {
			continue
		}
		return clip(line, 200), true
	}
	return "", false
}

// formatWorkerHardQuotaTrigger builds the router-facing terminal error for a
// worker aborted on hard quota exhaustion. It carries the provider's own error
// line (with any reset hint) and tells the router to move the job to another
// engine instead of retrying this one.
func formatWorkerHardQuotaTrigger(workerName, kind, msg string) string {
	spec := cliAuthSpecFor(kind)
	resetNote := ""
	if reset := extractQuotaResetHint(msg); reset.Text != "" {
		resetNote = " (resets " + reset.Text + ")"
	}
	return fmt.Sprintf(
		"worker %s stopped on an error: hard quota-exhausted 429 (kind=%s, %s%s; non-retryable):\n%s\nSwitch engine or inform human.",
		workerName, spec.WebKind, spec.DisplayName, resetNote, clip(msg, 400),
	)
}

// workerToolCallHeaderRe matches TUI tool-invocation headers (e.g. Codex
// "• Ran <cmd>" / "• Called <tool>", Claude "⏺ Bash(...)" / "⏺ Read(...)",
// and checkmark-prefixed tool blocks such as "✓ Bash: <cmd>" / "✓ Command: <cmd>")
// so their stdout/stderr and hard-wrapped lines are never misclassified as fatal
// agent API crashes or CLI sign-in walls.
var (
	workerCheckmarkToolHeaderRe = regexp.MustCompile(`^(?:[✓✔✗✘✖]\s+(?:Bash|Command|Run\s+command|Shell|Exec|Terminal|Read|ReadFile|Write|WriteFile|Edit|EditFile|MultiEdit|Patch|Grep|Ripgrep|Glob|Search|Find|List|LS|Fetch|WebFetch|WebSearch|MCP|Tool|Agent|Subagent)\s*[:(]|[✓✔]\s+[A-Za-z][A-Za-z0-9_.-]*\()`)
	workerToolCallHeaderRe      = regexp.MustCompile(`^(?:[•●⏺]\s+[A-Za-z][A-Za-z0-9_.-]*\(|•\s+(?:Ran|Called|Explored|Edited|Created|Deleted|Wrote|Read|Searched|Listed)\b|[✓✔✗✘✖]\s+(?:Bash|Command|Run\s+command|Shell|Exec|Terminal|Read|ReadFile|Write|WriteFile|Edit|EditFile|MultiEdit|Patch|Grep|Ripgrep|Glob|Search|Find|List|LS|Fetch|WebFetch|WebSearch|MCP|Tool|Agent|Subagent)\s*[:(]|[✓✔]\s+[A-Za-z][A-Za-z0-9_.-]*\()`)
)

var workerToolJSONFieldRe = regexp.MustCompile(`^"[^"]+"\s*:`)

const workerLineTrimCutset = "⎿⏺●•✦✗✘⚠■>❯› "

func trimWorkerErrorLine(s string) string {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(s), workerLineTrimCutset))
}

// isToolOutputLine reports whether a terminal line carries a box-drawing tree
// connector used by CLI TUIs to indent tool stdout/stderr (e.g. Codex "└ {...}"
// or "│ ..."). Claude's "⎿" is handled separately via tool-block tracking and
// structured error-lead matching because Claude also uses "⎿" for its own API
// errors.
func isToolOutputLine(line string) bool {
	t := strings.TrimSpace(line)
	for _, p := range []string{"└", "├", "╰", "│", "┃"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func stripToolOutputPrefix(s string) string {
	t := strings.TrimSpace(s)
	for {
		trimmed := t
		for _, p := range []string{"└", "├", "╰", "│", "┃", "⎿"} {
			if strings.HasPrefix(trimmed, p) {
				trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, p))
			}
		}
		if trimmed == t {
			return t
		}
		t = trimmed
	}
}

// looksLikeToolJSONLine reports whether a line looks like a JSON payload or
// JSON object field printed by a tool invocation rather than a top-level model
// CLI error banner.
func looksLikeToolJSONLine(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		return true
	}
	return workerToolJSONFieldRe.MatchString(t)
}

func isToolCallHeaderLine(line string) bool {
	return workerToolCallHeaderRe.MatchString(strings.TrimSpace(line))
}

func hasExplicitErrorPrefix(line string) bool {
	t := strings.TrimSpace(line)
	for _, p := range []string{"⚠", "■", "✗", "✘"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

// extractCodexJSONError parses a structured API JSON error payload emitted
// directly by a CLI error banner or rollout event (for example
// `{"error":{"code":"InvalidParameter","message":"Your input exceeds the context window..."}}`).
func extractCodexJSONError(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "{") {
		return "", false
	}
	var env struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal([]byte(t), &env) != nil || len(env.Error) == 0 {
		return "", false
	}
	var errStr string
	if json.Unmarshal(env.Error, &errStr) == nil {
		errStr = strings.TrimSpace(errStr)
		return errStr, errStr != ""
	}
	var errObj struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Type    string `json:"type"`
	}
	if json.Unmarshal(env.Error, &errObj) != nil {
		return "", false
	}
	code := strings.TrimSpace(errObj.Code)
	msg := strings.TrimSpace(errObj.Message)
	typ := strings.TrimSpace(errObj.Type)
	if code != "" && msg != "" && !strings.Contains(strings.ToLower(msg), strings.ToLower(code)) {
		return code + ": " + msg, true
	}
	out := firstNonEmpty(msg, code, typ)
	return out, out != ""
}

// normalizeWorkerErrorCandidate extracts a clean error message from a terminal
// or transcript line while rejecting unprefixed tool JSON stdout. Explicit CLI
// error banners (`■`/`⚠`) carrying structured `{"error":...}` payloads are
// decoded rather than dropped as tool JSON.
func normalizeWorkerErrorCandidate(rawTrimmed string) (string, bool) {
	clean := trimWorkerErrorLine(rawTrimmed)
	if clean == "" {
		return "", false
	}
	if hasExplicitErrorPrefix(rawTrimmed) && strings.HasPrefix(clean, "{") {
		if extracted, ok := extractCodexJSONError(clean); ok {
			return extracted, true
		}
		if workerQuotaRe.MatchString(clean) {
			return clean, true
		}
		return "", false
	}
	if looksLikeToolJSONLine(clean) {
		return "", false
	}
	return clean, false
}

var codexFooterStopRe = regexp.MustCompile(`(?i)^\s*(?:[❯›>](?:\s|$)|\?\s*for shortcuts\b|.*%\s+left\b|.*shift\+tab\s+to\s+cycle\b|.*ask\s+codex\s+to\s+do\s+anything\b)`)

// stitchExplicitErrorBanners rejoins hard-wrapped continuation lines beneath an
// explicit `■ ` CLI error banner (for example a wrapped JSON error payload or
// wrapped `■ exceeded retry limit, last status: 429 Too Many Requests` line)
// without absorbing prompts, tool blocks, assistant bullets, or status footers.
func stitchExplicitErrorBanners(lines []screenLineInfo) []screenLineInfo {
	if len(lines) < 2 {
		return lines
	}
	out := make([]screenLineInfo, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		cur := lines[i]
		if cur.isTool || !strings.HasPrefix(cur.trimmed, "■") {
			out = append(out, cur)
			continue
		}
		joined := cur.trimmed
		body := trimWorkerErrorLine(joined)
		isJSON := strings.HasPrefix(body, "{")
		for steps := 0; steps < 6 && i+1 < len(lines); steps++ {
			if isJSON {
				if _, ok := extractCodexJSONError(trimWorkerErrorLine(joined)); ok {
					break
				}
				if strings.Count(joined, "{") > 0 && strings.Count(joined, "}") >= strings.Count(joined, "{") {
					break
				}
			} else if workerQuotaRe.MatchString(trimWorkerErrorLine(joined)) &&
				!strings.HasSuffix(joined, ":") && !strings.HasSuffix(joined, ",") &&
				!strings.HasSuffix(joined, "429") && !strings.HasSuffix(strings.ToLower(joined), "too many") {
				break
			}
			next := lines[i+1]
			if next.isTool || next.hadBlankBefore || isToolOutputLine(next.trimmed) || hasExplicitErrorPrefix(next.trimmed) ||
				strings.HasPrefix(next.trimmed, "•") || strings.HasPrefix(next.trimmed, "●") || strings.HasPrefix(next.trimmed, "⏺") ||
				codexFooterStopRe.MatchString(next.trimmed) {
				break
			}
			sep := " "
			if isJSON && (strings.HasSuffix(joined, `"`) || strings.HasSuffix(joined, ":") || strings.HasSuffix(joined, ",") ||
				strings.HasPrefix(next.trimmed, ",") || strings.HasPrefix(next.trimmed, "}") || strings.HasPrefix(next.trimmed, `"`)) {
				sep = ""
			}
			joined += sep + next.trimmed
			i++
		}
		cur.trimmed = joined
		out = append(out, cur)
	}
	return out
}

type screenLineInfo struct {
	raw            string
	trimmed        string
	isTool         bool
	hadBlankBefore bool
}

func hasUnclosedDelimiters(s string) bool {
	parens, braces, brackets := 0, 0, 0
	var quote rune
	var prev rune
	escaped := false
	for _, r := range s {
		if escaped {
			escaped = false
			prev = r
			continue
		}
		if quote != 0 {
			if r == '\\' && quote != '`' {
				escaped = true
				prev = r
				continue
			}
			if r == quote {
				quote = 0
			}
			prev = r
			continue
		}
		switch r {
		case '"', '`':
			quote = r
		case '\'':
			// Skip English apostrophes inside words (e.g. "don't", "you've").
			if !(prev >= 'a' && prev <= 'z' || prev >= 'A' && prev <= 'Z') {
				quote = r
			}
		case '(':
			parens++
		case ')':
			if parens > 0 {
				parens--
			}
		case '{':
			braces++
		case '}':
			if braces > 0 {
				braces--
			}
		case '[':
			brackets++
		case ']':
			if brackets > 0 {
				brackets--
			}
		}
		prev = r
	}
	return quote != 0 || parens > 0 || braces > 0 || brackets > 0
}

func lineLooksHardWrapped(raw, trimmed string) bool {
	if trimmed == "" {
		return false
	}
	if len([]rune(strings.TrimRight(raw, " \t"))) >= 52 {
		return true
	}
	if hasUnclosedDelimiters(trimmed) {
		return true
	}
	switch trimmed[len(trimmed)-1] {
	case '\\', '|', ',', ':', '=', '/', '-', '(', '{', '[':
		return true
	}
	return false
}

type workerToolBlockScanner struct {
	inToolBlock     bool
	inCheckmarkTool bool
	sawClaudeResult bool
	prevToolRaw     string
	prevToolTrimmed string
}

func (s *workerToolBlockScanner) reset() {
	s.inToolBlock = false
	s.inCheckmarkTool = false
	s.sawClaudeResult = false
	s.prevToolRaw = ""
	s.prevToolTrimmed = ""
}

// tryContinue reports whether raw/trimmed continues an already-open tool block.
// When the line terminates the block, scanner state is reset and false is returned.
func (s *workerToolBlockScanner) tryContinue(raw, t string) bool {
	if !s.inToolBlock {
		return false
	}
	isAssistantBullet := strings.HasPrefix(t, "⏺") || strings.HasPrefix(t, "●") || strings.HasPrefix(t, "• ")
	low := strings.ToLower(t)
	isFooter := codexFooterStopRe.MatchString(t) || strings.Contains(low, "esc to interrupt") || strings.Contains(low, "esc to cancel")
	isIndented := raw != strings.TrimLeft(raw, " \t")
	isPrompt := !isIndented && isUserPromptInputLine(t)
	isTreeOrSub := isToolOutputLine(t) || strings.HasPrefix(t, "⎿")
	isSecondClaudeSub := s.sawClaudeResult && strings.HasPrefix(t, "⎿")
	isWrappedCont := !isIndented && !isTreeOrSub && (s.inCheckmarkTool || lineLooksHardWrapped(s.prevToolRaw, s.prevToolTrimmed))
	if hasExplicitErrorPrefix(t) || isPrompt || isAssistantBullet || isFooter || isSecondClaudeSub || (!isIndented && !isTreeOrSub && !isWrappedCont) {
		s.reset()
		return false
	}
	if strings.HasPrefix(t, "⎿") {
		s.sawClaudeResult = true
	}
	s.prevToolRaw = raw
	s.prevToolTrimmed = t
	return true
}

// tryStart reports whether raw/trimmed opens a new tool block (call header or
// tree-connected stdout/stderr line).
func (s *workerToolBlockScanner) tryStart(raw, t string) bool {
	if isToolCallHeaderLine(t) {
		s.inToolBlock = true
		s.inCheckmarkTool = workerCheckmarkToolHeaderRe.MatchString(t)
		s.sawClaudeResult = false
		s.prevToolRaw = raw
		s.prevToolTrimmed = t
		return true
	}
	if isToolOutputLine(t) {
		s.inToolBlock = true
		s.inCheckmarkTool = false
		s.sawClaudeResult = false
		s.prevToolRaw = raw
		s.prevToolTrimmed = t
		return true
	}
	return false
}

// scanWorkerScreenLines classifies non-empty terminal/transcript lines and
// marks tool-call headers, their indented/tree-connected stdout/stderr, and
// hard-wrapped continuation lines inside tool blocks so autonomous tool output
// during debugging never masquerades as worker crashes or CLI sign-in walls.
func scanWorkerScreenLines(rawLines []string) []screenLineInfo {
	var out []screenLineInfo
	var ts workerToolBlockScanner
	blankSeen := false
	for _, raw := range rawLines {
		t := strings.TrimSpace(raw)
		if t == "" {
			blankSeen = true
			ts.reset()
			continue
		}
		if isToolCallHeaderLine(t) {
			ts.tryStart(raw, t)
			out = append(out, screenLineInfo{raw: raw, trimmed: t, isTool: true, hadBlankBefore: blankSeen})
			blankSeen = false
			continue
		}
		if ts.tryContinue(raw, t) {
			out = append(out, screenLineInfo{raw: raw, trimmed: t, isTool: true, hadBlankBefore: blankSeen})
			blankSeen = false
			continue
		}
		isTree := ts.tryStart(raw, t)
		out = append(out, screenLineInfo{raw: raw, trimmed: t, isTool: isTree, hadBlankBefore: blankSeen})
		blankSeen = false
	}
	return out
}

// classifyWorkerAPIError classifies a raw detected API error line as retryable
// (transient 5xx/overload/stream/connection reset and region-restricted 400
// proxy egress drift using the unified workerRetryWait backoff, or 429/RPM
// rate-limit with longer RPM-window backoff) or non-retryable (400/401/403/404/
// 422/auth/invalid model/quota/context window/bare exceeded retry limit without
// 429 or 5xx/generic FAILED_PRECONDITION).
func classifyWorkerAPIError(msg string) workerAPIError {
	clean := clip(trimWorkerErrorLine(msg), 200)
	if clean == "" {
		return workerAPIError{}
	}
	// Region-restricted 400 errors (e.g. FAILED_PRECONDITION + User location is
	// not supported) often stem from transient proxy node drift: treat them as
	// ordinary retryable transient errors on the unified workerRetryWait curve.
	if isRegionRestrictedError(clean) {
		return workerAPIError{Message: clean, Retryable: true}
	}
	// Deterministic content moderation / safety / copyright-recitation blocks
	// reproduce 100% on the same prefix and must never consume backoff retries.
	if isWorkerContentBlockedError(clean) {
		return workerAPIError{Message: clean, Retryable: false, ContentBlocked: true}
	}
	// Upstream transient NOT_FOUND (code 404) for a requested entity gets at most
	// one short-backoff retry before failing immediately to wake the router; all
	// other 404 errors fall through to workerNonRetryableRe.
	if isTransientNotFoundError(clean) {
		return workerAPIError{Message: clean, Retryable: true, MaxRetries: 1}
	}
	// Permanent auth/model/quota/context failures never benefit from backoff retries.
	if workerNonRetryableRe.MatchString(clean) || isQuotaExhaustedError(clean) {
		return workerAPIError{Message: clean, Retryable: false}
	}
	// Transient HTTP 429 / RPM rate-limit errors (including CLI "exceeded retry
	// limit, last status: 429 Too Many Requests" exits without Retry-After) use
	// longer RPM-window backoff retries to preserve worker context.
	if isWorkerRateLimitError(clean) {
		return workerAPIError{Message: clean, Retryable: true, RateLimit: true}
	}
	// Explicit transient HTTP 5xx, overload, stream, or network/transport errors.
	if workerRetryableRe.MatchString(clean) {
		return workerAPIError{
			Message:   clean,
			Retryable: true,
			Network:   networkTransportErrRe.MatchString(clean),
		}
	}
	// Other matched API errors (e.g. generic FAILED_PRECONDITION, bare
	// "exceeded retry limit" without 429/5xx context, RESOURCE_EXHAUSTED
	// without rate-limit/429 context, generic API Error) fail immediately so the
	// router can intervene instead of stalling.
	return workerAPIError{Message: clean, Retryable: false}
}

// workerSummaryError checks whether a worker's last assistant transcript output
// itself represents a model API error (for example an ERROR_MESSAGE entry
// prefixed with "⚠ " or a standalone "API Error: 502 ..." response). Normal
// work prose that merely discusses error codes or rate limits returns "".
func workerSummaryError(summary string) string {
	raw := strings.TrimSpace(summary)
	if raw == "" || raw == "(no output captured)" || raw == "(no new output captured for this turn)" {
		return ""
	}
	rawLines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	// When lastAssistant falls back to raw terminal screen lines, anchor after
	// any automatic retry prompt so an earlier turn's error never poisons a
	// recovered turn.
	anchor := 0
	for i, l := range rawLines {
		if strings.Contains(l, workerRetryMark) {
			anchor = i + 1
		}
	}
	nonEmpty := stitchExplicitErrorBanners(scanWorkerScreenLines(rawLines[anchor:]))
	if len(nonEmpty) == 0 {
		return ""
	}
	// If the raw fallback contains a normal (non-error, non-tool) assistant
	// reply line marked with a CLI response bullet (e.g. "⏺ All tests passed"),
	// only inspect lines after it so an error from an earlier turn cannot
	// overshadow recovery.
	scanStart := 0
	for i := len(nonEmpty) - 1; i >= 0; i-- {
		line := nonEmpty[i]
		if line.isTool {
			continue
		}
		if (strings.HasPrefix(line.trimmed, "⏺") || strings.HasPrefix(line.trimmed, "●")) && !workerQuotaRe.MatchString(trimWorkerErrorLine(line.trimmed)) {
			scanStart = i + 1
			break
		}
	}
	tail := nonEmpty[scanStart:]
	if len(tail) == 0 {
		return ""
	}
	// Transcript adapters (agy ERROR_MESSAGE, ACP error, Codex error) prefix error
	// entries with "⚠ " or "■ "; any API error pattern or structured JSON error
	// payload inside such an entry is authoritative.
	if !tail[0].isTool && hasExplicitErrorPrefix(tail[0].trimmed) {
		headTrim, fromExplicitJSON := normalizeWorkerErrorCandidate(tail[0].trimmed)
		if headTrim != "" {
			if fromExplicitJSON {
				return clip(headTrim, 200)
			}
			parts := make([]string, 0, len(tail))
			for _, it := range tail {
				if !it.isTool {
					parts = append(parts, it.trimmed)
				}
			}
			joined := trimWorkerErrorLine(strings.Join(parts, " "))
			if matchesWorkerErrorLine(tail[0].trimmed, joined) {
				if !matchesWorkerErrorLine(tail[0].trimmed, headTrim) || (isTransientNotFoundError(joined) && !isTransientNotFoundError(headTrim)) {
					return clip(joined, 200)
				}
				return clip(headTrim, 200)
			}
		}
	}
	// Inspect the trailing lines of the assistant output: if the turn ended with
	// a structured CLI/API error line, catch it without false-positiving on
	// narrative work summaries or tool JSON output.
	start := 0
	if len(tail) > 8 {
		start = len(tail) - 8
	}
	for i := start; i < len(tail); i++ {
		line := tail[i]
		if line.isTool || isToolOutputLine(line.trimmed) {
			continue
		}
		trimmed, fromExplicitJSON := normalizeWorkerErrorCandidate(line.trimmed)
		if trimmed == "" {
			continue
		}
		if !fromExplicitJSON && !matchesWorkerErrorLine(line.trimmed, trimmed) {
			continue
		}
		if fromExplicitJSON || hasExplicitErrorPrefix(line.trimmed) || workerSummaryLeadRe.MatchString(trimmed) {
			return clip(trimmed, 200)
		}
	}
	return ""
}

// agentStopLine scans the bottom of a worker's terminal after a turn for an
// agent/API stop error, anchoring after any retry prompt and ignoring tool-call
// output lines, JSON tool payloads, and lines belonging to a normal assistant
// response.
func agentStopLine(screen, summary string) string {
	lines := strings.Split(strings.ReplaceAll(screen, "\r\n", "\n"), "\n")
	boundary := analyzeCalicoInputBoundary(lines, cliAuthDetectOptions{})
	start, summaryIsErr := workerScreenStart(lines, boundary, summary)
	return workerStopLine(workerScreenLines(lines, boundary, start), summary, summaryIsErr)
}

func workerRetryStart(lines []string, boundary calicoInputBoundary) int {
	start := 0
	for i, line := range lines {
		if boundary.toolLines[i] {
			continue
		}
		if strings.HasPrefix(trimWorkerErrorLine(line), workerRetryMark+" —") {
			start = i + 1
		}
	}
	return start
}

func workerScreenStart(lines []string, boundary calicoInputBoundary, summary string) (int, bool) {
	start := workerRetryStart(lines, boundary)
	summaryIsErr := workerSummaryError(summary) != ""
	cleanSum := trimWorkerErrorLine(lastNonEmptyLine(summary))
	if !summaryIsErr && len([]rune(cleanSum)) >= 4 {
		// Match a rendered assistant line, never the same text in tool output
		// or in the prompt echo.
		for i := len(lines) - 1; i >= start; i-- {
			if boundary.ignored(i) || isUserPromptInputLine(lines[i]) {
				continue
			}
			clean := trimWorkerErrorLine(lines[i])
			if strings.Contains(clean, cleanSum) || (len([]rune(clean)) > 8 && strings.Contains(summary, clean)) {
				return i + 1, false
			}
		}
	}
	return start, summaryIsErr
}

func workerScreenLines(lines []string, boundary calicoInputBoundary, start int) []screenLineInfo {
	var out []screenLineInfo
	blankSeen := false
	for i := start; i < len(lines); i++ {
		raw := lines[i]
		t := strings.TrimSpace(raw)
		if t == "" {
			blankSeen = true
			continue
		}
		// Keep excluded rows as block boundaries so stitching cannot cross them.
		out = append(out, screenLineInfo{raw: raw, trimmed: t, isTool: boundary.ignored(i) || isUserPromptInputLine(t), hadBlankBefore: blankSeen})
		blankSeen = false
	}
	return stitchExplicitErrorBanners(out)
}

func workerStopLine(tail []screenLineInfo, summary string, summaryIsErr bool) string {
	if len(tail) > 16 {
		tail = tail[len(tail)-16:]
	}
	fallback := ""
	for _, l := range tail {
		if l.isTool || isToolOutputLine(l.trimmed) || isCodeOrDiffLine(l.trimmed) || isDetectorSourceOrGrepLine(l.trimmed) {
			continue
		}
		clean, fromExplicitJSON := normalizeWorkerErrorCandidate(l.trimmed)
		if clean == "" {
			continue
		}
		if !fromExplicitJSON && !matchesWorkerErrorLine(l.trimmed, clean) {
			continue
		}
		if !fromExplicitJSON && !hasExplicitErrorPrefix(l.trimmed) && !workerSummaryLeadRe.MatchString(clean) {
			continue
		}
		if !summaryIsErr && !hasExplicitErrorPrefix(l.trimmed) && strings.Contains(summary, clean) {
			continue
		}
		clipped := clip(clean, 200)
		if fallback == "" {
			fallback = clipped
		}
		if isTransientNotFoundError(clean) || !strings.EqualFold(strings.TrimRight(clean, ".。:： "), "agent execution terminated due to error") {
			return clipped
		}
	}
	return fallback
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			return t
		}
	}
	return ""
}

// inspectWorkerScreen shares one echo and tool classification between the
// auth detector and the worker's API error scan.
func inspectWorkerScreen(screen, summary string, opts cliAuthDetectOptions) (cliAuthWall, bool, string) {
	lines := strings.Split(strings.ReplaceAll(screen, "\r\n", "\n"), "\n")
	boundary := analyzeCalicoInputBoundary(lines, opts)
	start, summaryIsErr := workerScreenStart(lines, boundary, summary)
	if wall, ok := detectCLIAuthWallWithBoundary(lines, boundary, start); ok {
		return wall, true, ""
	}
	return cliAuthWall{}, false, workerStopLine(workerScreenLines(lines, boundary, start), summary, summaryIsErr)
}

// workerAgentError reads the bottom of a worker's terminal after a turn:
// what its agent printed when it gave up, or "".
func (sp *Super) workerAgentError(ctx context.Context, w *Worker, summary string) (string, bool) {
	if w.PaneID == "" || sp.s == nil || sp.s.herdr == nil {
		return "", false
	}
	rr, err := sp.s.herdr.Read(ctx, w.PaneID, "recent_unwrapped", "text", 40)
	if err != nil {
		return "", false
	}
	wall, hasWall, msg := inspectWorkerScreen(rr.Text, summary, sp.workerAuthDetectOptions(w))
	if hasWall {
		return wall.Reason, true
	}
	return msg, false
}

// detectWorkerAPIError inspects both the worker's last assistant transcript
// output and the bottom of its terminal screen to catch model API errors and
// CLI authentication walls, classifying whether backoff retry is appropriate.
func (sp *Super) detectWorkerAPIError(ctx context.Context, w *Worker, summary string) workerAPIError {
	if msg := workerSummaryError(summary); msg != "" {
		return sp.enrichWorkerAPIError(w, classifyWorkerAPIError(msg))
	}
	if wall, ok := detectCLIAuthWallEx(summary, sp.workerAuthDetectOptions(w)); ok {
		return workerAPIError{Message: clip(trimWorkerErrorLine(wall.Reason), 200), Retryable: false}
	}
	if msg, isAuthWall := sp.workerAgentError(ctx, w, summary); msg != "" {
		if isAuthWall {
			return workerAPIError{Message: clip(trimWorkerErrorLine(msg), 200), Retryable: false}
		}
		return sp.enrichWorkerAPIError(w, classifyWorkerAPIError(msg))
	}
	return workerAPIError{}
}

func screenHasResendPrompt(screen string) bool {
	for _, l := range bottomNonEmptyLines(screen, 8) {
		if workerResendPromptRe.MatchString(l) {
			return true
		}
	}
	return false
}

func workerActiveScreenLines(screen string, opts cliAuthDetectOptions) []screenLineInfo {
	lines := strings.Split(strings.ReplaceAll(screen, "\r\n", "\n"), "\n")
	boundary := analyzeCalicoInputBoundary(lines, opts)
	return workerActiveDiagnosticTail(workerScreenLines(lines, boundary, workerRetryStart(lines, boundary)))
}

func workerActiveDiagnosticTail(infos []screenLineInfo) []screenLineInfo {
	start := max(0, len(infos)-16)
	for i := len(infos) - 1; i >= start; i-- {
		info := infos[i]
		if !info.isTool && isRouterNormalAssistantLine(info.trimmed) {
			return infos[i+1:]
		}
	}
	return infos[start:]
}

func (sp *Super) localWorkerTailAPIError(w *Worker) (workerAPIError, bool) {
	if sp == nil || w == nil || sp.s == nil {
		return workerAPIError{}, false
	}
	paneID := strings.TrimSpace(w.PaneID)
	localPane, machine := split(paneID)
	if machine != "" {
		return workerAPIError{}, false
	}
	sp.mu.Lock()
	base := sp.workerBaseline[w.Name]
	turnAt := sp.workerTurnAt[w.Name]
	retrySentAt := sp.workerRetrySentAt[w.Name]
	kind, sess, cwd, name := w.Kind, w.Session, w.Cwd, w.Name
	sp.mu.Unlock()

	detail := agentDetail{}
	if kind != "" {
		k := kind
		detail.Agent = &k
	}
	if name != "" {
		nm := name
		detail.Name = &nm
	}
	if cwd != "" {
		c := cwd
		detail.Cwd = &c
	}
	if sess != "" {
		detail.Session = &struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		}{Kind: "id", Value: sess}
	}

	var errMsg, trPath, trFormat string
	func() {
		tr := sp.lockWorkerTranscript(*w, localPane, detail)
		defer sp.transcriptsMu.Unlock()
		if tr == nil {
			return
		}
		if tr.offset == 0 {
			if fi, err := os.Stat(tr.path); err == nil && fi.Size() > 1<<20 {
				tr.openTail()
			} else {
				tr.update()
			}
		} else {
			tr.update()
		}
		msgs := tr.view()
		if len(msgs) == 0 {
			return
		}
		last := msgs[len(msgs)-1]
		if last == nil || last.Kind != "assistant" {
			return
		}
		if base.active() {
			if _, _, _, fresh := selectAssistantAfterBaseline(msgs, base); !fresh {
				return
			}
		}
		if !retrySentAt.IsZero() && last.StartedAt > 0 && last.StartedAt < retrySentAt.UnixMilli()-1000 {
			return
		}
		if !turnAt.IsZero() && last.StartedAt > 0 && last.StartedAt < turnAt.UnixMilli()-1000 {
			return
		}
		errMsg = workerSummaryError(last.Text)
		if errMsg == "" && last.Error {
			errMsg = clip(strings.TrimSpace(last.Text), 200)
		}
		trPath, trFormat = tr.path, tr.format
	}()
	if errMsg == "" {
		return workerAPIError{}, false
	}
	info := classifyWorkerAPIError(errMsg)
	if info.Message == "" {
		return workerAPIError{}, false
	}
	hintPath := ""
	if trFormat == "claude" {
		hintPath = trPath
	}
	return sp.enrichWorkerAPIErrorWithPath(w, info, hintPath), true
}

// detectWorkerStaleAPIError detects a worker that herdr still reports as
// "working" even though its live terminal screen is idle on a model API error
// or resend prompt (zero extra I/O while the screen shows active working cues).
func (sp *Super) detectWorkerStaleAPIError(ctx context.Context, w *Worker, screen, terminalTitle string) (workerAPIError, bool) {
	return sp.detectWorkerStaleAPIErrorWithLines(ctx, w, screen, terminalTitle, nil)
}

func (sp *Super) detectWorkerStaleAPIErrorWithLines(ctx context.Context, w *Worker, screen, terminalTitle string, tail []screenLineInfo) (workerAPIError, bool) {
	if sp == nil || w == nil || strings.TrimSpace(screen) == "" {
		return workerAPIError{}, false
	}
	if screenLooksActivelyWorking(screen) || screenAsks(screen) || hasBackground(screen) || !screenLooksIdle(screen) {
		return workerAPIError{}, false
	}
	hasResend := screenHasResendPrompt(screen)
	if tail == nil {
		tail = workerActiveScreenLines(screen, sp.workerAuthDetectOptions(w))
	}
	if msg := workerStopLine(tail, "", false); msg != "" {
		if info := sp.enrichWorkerAPIError(w, classifyWorkerAPIError(msg)); info.Message != "" {
			return info, true
		}
	}
	if (hasResend || hasWorkingSpinnerTitle(terminalTitle)) && w.PaneID != "" && sp.s != nil && sp.s.herdr != nil {
		if rr, err := sp.s.herdr.Read(ctx, w.PaneID, "recent_unwrapped", "text", 40); err == nil {
			if msg := workerStopLine(workerActiveScreenLines(rr.Text, sp.workerAuthDetectOptions(w)), "", false); msg != "" {
				if info := sp.enrichWorkerAPIError(w, classifyWorkerAPIError(msg)); info.Message != "" {
					return info, true
				}
			}
		}
	}
	if info, ok := sp.localWorkerTailAPIError(w); ok {
		return info, true
	}
	if hasResend {
		return sp.enrichWorkerAPIError(w, workerAPIError{
			Message:   workerResendFallbackErrorText,
			Retryable: true,
		}), true
	}
	return workerAPIError{}, false
}

func (sp *Super) workerStalePane(paneOrName string) (string, bool) {
	if sp == nil || paneOrName == "" {
		return "", false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil || len(sp.workerStaleWorking) == 0 {
		return "", false
	}
	if w := sp.st.Workers[paneOrName]; w != nil && !w.Ended {
		if mark, ok := sp.workerStaleWorking[w.Name]; ok && (mark.paneID == "" || w.PaneID == "" || mark.paneID == w.PaneID) {
			pane := firstNonEmpty(mark.paneID, w.PaneID)
			return pane, pane != ""
		}
	}
	for _, w := range sp.st.Workers {
		if w == nil || w.Ended {
			continue
		}
		if w.PaneID == paneOrName {
			if mark, ok := sp.workerStaleWorking[w.Name]; ok && (mark.paneID == "" || mark.paneID == w.PaneID) {
				pane := firstNonEmpty(mark.paneID, w.PaneID)
				return pane, pane != ""
			}
			break
		}
	}
	return "", false
}

// handleWorkerStaleWorkingErrorLocked records the stale-working override mark
// for w and delegates to handleWorkerAPIErrorLocked for bounded backoff retry
// or terminal error transition + router notification. Caller holds sp.mu.
func (sp *Super) handleWorkerStaleWorkingErrorLocked(w *Worker, paneID string, errInfo workerAPIError, screenHash string, now time.Time) {
	if !sp.handleWorkerAPIErrorLocked(w, errInfo, errInfo.Message) {
		return
	}
	sp.initWorkerRetryMapsLocked()
	if paneID == "" {
		paneID = w.PaneID
	}
	sp.workerStaleWorking[w.Name] = workerStaleWorkingMark{
		paneID:  paneID,
		since:   now,
		hash:    screenHash,
		lastErr: errInfo.Message,
	}
	delete(sp.workerWatchdog, w.Name)
	delete(sp.lastScreen, w.Name)
	delete(sp.workerReportState, w.Name)
}

func (sp *Super) retryWaits() []time.Duration {
	if sp != nil && len(sp.workerRetryWaits) > 0 {
		return sp.workerRetryWaits
	}
	return workerRetryWait
}

func (sp *Super) rateLimitRetryWaits() []time.Duration {
	if sp != nil && len(sp.workerRateLimitRetryWaits) > 0 {
		return sp.workerRateLimitRetryWaits
	}
	return workerRateLimitRetryWait
}

func (sp *Super) workerRetryWaitsFor(errInfo workerAPIError) []time.Duration {
	waits := sp.retryWaits()
	if errInfo.RateLimit {
		waits = sp.rateLimitRetryWaits()
	}
	if errInfo.MaxRetries > 0 && len(waits) > errInfo.MaxRetries {
		return waits[:errInfo.MaxRetries]
	}
	return waits
}

// jitterRateLimitWait spreads HTTP 429 retry delays by ±25% so concurrent
// workers throttled by the same upstream endpoint do not retry in lockstep.
func (sp *Super) jitterRateLimitWait(base time.Duration) time.Duration {
	if base <= 0 {
		return base
	}
	u := rand.Float64()
	if sp != nil && sp.workerJitterFloat64 != nil {
		u = sp.workerJitterFloat64()
	}
	if u < 0 {
		u = 0
	} else if u > 1 {
		u = 1
	}
	wait := time.Duration(float64(base) * (0.75 + 0.5*u))
	if wait <= 0 {
		return 1
	}
	return wait
}

func (sp *Super) handleWorkerAPIErrorLocked(w *Worker, errInfo workerAPIError, summary string) bool {
	if !sp.workerAcceptsLiveEventLocked(w) || sp.isQuarantinedWorkerLocked(w) || errInfo.Message == "" {
		return false
	}
	waits := sp.workerRetryWaitsFor(errInfo)
	if errInfo.Retryable && !sp.st.Settings.Paused && w.RetryCount >= 0 && w.RetryCount < len(waits) &&
		isAllowedWorkerStatusTransition(w.Status, workerStatusRetrying, workerTransitionAPIErrorRetry) {
		wait := waits[w.RetryCount]
		if errInfo.RateLimit {
			wait = sp.jitterRateLimitWait(wait)
		}
		if !sp.transitionWorkerAPIErrorLocked(w, errInfo.Message, true, wait) {
			return false
		}
		sp.changedLocked()
		log.Printf("worker %s: transient API error (%s); scheduling retry %d/%d in %s", w.Name, errInfo.Message, w.RetryCount, len(waits), wait)
		return true
	}
	return sp.failWorkerAPIErrorLocked(w, errInfo.Message, summary, w.RetryCount)
}

func (sp *Super) fastSettleDelay() time.Duration {
	if sp != nil && sp.workerFastSettleDelay > 0 {
		return sp.workerFastSettleDelay
	}
	return defaultWorkerFastSettleDelay
}

func (sp *Super) bgRecheckInterval() time.Duration {
	if sp != nil && sp.workerBgRecheckInterval > 0 {
		return sp.workerBgRecheckInterval
	}
	return defaultWorkerBgRecheckInterval
}

func (sp *Super) waitingConfirmDelay() time.Duration {
	if sp != nil && sp.workerWaitingConfirmDelay > 0 {
		return sp.workerWaitingConfirmDelay
	}
	if sp != nil && sp.workerWaitingConfirmDelay < 0 {
		return 0
	}
	return defaultWorkerWaitingConfirmDelay
}

func (sp *Super) initWorkerRetryMapsLocked() {
	if sp.workerRetryGen == nil {
		sp.workerRetryGen = map[string]uint64{}
	}
	if sp.workerRetryTimers == nil {
		sp.workerRetryTimers = map[string]*time.Timer{}
	}
	if sp.workerRetryInFlight == nil {
		sp.workerRetryInFlight = map[string]bool{}
	}
	if sp.workerRetrySentAt == nil {
		sp.workerRetrySentAt = map[string]time.Time{}
	}
	if sp.workerTurnAt == nil {
		sp.workerTurnAt = map[string]time.Time{}
	}
	if sp.workerPromptAt == nil {
		sp.workerPromptAt = map[string]time.Time{}
	}
	if sp.workerBgCheckAt == nil {
		sp.workerBgCheckAt = map[string]time.Time{}
	}
	if sp.workerWaitingClearAt == nil {
		sp.workerWaitingClearAt = map[string]time.Time{}
	}
	if sp.workerBaseline == nil {
		sp.workerBaseline = map[string]workerTurnBaseline{}
	}
	if sp.workerPendingAck == nil {
		sp.workerPendingAck = map[string]pendingWorkerDelivery{}
	}
	if sp.workerReportState == nil {
		sp.workerReportState = map[string]workerReportTrack{}
	}
	if sp.workerStaleWorking == nil {
		sp.workerStaleWorking = map[string]workerStaleWorkingMark{}
	}
}

func (sp *Super) cancelWorkerRetryLocked(name string) {
	if name == "" {
		return
	}
	sp.initWorkerRetryMapsLocked()
	sp.workerRetryGen[name]++
	if t := sp.workerRetryTimers[name]; t != nil {
		t.Stop()
		delete(sp.workerRetryTimers, name)
	}
	delete(sp.workerRetryInFlight, name)
	delete(sp.workerRetrySentAt, name)
}

func (sp *Super) cancelAllWorkerRetries() {
	if sp == nil {
		return
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for name := range sp.workerRetryTimers {
		sp.cancelWorkerRetryLocked(name)
	}
	for name := range sp.workerRetryInFlight {
		sp.cancelWorkerRetryLocked(name)
	}
	clear(sp.workerRetrySentAt)
}

func (sp *Super) scheduleWorkerRetryLocked(name string, wait time.Duration, errMsg string) {
	if sp.st == nil {
		return
	}
	w := sp.st.Workers[name]
	if !sp.workerCanRetryLocked(w) {
		return
	}
	ref := sp.workerRefLocked(w)
	sp.initWorkerRetryMapsLocked()
	sp.workerRetryGen[name]++
	gen := sp.workerRetryGen[name]
	if prev := sp.workerRetryTimers[name]; prev != nil {
		prev.Stop()
	}
	delete(sp.workerRetryInFlight, name)
	delete(sp.workerRetrySentAt, name)
	if wait < 0 {
		wait = 0
	}
	sp.workerRetryTimers[name] = time.AfterFunc(wait, func() {
		sp.runWorkerRetry(ref, gen, errMsg)
	})
}

func (sp *Super) runWorkerRetry(ref workerRef, gen uint64, errMsg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	name := ref.name

	sp.mu.Lock()
	if sp.workerRetryGen[name] != gen {
		sp.mu.Unlock()
		return
	}
	w := sp.workerForBindingLocked(ref)
	for stop := sp.workerStopLocked(w); stop != nil; stop = sp.workerStopLocked(w) {
		sp.mu.Unlock()
		select {
		case <-stop.done:
		case <-ctx.Done():
		}
		sp.mu.Lock()
		if sp.workerRetryGen[name] != gen {
			sp.mu.Unlock()
			return
		}
		w = sp.workerForBindingLocked(ref)
		if w == nil || ctx.Err() != nil {
			delete(sp.workerRetryTimers, name)
			sp.mu.Unlock()
			return
		}
	}
	delete(sp.workerRetryTimers, name)
	if !sp.workerCanRetryLocked(w) || sp.s == nil || sp.s.herdr == nil {
		sp.mu.Unlock()
		return
	}
	ref = sp.workerRefLocked(w)
	retryAttempt := w.RetryCount
	sessionID := strings.TrimSpace(w.Session)
	wKind := w.Kind
	needsRebuild := retryAttempt >= 2 && sessionID != "" && classifyWorkerAPIError(errMsg).Network
	staleMark, hasStale := sp.workerStaleWorking[name]
	stalePane := ""
	if hasStale && (staleMark.paneID == "" || w.PaneID == "" || staleMark.paneID == w.PaneID) {
		stalePane = firstNonEmpty(staleMark.paneID, w.PaneID)
	}
	sp.workerRetryInFlight[name] = true
	sp.mu.Unlock()

	if needsRebuild {
		canon := firstNonEmpty(kinds[wKind], wKind)
		if len(resumeArgs(canon, sessionID)) > 0 {
			rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Minute)
			newRef, rebuilt := sp.relaunchWorkerLossless(rctx, ref, canon, sessionID, true)
			rcancel()
			if !rebuilt {
				sp.handleWorkerRebuildFailure(ref, gen, errMsg, retryAttempt)
				return
			}
			ref, stalePane = newRef, ""
			if !sp.workerRetryCurrent(ref, gen) {
				sp.mu.Lock()
				if sp.workerRetryGen[name] == gen {
					delete(sp.workerRetryInFlight, name)
				}
				sp.mu.Unlock()
				return
			}
			// Refresh prompt timeout after a lossless rebuild so Prompt has a full 30s.
			ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
		}
	}

	err := sp.s.herdr.Prompt(ctx, firstNonEmpty(ref.paneID, stalePane, name), workerRetryPrompt)
	var directHash string
	if err != nil && stalePane != "" {
		var he *HerdrError
		if errors.As(err, &he) && (isAgentBlockedWorkingErr(he) || he.Code == "agent_not_ready") && sp.workerRetryCurrent(ref, gen) {
			if res, rerr := sp.s.herdr.Read(ctx, stalePane, "detection", "text", 0); rerr == nil {
				directHash = progressHash(res.Text)
			}
			if !sp.workerRetryCurrent(ref, gen) {
				err = &HerdrError{Code: "agent_not_ready", Message: "worker binding changed during retry"}
			} else if derr := sp.s.herdr.PromptPaneDirect(ctx, stalePane, workerRetryPrompt); derr == nil {
				log.Printf("worker %s: auto-retry #%d recovered from stale working on %s via direct dispatch", name, retryAttempt, stalePane)
				err = nil
			} else {
				err = derr
			}
		}
	}

	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.workerRetryGen[name] != gen {
		return
	}
	w = sp.workerForBindingLocked(ref)
	for stop := sp.workerStopLocked(w); stop != nil; stop = sp.workerStopLocked(w) {
		sp.mu.Unlock()
		select {
		case <-stop.done:
		case <-ctx.Done():
		}
		sp.mu.Lock()
		if sp.workerRetryGen[name] != gen {
			return
		}
		if ctx.Err() != nil {
			delete(sp.workerRetryInFlight, name)
			return
		}
		w = sp.workerForBindingLocked(ref)
	}
	// An already submitted retry may finish while a failed stop is rolling
	// back. Its result still belongs to this binding and retry generation.
	if w == nil || w.Ended || w.Stopped || w.Hibernating || w.Status != "retrying" {
		delete(sp.workerRetryInFlight, name)
		return
	}
	if err != nil {
		delete(sp.workerRetryInFlight, name)
		var he *HerdrError
		if errors.As(err, &he) && (he.Code == "agent_blocked" || he.Code == "agent_not_ready") {
			// Let the next tick observe the blocked/starting state instead of
			// falsely failing it.
			return
		}
		log.Printf("worker %s: auto-retry #%d prompt failed: %v", name, retryAttempt, err)
		sp.failWorkerAPIErrorLocked(w, errMsg, "", retryAttempt)
		return
	}
	sp.recordWorkerRetrySentLocked(w, directHash, sp.now())
	sp.changedLocked()
}

func (sp *Super) handleWorkerRebuildFailure(ref workerRef, gen uint64, errMsg string, retryAttempt int) {
	name := ref.name
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.workerRetryGen[name] != gen {
		return
	}
	delete(sp.workerRetryInFlight, name)
	w := sp.workerForBindingLocked(ref)
	if w == nil || w.Ended || w.Stopped || w.Hibernating || w.Status != workerStatusRetrying {
		return
	}
	waits := sp.workerRetryWaitsFor(classifyWorkerAPIError(errMsg))
	if !sp.st.Settings.Paused && w.RetryCount >= 0 && w.RetryCount < len(waits) {
		wait := waits[w.RetryCount]
		w.RetryCount++
		sp.scheduleWorkerRetryLocked(w.Name, wait, errMsg)
		sp.changedLocked()
		log.Printf("worker %s: network-retry lossless rebuild failed; scheduling retry %d/%d in %s", name, w.RetryCount, len(waits), wait)
		return
	}
	log.Printf("worker %s: auto-retry #%d lossless rebuild failed; retries exhausted", name, retryAttempt)
	sp.failWorkerAPIErrorLocked(w, errMsg, "", retryAttempt)
}

func (sp *Super) workerRetryCurrent(ref workerRef, gen uint64) bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.workerCanRetryLocked(sp.activeWorkerForRefLocked(ref)) && sp.workerRetryGen[ref.name] == gen
}

// failWorkerAPIErrorLocked transitions a worker into the explicit "error"
// status, records its clipped last_error (surfaced in the worker drawer,
// sidebar, and inline spawn status), and delivers a router trigger archived in
// the inbox so Calico can take over, switch engines, or summarize for the human
// in plain language — without injecting raw error cards into chat:main.
func (sp *Super) failWorkerAPIErrorLocked(w *Worker, errMsg, summary string, retriesAttempted int) bool {
	errMsg = clip(strings.TrimSpace(errMsg), 200)
	if errMsg == "" {
		errMsg = "model API error"
	}
	if !sp.transitionWorkerAPIErrorLocked(w, errMsg, false, 0) {
		return false
	}

	retryNote := ""
	if retriesAttempted > 0 {
		retryNote = fmt.Sprintf(" (after %d automatic retries)", retriesAttempted)
	}
	var body string
	if isWorkerCLIAuthError(errMsg) {
		spec := cliAuthSpecFor(w.Kind)
		rule := classifyCLIAuthRule(errMsg)
		body = fmt.Sprintf(
			"worker %s stopped on an underlying CLI auth gate (summary: rule=%s, kind=%s; %s/%s; this is the CLI account, NOT Calico itself)%s. Do not retry; terminal login: `%s`.",
			w.Name, rule, spec.WebKind, spec.DisplayName, spec.Bin, retryNote, spec.LoginCmd,
		)
	} else {
		safeSummary := strings.TrimSpace(summary)
		if wall, ok := detectCLIAuthWall(safeSummary); ok {
			spec := cliAuthSpecFor(w.Kind)
			safeSummary = fmt.Sprintf("(redacted CLI auth screen: rule=%s, kind=%s)", firstNonEmpty(wall.Rule, classifyCLIAuthRule(wall.Reason)), spec.WebKind)
		}
		if isRegionRestrictedError(errMsg) {
			spec := cliAuthSpecFor(w.Kind)
			body = fmt.Sprintf(
				"worker %s stopped on an error: region-restricted API%s (kind=%s; likely proxy egress drift):\n%s\nLast:\n%s",
				w.Name, retryNote, spec.WebKind, errMsg, orStr(safeSummary, "(no output captured)"),
			)
		} else if isWorkerContentBlockedError(errMsg) {
			spec := cliAuthSpecFor(w.Kind)
			body = fmt.Sprintf(
				"worker %s stopped on an error: upstream content/safety block%s (kind=%s). Do NOT retry or --resume this tainted session prefix; use a fresh worker session or another engine.\n%s\nLast:\n%s",
				w.Name, retryNote, spec.WebKind, errMsg, orStr(safeSummary, "(no output captured)"),
			)
		} else if isQuotaExhaustedError(errMsg) {
			spec := cliAuthSpecFor(w.Kind)
			reset := extractQuotaResetHint(errMsg)
			resetNote := ""
			if reset.Text != "" {
				resetNote = " (resets " + reset.Text + ")"
			}
			body = fmt.Sprintf(
				"worker %s stopped on an error: quota limit reached%s (kind=%s, %s%s; non-retryable):\n%s\nLast:\n%s\nSwitch model/engine or inform human.",
				w.Name, retryNote, spec.WebKind, spec.DisplayName, resetNote, errMsg, orStr(safeSummary, "(no output captured)"),
			)
			sp.ingestLocked("worker", w.Thread, w.Name, body, "", "", w.Name,
				workerQuotaTriggerMeta(w, w.Kind, errMsg, reset, "turn"))
			sp.changedLocked()
			return true
		} else {
			body = fmt.Sprintf(
				"worker %s stopped on an error%s:\n%s\nLast:\n%s",
				w.Name, retryNote, errMsg, orStr(safeSummary, "(no output captured)"),
			)
		}
	}
	sp.ingestWorkerTriggerLocked(w, workerTriggerError, body, "出错了："+errMsg)
	sp.changedLocked()
	return true
}

// failWorkerCLIAuthWall cleanly terminates a worker pane stuck on an underlying
// CLI sign-in wall or OAuth browser redirect so Calico never hangs in blocked/
// working state, never tries to click OAuth with `calico answer`, and gives
// both the Router and the UI a plain-language terminal login hint.
func (sp *Super) failWorkerCLIAuthWall(obs workerObservation, wall cliAuthWall) {
	sp.mu.Lock()
	w := sp.observedWorkerLocked(obs)
	if w == nil {
		sp.mu.Unlock()
		return
	}
	wsID, paneID, kind, name := w.WorkspaceID, w.PaneID, w.Kind, w.Name
	errMsg := formatWorkerCLIAuthError(kind)
	now := sp.now()
	if !sp.endWorkerLocked(w, workerTransitionCLIAuthWall, paneID, wsID, w.WorkspaceHistory, errMsg, now) {
		sp.mu.Unlock()
		return
	}
	delete(sp.workerLastPrompts, name)
	rule := firstNonEmpty(wall.Rule, classifyCLIAuthRule(wall.Reason))
	sp.ingestWorkerTriggerLocked(w, workerTriggerError, formatWorkerCLIAuthTrigger(name, kind, rule), errMsg)
	sp.changedLocked()
	sp.mu.Unlock()

	if sp.s == nil || sp.s.herdr == nil {
		return
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !sp.workerRefCurrent(obs.workerRef) {
		return
	}
	if wsID == "" && paneID != "" {
		var p Pane
		if err := sp.s.herdr.Call(closeCtx, "pane.get", map[string]any{"pane_id": paneID}, &struct {
			Pane *Pane `json:"pane"`
		}{&p}); err == nil {
			wsID = p.WorkspaceID
		}
	}
	if !sp.workerRefCurrent(obs.workerRef) {
		return
	}
	if wsID != "" {
		_ = sp.s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": wsID}, nil)
	}
	sp.forgetWorkerPaneName(obs.workerRef)
	log.Printf("worker %s: stopped on underlying %s CLI sign-in wall (rule=%s)", name, kind, rule)
}

// failWorkerHardQuota cleanly terminates a worker pane stuck retrying a hard
// quota-exhausted 429, so Calico never spends minutes in a futile CLI retry
// loop that keeps the worker looking "working". It marks the worker as a
// terminal, non-retryable error, interrupts and closes the pane, and hands the
// Router a plain-language trigger to switch engines immediately.
func (sp *Super) failWorkerHardQuota(obs workerObservation, msg string) {
	sp.failWorkerHardQuotaWithPhase(obs, msg, "working")
}

// handleWorkerScreenStartupQuota checks a starting worker's screen for
// deterministic quota exhaustion and terminates it once confirmed persistent.
func (sp *Super) handleWorkerScreenStartupQuota(obs workerObservation, paneID, screen string, now time.Time) (matched, confirmed bool) {
	if sp == nil || obs.name == "" {
		return false, false
	}
	sp.mu.Lock()
	w := sp.observedWorkerLocked(obs)
	if w == nil {
		sp.mu.Unlock()
		return false, false
	}
	snapshot := Worker{Name: w.Name, Task: w.Task}
	sp.mu.Unlock()
	msg, _, ok := detectWorkerStartupQuotaScreen(screen, sp.workerAuthDetectOptions(&snapshot))
	if !ok {
		sp.mu.Lock()
		if sp.observedWorkerLocked(obs) != nil {
			if prev, exists := sp.authWallPending[obs.name]; exists && prev.rule == workerHardQuotaRule {
				delete(sp.authWallPending, obs.name)
			}
		}
		sp.mu.Unlock()
		return false, false
	}
	if sp.confirmWorkerAuthWall(obs, firstNonEmpty(paneID, obs.paneID), cliAuthWall{Rule: workerHardQuotaRule, Reason: msg}, now) {
		sp.failWorkerHardQuotaWithPhase(obs, msg, "init")
		return true, true
	}
	return true, false
}

func (sp *Super) failWorkerHardQuotaWithPhase(obs workerObservation, msg, phase string) {
	sp.mu.Lock()
	w := sp.observedWorkerLocked(obs)
	if w == nil {
		sp.mu.Unlock()
		return
	}
	wsID, paneID, kind, name := w.WorkspaceID, w.PaneID, w.Kind, w.Name
	errMsg := fmt.Sprintf("额度已耗尽：%s", clip(msg, 200))
	if phase == "init" {
		errMsg = fmt.Sprintf("额度已耗尽（初始化期）：%s", clip(msg, 200))
	}
	now := sp.now()
	if !sp.endWorkerLocked(w, workerTransitionHardQuota, paneID, wsID, w.WorkspaceHistory, errMsg, now) {
		sp.mu.Unlock()
		return
	}
	delete(sp.workerLastPrompts, name)
	reset := extractQuotaResetHint(msg)
	sp.ingestLocked("worker", w.Thread, name, formatWorkerHardQuotaTrigger(name, kind, msg), "", "", name,
		workerQuotaTriggerMeta(w, kind, errMsg, reset, phase))
	sp.changedLocked()
	sp.mu.Unlock()

	if sp.s != nil {
		sp.s.onWorkerSettledQuota(kind)
	}
	if sp.s == nil || sp.s.herdr == nil {
		return
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !sp.workerRefCurrent(obs.workerRef) {
		return
	}
	if paneID != "" {
		// Interrupt the CLI's own retry loop before tearing the pane down.
		_ = sp.s.herdr.Call(closeCtx, "pane.send_keys", map[string]any{"pane_id": paneID, "keys": []string{"esc"}}, nil)
	}
	if !sp.workerRefCurrent(obs.workerRef) {
		return
	}
	if wsID == "" && paneID != "" {
		var p Pane
		if err := sp.s.herdr.Call(closeCtx, "pane.get", map[string]any{"pane_id": paneID}, &struct {
			Pane *Pane `json:"pane"`
		}{&p}); err == nil {
			wsID = p.WorkspaceID
		}
	}
	if !sp.workerRefCurrent(obs.workerRef) {
		return
	}
	if wsID != "" {
		_ = sp.s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": wsID}, nil)
	}
	sp.forgetWorkerPaneName(obs.workerRef)
	log.Printf("worker %s: stopped on hard quota-exhausted 429 (kind=%s)", name, kind)
}

func (sp *Super) workerReportedSinceLocked(w *Worker, turnAt time.Time, now time.Time) bool {
	if w == nil || w.ReportAt.IsZero() {
		return false
	}
	if !turnAt.IsZero() {
		return !w.ReportAt.Before(turnAt)
	}
	return now.Sub(w.ReportAt) <= 90*time.Second
}

// noteWorkerPrompted records an interactive manual prompt to a worker pane
// (e.g. via Web UI), cancelling any pending automatic retry and clearing a
// previous error state so the fresh turn runs cleanly.
func (sp *Super) noteWorkerPrompted(paneOrName string) {
	if sp == nil || paneOrName == "" {
		return
	}
	now := time.Now()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return
	}
	var w *Worker
	if cand := sp.st.Workers[paneOrName]; cand != nil && !cand.Ended {
		w = cand
	} else {
		for _, cand := range sp.st.Workers {
			if cand != nil && !cand.Ended && cand.PaneID == paneOrName {
				w = cand
				break
			}
		}
	}
	if w == nil {
		return
	}
	before, retries, lastError := w.Status, w.RetryCount, w.LastError
	if sp.transitionWorkerPromptLocked(w, workerTransitionManualPrompt, now) &&
		(w.Status != before || w.RetryCount != retries || w.LastError != lastError) {
		sp.changedLocked()
	}
}

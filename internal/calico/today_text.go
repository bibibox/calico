package calico

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// What the Today page says of a conversation in one line, worked out from its
// messages alone.

var (
	// todayLeadRe is how a line opens before it says anything: an
	// acknowledgement, a greeting, "刚查了一下，", "Heads up:". A hyphen or a dot
	// ends it only next to a space, so "Update.sh" and "OK-button" are words.
	todayLeadRe = regexp.MustCompile(`(?i)^(?:(?:` +
		`好[的嘞哒呀]?|已?收到[了啦]?|明白了?|知道了|了解了?|没问题|嗯+|你好|您好|早上好|下午好|晚上好|辛苦了|抱歉|不好意思|太好了|谢谢|` +
		`有条?新的|有个?(?:新进展|更新|新消息)|最新进展|进展汇报|简报如下|(?:汇报|同步|更新|跟进|提醒|通知|说明|补充)一下|顺便[说提]一下|先说结论|小提醒|温馨提示|` +
		`(?:我|帮你)?刚*(?:查看?|看|排查|核对|确认|检查|整理)了一下|` +
		`sure(?: thing)?|got it|ok(?:ay)?|roger|noted|understood|sounds good|of course|certainly|absolutely|alright|great|thanks|thank you|sorry|` +
		`hi(?: there)?|hello|hey|good (?:morning|afternoon|evening)|no problem|(?:quick )?heads[ -]?up|fyi|(?:quick |status )?update|quick note|` +
		`(?:i )?just checked|here(?:'s| is) (?:the |a quick )?update|here(?:'s| is) what i found|good news` +
		`)(?:\s*[,，:：、!！。；;~～—]+\s*|\s*\.\s+|\s+-\s+|\s*\.?$)|(?:我来帮你|我这就帮你|我马上帮你|已经?帮你)\s*)`)
	// todayReceiptRe is all a mere receipt says after that.
	todayReceiptRe = regexp.MustCompile(`(?i)^(?:我?(?:这就|马上|现在|先|来|去)*(?:看看?|看一?下|查查?|查一?下|处理一?下?|安排|开始)|正在(?:看|查|处理)|处理中|` +
		`稍等(?:一下|片刻)?|稍后(?:回复|再看)|在做了|已(?:开始|派发|启动|安排)|可以|行|` +
		`on it|will (?:do|check)|working on it|checking(?: now)?|looking into it|started|dispatched|in progress|one (?:sec|moment)|copy that|yes|yep|ack(?:nowledged)?` +
		`)?[。.！!~～…\s]*$`)
	todaySentenceRe = regexp.MustCompile(`^.{4,}?(?:[。！？；]|[.!?;](?:\s|$))`)

	todayQuotaRe    = regexp.MustCompile(`(?i)(?:quota|budget)[_\s-]+(?:exceeded|exhausted|reached)`)
	todayContextRe  = regexp.MustCompile(`(?i)context[_\s-]+(?:length|window)|maximum\s+context|(?:input|prompt)\s+is\s+too\s+long|too\s+many\s+tokens|上下文(?:长度)?(?:超|过长)`)
	todayOverloadRe = regexp.MustCompile(`(?i)overloaded|\b529\b|at\s+capacity|too\s+busy|过载|繁忙`)
	todayAuthRe     = regexp.MustCompile(`(?i)\b40[13]\b|unauthori[sz]ed|unauthenticated|forbidden|permission[_\s-]+denied|api[_\s-]*key|authenticat|认证失败|鉴权失败`)
	todayTimeoutRe  = regexp.MustCompile(`(?i)deadline[_\s]*exceeded|timed?[_\s-]*out|\b(?:408|504)\b|超时`)
	todayModelRe    = regexp.MustCompile(`(?i)(?:invalid|unsupported|unknown)\s+model|model\s+not\s+found|no\s+models?\s+(?:available|configured)|模型不可用`)
)

// todayPoint is line without its opening pleasantries, "" when nothing but a
// receipt ("好的，马上看") is left.
func todayPoint(line string) string {
	for at := todayLeadRe.FindStringIndex(line); at != nil; at = todayLeadRe.FindStringIndex(line) {
		line = line[at[1]:]
	}
	if line = strings.TrimSpace(line); todayReceiptRe.MatchString(line) {
		return ""
	}
	return line
}

// todayGist is what a message comes to, in one line of up to max runes: the
// first sentence of its first line with a point, after the heading or label
// ("结论：") over it. "" for a message with none.
func todayGist(text string, max int) string {
	label := ""
	for line := range strings.Lines(pendingFenceRe.ReplaceAllString(text, "\n")) {
		s := todayPoint(cleanSearchReplySnippet(&Entry{Text: pdLinkRe.ReplaceAllString(line, "$1")}))
		if s == "" {
			continue
		}
		colon := strings.HasSuffix(s, "：") || strings.HasSuffix(s, ":")
		if label == "" && utf8.RuneCountInString(s) <= 24 && (colon || strings.HasPrefix(strings.TrimSpace(line), "#")) {
			if label = s + " "; !colon {
				label = s + " — "
			}
			continue
		}
		return clipRunes(label+cmp.Or(todaySentenceRe.FindString(s), s), max)
	}
	return clipRunes(strings.TrimRight(label, ":： —"), max)
}

// todaySummary is where conversation g got to in said: its latest reply with a
// point, else what the human last asked. An unnamed one is titled by its first
// line, which is not said again.
func todaySummary(g SuperTopicView, said []*Entry) string {
	asked := ""
	for _, e := range slices.Backward(said) {
		text := e.Text
		if e.Role == "user" {
			text = userEntryQuotePreview(e)
		}
		if g.Topic == "" && e.ID == g.RootID {
			_, text, _ = strings.Cut(strings.TrimSpace(text), "\n")
		}
		if s := todayGist(text, todaySummaryRunes); e.Role != "user" && s != "" {
			return s
		} else {
			asked = cmp.Or(asked, s)
		}
	}
	return asked
}

// todayErrorKinds name what a failed worker ran into, the first that fits.
var todayErrorKinds = []struct {
	kind string
	is   func(string) bool
}{
	{"quota", func(s string) bool {
		return hardQuotaLineMatches(s) || todayQuotaRe.MatchString(s) || isQuotaExhaustedError(s) && !isWorkerRateLimitError(s)
	}},
	{"region", isRegionRestrictedError},
	{"context_length", todayContextRe.MatchString},
	{"overloaded", todayOverloadRe.MatchString},
	{"rate_limit", isWorkerRateLimitError},
	{"auth", func(s string) bool { return isWorkerCLIAuthError(s) || todayAuthRe.MatchString(s) }},
	{"timeout", todayTimeoutRe.MatchString},
	{"network", networkTransportErrRe.MatchString},
	{"model_invalid", todayModelRe.MatchString},
	{"server_error", workerRetryableRe.MatchString},
}

// todayErrorKind is the kind of a worker's raw error, for the page to word;
// "unknown" when it is none it knows.
func todayErrorKind(raw string) string {
	for _, k := range todayErrorKinds {
		if k.is(raw) {
			return k.kind
		}
	}
	return "unknown"
}

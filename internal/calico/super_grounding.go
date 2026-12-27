package calico

import (
	"context"
	"encoding/json"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func cloneEntryGrounding(g *EntryGrounding) *EntryGrounding {
	if g == nil {
		return nil
	}
	cp := *g
	cp.Evidence = slices.Clone(g.Evidence)
	return &cp
}

type routerTurnScan struct {
	HasTranscript     bool
	HasLiveCheck      bool
	HasMemory         bool
	HasDispatch       bool
	HasAdmin          bool
	HasUserAttachment bool
}

type routerReplyGrounding struct {
	askedAt       time.Time
	pane, session string
	scan          routerTurnScan
}

// scanRouterTurnGrounding uses its own in-flight slot prefix so a slow
// grounding scan cannot starve or blank the next router delivery baseline.
// A missing or late transcript leaves the reply unlabelled.
func (sp *Super) scanRouterTurnGrounding(ctx context.Context) *routerReplyGrounding {
	sp.mu.Lock()
	res := routerReplyGrounding{askedAt: sp.routerAskedAt, pane: sp.routerTurnPane, session: sp.routerTurnSession}
	srv := sp.s
	if srv == nil || res.askedAt.IsZero() || (res.pane == "" && res.session == "") {
		sp.mu.Unlock()
		return nil
	}
	kind, dir := sp.effectiveRouterSettingsLocked().RouterKind, sp.routerDir()
	before, triggers := sp.routerTurnPreUserCnt, slices.Clone(sp.routerTurnTriggers)
	sp.mu.Unlock()

	key := "grounding:router:" + firstNonEmpty(res.pane, res.session)
	if ctx.Err() != nil || !sp.tryStartBaselineRead(key) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	result := make(chan routerTurnScan, 1)
	go func() {
		finished := false
		defer func() {
			if !finished {
				sp.finishBaselineRead(key)
			}
		}()
		msgs, count, ok := sp.loadRouterTranscript(srv, kind, res.session, res.pane, dir)
		var scan routerTurnScan
		if ok {
			scan = scanTranscriptGrounding(msgs, count, before, triggers, dir)
		}
		finished = true
		sp.finishBaselineRead(key)
		result <- scan
	}()
	select {
	case res.scan = <-result:
		if res.scan.HasTranscript {
			return &res
		}
	case <-ctx.Done():
	}
	return nil
}

// resolveReplyGroundingLocked combines Hub-native worker report attribution
// with the lock-free Router transcript scan, suppressing false-positive
// "no_check" warnings on casual chat, system replies, attachments, dispatch
// receipts, and relayed worker reports.
func (sp *Super) resolveReplyGroundingLocked(e *Entry, thread, effReID, explicitWorker, resolvedWorker, topic string, scan *routerReplyGrounding) *EntryGrounding {
	if sp == nil || e == nil || isSystemGroundingExempt(e) {
		return nil
	}
	if workers := sp.resolveWorkerGroundingSourcesLocked(e, thread, effReID, explicitWorker, resolvedWorker, topic); len(workers) > 0 {
		primary := workers[0]
		return &EntryGrounding{
			Mode:   GroundingModeFromTask,
			Label:  sp.readableWorkerLabelLocked(primary),
			Worker: primary,
		}
	}
	if scan == nil || scan.askedAt != sp.routerAskedAt || scan.pane != sp.routerTurnPane || scan.session != sp.routerTurnSession {
		return nil
	}
	if !scan.scan.HasTranscript {
		return nil
	}
	if scan.scan.HasLiveCheck {
		return &EntryGrounding{Mode: GroundingModeChecked}
	}
	if sp.turnHasAttachmentTriggerLocked(e, e.Thread, effReID, firstNonEmpty(topic, e.Topic), sp.routerTurnTriggers, &scan.scan) {
		return nil
	}
	shortAck := len(e.Options) == 0 && len(e.Files) == 0 && utf8.RuneCountInString(strings.TrimSpace(e.Text)) <= 120
	if scan.scan.HasDispatch || sp.hasRecentSpawnSinceLocked(sp.routerAskedAt) {
		if !scan.scan.HasMemory || shortAck {
			return nil
		}
	}
	if scan.scan.HasAdmin {
		if !scan.scan.HasMemory || shortAck {
			return nil
		}
	}
	if !replyHasFactualOrStateClaim(e.Text, e.Files) {
		return nil
	}
	if scan.scan.HasMemory {
		return &EntryGrounding{Mode: GroundingModeMemory}
	}
	return &EntryGrounding{Mode: GroundingModeNoCheck}
}

// transcriptGrounding returns the raw grounding mode for a single Router turn.
func transcriptGrounding(msgs []*Message, count, before int, triggers []string, routerDir string) string {
	s := scanTranscriptGrounding(msgs, count, before, triggers, routerDir)
	if !s.HasTranscript {
		return ""
	}
	if s.HasLiveCheck {
		return GroundingModeChecked
	}
	if s.HasMemory {
		return GroundingModeMemory
	}
	return GroundingModeNoCheck
}

// The delivery's trigger IDs anchor the turn even when the transcript's
// pre-delivery user count is unavailable or a prompt arrived mid-turn.
func scanTranscriptGrounding(msgs []*Message, count, before int, triggers []string, routerDir string) routerTurnScan {
	start := -1
	for i := len(msgs) - 1; i >= 0 && count > before; i-- {
		if m := msgs[i]; m != nil && m.Kind == "user" {
			if !userMsgMatchesAnyTrigger(m.Text, triggers) {
				break
			}
			start = i
			count--
		}
	}
	if start == -1 {
		return routerTurnScan{}
	}

	var out routerTurnScan
	if u := msgs[start]; u != nil && textHasAttachmentOrImage(u.Text) {
		out.HasUserAttachment = true
	}
	for _, m := range msgs[start+1:] {
		if m == nil || m.background {
			continue
		}
		if m.Kind == "user" {
			if textHasAttachmentOrImage(m.Text) {
				out.HasUserAttachment = true
			}
			continue
		}
		out.HasTranscript = true
		if m.Kind != "tool" {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(m.Status))
		if status != "done" || m.Error {
			continue
		}
		c := classifyRouterToolCall(m, routerDir)
		if c.hasLive {
			out.HasLiveCheck = true
		}
		if c.hasMemory {
			out.HasMemory = true
		}
		if c.hasDispatch {
			out.HasDispatch = true
		}
		if c.hasAdmin {
			out.HasAdmin = true
		}
	}
	return out
}

// ---------------------------------------------------------------- worker report exemption

func (sp *Super) resolveWorkerGroundingSourcesLocked(e *Entry, thread, effReID, explicitWorker, resolvedWorker, topic string) []string {
	if sp == nil || sp.st == nil {
		return nil
	}
	var out []string
	addWorker := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || name == routerName || isPeerGroundingRef(name) || slices.Contains(out, name) {
			return
		}
		out = append(out, name)
	}
	if wn := strings.TrimSpace(resolvedWorker); wn != "" {
		addWorker(wn)
	}
	if wn := strings.TrimSpace(explicitWorker); wn != "" && sp.st.Workers[wn] != nil {
		addWorker(wn)
	}
	if e != nil && e.Re != nil && e.Re.Worker != "" &&
		sp.workerForEventLocked(e.Re.Worker, quotedWorkerEventAt(e.Re, e.At, sp.findEntryLocked)) != nil {
		addWorker(e.Re.Worker)
	}

	var (
		explicitTurnNonWorker bool
		historicalRe          bool
		reRefEntry            *Entry
		reTopic               string
		checkEntryID          string
	)
	addEventWorker := func(name string, at time.Time) {
		if sp.workerForEventLocked(name, at) == nil {
			explicitTurnNonWorker = true
			return
		}
		addWorker(name)
	}
	if tid := strings.TrimPrefix(strings.TrimSpace(effReID), "#"); tid != "" {
		if trig := sp.findTriggerLocked(tid); trig != nil {
			if trig.Source == "worker" {
				addEventWorker(firstNonEmpty(trig.Ref, trig.From), trig.At)
			} else if trig.Source == "system" && trig.From == "watchdog" {
				addEventWorker(trig.Ref, trig.At)
			} else if sp.isCurrentTurnTriggerLocked(trig.ID) {
				explicitTurnNonWorker = true
			} else {
				historicalRe = true
				var eid string
				if trig.Source == "chat" {
					eid = chatTriggerEntryID(trig)
					checkEntryID = eid
				} else {
					eid = strings.TrimSpace(trig.Entry)
				}
				if eid != "" {
					reRefEntry = sp.findEntryLocked(eid)
				}
				reTopic = firstNonEmpty(sp.effectiveEntryTopicDisplayLocked(reRefEntry), cleanTopic(trig.Topic))
			}
		} else if ref := sp.findEntryLocked(tid); ref != nil {
			if ref.Role == "event" && isWorkerEntryRef(ref.Ref) && ref.Tone != "spawn" {
				addEventWorker(ref.Ref, ref.At)
			} else if ref.Role == "user" || ref.Role == "calico" {
				historicalRe = true
				reRefEntry = ref
				checkEntryID = ref.ID
				reTopic = sp.effectiveEntryTopicDisplayLocked(ref)
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	if explicitTurnNonWorker {
		return nil
	}

	if reRefEntry == nil && e != nil && e.Re != nil {
		if eid := strings.TrimSpace(e.Re.Entry); eid != "" {
			if ref := sp.findEntryLocked(eid); ref != nil && (ref.Role == "user" || ref.Role == "calico") {
				reRefEntry = ref
				if checkEntryID == "" {
					checkEntryID = ref.ID
				}
				if reTopic == "" {
					reTopic = sp.effectiveEntryTopicDisplayLocked(ref)
				}
				historicalRe = true
			}
		}
	}
	if checkEntryID == "" && reRefEntry != nil && (reRefEntry.Role == "user" || reRefEntry.Role == "calico") {
		checkEntryID = reRefEntry.ID
	}
	if checkEntryID != "" && sp.isCurrentTurnChatEntryLocked(checkEntryID) {
		return nil
	}

	if historicalRe {
		if topicsConflict(reTopic, topic) {
			return nil
		}
		effTopic := firstNonEmpty(cleanTopic(topic), reTopic)
		var candidates []string
		if wn := sp.singleTurnWorkerLocked(thread, effTopic); wn != "" {
			candidates = []string{wn}
		} else {
			candidates = sp.pureTurnWorkersLocked(thread, effTopic, false)
		}
		for _, wn := range candidates {
			if sp.workerMatchesHistoricalReLocked(wn, reRefEntry, effTopic) {
				addWorker(wn)
			}
		}
		return out
	}

	if wn := sp.singleTurnWorkerLocked(thread, topic); wn != "" {
		addWorker(wn)
		return out
	}
	for _, wn := range sp.pureTurnWorkersLocked(thread, topic, true) {
		addWorker(wn)
	}
	return out
}

func (sp *Super) isCurrentTurnTriggerLocked(trigID string) bool {
	if sp == nil {
		return false
	}
	trigID = strings.TrimSpace(trigID)
	return trigID != "" && (slices.Contains(sp.routerTurnTriggers, trigID) || sp.routerDelivering[trigID])
}

func (sp *Super) isCurrentTurnChatEntryLocked(entryID string) bool {
	if sp == nil || sp.st == nil {
		return false
	}
	entryID = strings.TrimSpace(entryID)
	if entryID == "" {
		return false
	}
	matches := func(tid string) bool {
		t := sp.findTriggerLocked(tid)
		if t == nil || t.Source != "chat" || t.Status == "ignored" {
			return false
		}
		eid := chatTriggerEntryID(t)
		return eid != "" && sp.isLinkedToEntryLocked(eid, entryID)
	}
	for _, tid := range sp.routerTurnTriggers {
		if matches(tid) {
			return true
		}
	}
	for tid, delivering := range sp.routerDelivering {
		if delivering && matches(tid) {
			return true
		}
	}
	return false
}

func (sp *Super) workerMatchesHistoricalReLocked(workerName string, refEntry *Entry, targetTopic string) bool {
	if sp == nil || sp.st == nil {
		return false
	}
	workerName = strings.TrimSpace(workerName)
	if workerName == "" {
		return false
	}
	wTopic := sp.workerTopicLocked(workerName)
	targetTopic = cleanTopic(targetTopic)
	if topicsConflict(wTopic, targetTopic) {
		return false
	}
	if refEntry != nil && refEntry.ID != "" {
		if w := sp.st.Workers[workerName]; w != nil {
			orig := strings.TrimSpace(w.OriginEntry)
			if orig != "" && (sp.isLinkedToEntryLocked(orig, refEntry.ID) || sp.isLinkedToEntryLocked(refEntry.ID, orig)) {
				return true
			}
		}
		if refEntry.Re != nil && strings.TrimSpace(refEntry.Re.Worker) == workerName {
			return true
		}
	}
	return wTopic != "" && targetTopic != ""
}

func (sp *Super) pureTurnWorkersLocked(thread, replyTopic string, allowAllFallback bool) []string {
	if sp == nil || sp.st == nil || len(sp.routerTurnTriggers) == 0 {
		return nil
	}
	wantThread := normalizeThreadID(thread)
	tp := cleanTopic(replyTopic)
	var allWorkers, exactTopicWorkers, compatibleWorkers []string
	hasNonWorker := false
	nonWorkerMatchesTopic := false
	appendUnique := func(dst []string, name string) []string {
		if name == "" || slices.Contains(dst, name) {
			return dst
		}
		return append(dst, name)
	}
	recordNonWorker := func(t *Trigger) {
		hasNonWorker = true
		if tp == "" || normalizeThreadID(t.Thread) != wantThread {
			return
		}
		nt := cleanTopic(t.Topic)
		if nt == "" {
			if eid := chatTriggerEntryID(t); eid != "" {
				nt = sp.effectiveEntryTopicDisplayLocked(sp.findEntryLocked(eid))
			}
		}
		if nt != "" && !topicsConflict(nt, tp) {
			nonWorkerMatchesTopic = true
		}
	}
	for _, tid := range sp.routerTurnTriggers {
		t := sp.findTriggerLocked(tid)
		if t == nil || t.Status == "ignored" || t.Source == "router" {
			continue
		}
		if len(t.Targets) > 0 && !contains(t.Targets, routerName) {
			continue
		}
		if t.Source == "system" && !strings.HasPrefix(t.From, "routine:") && t.From != "watchdog" {
			continue
		}
		if normalizeThreadID(t.Thread) != wantThread {
			hasNonWorker = true
			continue
		}
		var wName string
		if t.Source == "worker" {
			wName = firstNonEmpty(strings.TrimSpace(t.Ref), strings.TrimSpace(t.From))
		} else if t.Source == "system" && t.From == "watchdog" {
			wName = strings.TrimSpace(t.Ref)
		} else {
			recordNonWorker(t)
			continue
		}
		if sp.workerForEventLocked(wName, t.At) == nil {
			hasNonWorker = true
			continue
		}
		allWorkers = appendUnique(allWorkers, wName)
		if tp == "" {
			compatibleWorkers = appendUnique(compatibleWorkers, wName)
			continue
		}
		wTopic := cleanTopic(t.Topic)
		if wTopic == "" {
			wTopic = sp.workerEventTopicLocked(t.Source, t.From, t.Ref)
		}
		if wTopic != "" && !topicsConflict(wTopic, tp) {
			exactTopicWorkers = appendUnique(exactTopicWorkers, wName)
			compatibleWorkers = appendUnique(compatibleWorkers, wName)
		} else if wTopic == "" {
			compatibleWorkers = appendUnique(compatibleWorkers, wName)
		}
	}
	if len(allWorkers) == 0 {
		return nil
	}
	for tid, delivering := range sp.routerDelivering {
		if !delivering || slices.Contains(sp.routerTurnTriggers, tid) {
			continue
		}
		t := sp.findTriggerLocked(tid)
		if t == nil || t.Status == "ignored" || t.Source == "router" {
			continue
		}
		if len(t.Targets) > 0 && !contains(t.Targets, routerName) {
			continue
		}
		if t.Source == "system" && !strings.HasPrefix(t.From, "routine:") && t.From != "watchdog" {
			continue
		}
		if t.Source == "worker" || (t.Source == "system" && t.From == "watchdog") {
			continue
		}
		recordNonWorker(t)
	}
	if !hasNonWorker {
		if len(exactTopicWorkers) > 0 {
			return exactTopicWorkers
		}
		if len(compatibleWorkers) > 0 {
			return compatibleWorkers
		}
		if allowAllFallback {
			return allWorkers
		}
		return nil
	}
	if len(exactTopicWorkers) > 0 && !nonWorkerMatchesTopic {
		return exactTopicWorkers
	}
	return nil
}

func (sp *Super) hasRecentSpawnSinceLocked(since time.Time) bool {
	if sp == nil || sp.st == nil || since.IsZero() {
		return false
	}
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e == nil {
			continue
		}
		if e.At.Before(since) {
			break
		}
		if e.Role == "event" && e.Tone == "spawn" {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- exemptions & factual claim filter

func isPeerGroundingRef(ref string) bool {
	return strings.HasPrefix(ref, "peer:") || strings.HasPrefix(ref, "peer-req:")
}

func isSystemGroundingExempt(e *Entry) bool {
	if e == nil || e.Role != "calico" {
		return true
	}
	if strings.TrimSpace(e.Tone) != "" || len(e.SwitchOptions) > 0 || isPeerGroundingRef(e.Ref) {
		return true
	}
	return false
}

var (
	chitchatURLOrPathRe = regexp.MustCompile(`(?i)(?:https?://|[a-z]:\\|(?:^|[\s(「『【'"` + "`" + `])(?:~|\.{1,2})?/[^\s]+|[a-z0-9_.-]+/[a-z0-9_.-]+|\b[a-z0-9_-]+\.(?:go|js|jsx|ts|tsx|py|rb|rs|java|c|cc|cpp|h|hpp|sh|bash|zsh|md|json|ya?ml|toml|sql|css|scss|html?|xml|txt|log|csv|pdf|png|jpe?g|svg|zip|tar|gz|env|conf|ini)\b)`)
	chitchatTableRe     = regexp.MustCompile(`(?m)^\s*\|.*\|`)
	orderedListMarkerRe = regexp.MustCompile(`(?m)^\s*\d+(?:[.)]\s+|[、）]\s*)`)
	attachBlockInlineRe = regexp.MustCompile(`(?i)(?:^|\n)(?:附件[：:]|attachments?[：:])[ \t]*(?:\n|(?:~|\.{1,2})?/|/|[a-z]:\\)`)
	attachImageTokenRe  = regexp.MustCompile(`(?i)\[image(?::[^\]]*)?\]|!\[[^\]\n]*\]\([^)\n]+\)`)
	attachCalicoPathRe  = regexp.MustCompile(`(?i)(?:/\.(?:` + legacyName + `|calico)/(?:uploads|images)/|/api/uploads/)`)
	factualClaimZHRe    = regexp.MustCompile(`(?:线上|现网|进程|端口|集群|节点|主机|数据库|报错|日志|监控|告警|延迟|吞吐|负载|内存|磁盘|配额|余额|额度|分支|提交|单测|热替|发版|上线|部署|合入|合并|定时任务|默认值|配置(?:为|是|里)|目前(?:已|正在|还是|处于|没有|正常|异常|在线|离线)|当前(?:已|正在|还是|处于|没有|正常|异常|在线|离线|配置|默认|状态)|已经(?:上线|发布|部署|合入|合并|修复|完成|解决|关闭|恢复|跑完|通过|开启|停掉|更新|同步|结束)|还没(?:上线|发布|部署|合入|合并|修复|完成|同步)|最新(?:版本|状态|数据|结果|进展|记录|日志|提交)|实测|查到|显示为|统计|总数|条数|行数|按(?:之前|上次|记忆|记录)|根据(?:记忆|之前|上次|记录)|记忆(?:里|中)|印象(?:里|中)|记得(?:是|之前|上次)|上次(?:跑|发版|检查|看|改|提)|服务.{0,8}(?:正常|异常|在线|离线|挂了|恢复|运行|启动|停止|重启)|测试.{0,8}(?:通过|失败|挂了))`)
	factualClaimENRe    = regexp.MustCompile(`(?i)\b(?:currently|already|latest)\s+(?:running|deployed|merged|fixed|online|offline|healthy|active|passing|failing|live|enabled|disabled|synced|updated|completed|closed|up|down)\b|\b(?:is|are|was|were)\s+(?:online|offline|running|healthy|deployed|merged|failing|passing|enabled|disabled|down|up)\b|\b(?:tests?\s+(?:pass|passed|fail|failed)|no\s+errors?|zero\s+errors?|default(?:s|\s+is|\s+to)|configured\s+(?:to|as)|from\s+memory|as\s+i\s+recall|if\s+i\s+remember|last\s+run|status\s+is|currently\s+on\s+branch|commit\s+[0-9a-f]{6,}|port\s+\d+|version\s+v?\d)\b`)
)

func textHasAttachmentOrImage(s string) bool {
	if s == "" {
		return false
	}
	if strings.Contains(s, "附件：\n") || strings.Contains(s, "附件:\n") || strings.Contains(s, "[引用前文附件：") {
		return true
	}
	return attachImageTokenRe.MatchString(s) || attachCalicoPathRe.MatchString(s) || attachBlockInlineRe.MatchString(s)
}

func (sp *Super) entryOrQuotedHasAttachmentLocked(e *Entry) bool {
	if e == nil {
		return false
	}
	if len(e.Files) > 0 || textHasAttachmentOrImage(e.Text) {
		return true
	}
	if e.Re != nil {
		if textHasAttachmentOrImage(e.Re.Text) {
			return true
		}
		if pid := strings.TrimSpace(e.Re.Entry); pid != "" && sp != nil && sp.st != nil {
			if parent := sp.findEntryLocked(pid); parent != nil {
				if len(parent.Files) > 0 || textHasAttachmentOrImage(parent.Text) {
					return true
				}
			}
		}
	}
	return false
}

func (sp *Super) turnHasAttachmentTriggerLocked(e *Entry, thread, effReID, replyTopic string, turnTriggers []string, scan *routerTurnScan) bool {
	if sp == nil || sp.st == nil {
		return scan != nil && scan.HasUserAttachment
	}
	if explicitRe := strings.TrimPrefix(strings.TrimSpace(effReID), "#"); explicitRe != "" {
		if trig := sp.findTriggerLocked(explicitRe); trig != nil {
			if textHasAttachmentOrImage(trig.Text) {
				return true
			}
			if eid := chatTriggerEntryID(trig); eid != "" {
				if sp.entryOrQuotedHasAttachmentLocked(sp.findEntryLocked(eid)) {
					return true
				}
			}
			return scan != nil && scan.HasUserAttachment && len(turnTriggers) <= 1
		}
		if ref := sp.findEntryLocked(explicitRe); ref != nil {
			if sp.entryOrQuotedHasAttachmentLocked(ref) {
				return true
			}
			return scan != nil && scan.HasUserAttachment && len(turnTriggers) <= 1
		}
	}
	if e != nil && e.Re != nil {
		if textHasAttachmentOrImage(e.Re.Text) {
			return true
		}
		if reID := strings.TrimSpace(e.Re.Entry); reID != "" {
			if ref := sp.findEntryLocked(reID); ref != nil {
				if sp.entryOrQuotedHasAttachmentLocked(ref) {
					return true
				}
				if len(turnTriggers) > 1 {
					return false
				}
			}
		}
	}
	if e != nil && strings.TrimSpace(e.TurnOrigin) != "" {
		if sp.entryOrQuotedHasAttachmentLocked(sp.findEntryLocked(strings.TrimSpace(e.TurnOrigin))) {
			return true
		}
	}
	wantThread := normalizeThreadID(thread)
	tp := cleanTopic(replyTopic)
	for _, tid := range turnTriggers {
		t := sp.findTriggerLocked(tid)
		if t == nil || t.Status == "ignored" || t.Source == "router" || t.Source == "worker" {
			continue
		}
		if normalizeThreadID(t.Thread) != wantThread {
			continue
		}
		if tp != "" && topicsConflict(t.Topic, tp) {
			continue
		}
		if textHasAttachmentOrImage(t.Text) {
			return true
		}
		if eid := chatTriggerEntryID(t); eid != "" {
			u := sp.findEntryLocked(eid)
			if u != nil && (tp == "" || !topicsConflict(sp.effectiveEntryTopicDisplayLocked(u), tp)) {
				if sp.entryOrQuotedHasAttachmentLocked(u) {
					return true
				}
			}
		}
	}
	return scan != nil && scan.HasUserAttachment
}

// replyHasFactualOrStateClaim reports whether a Calico reply asserts concrete
// live state, data, code/file references, or factual conclusions (as opposed to
// brief confirmations, greetings, or pure opinion/design discussions).
func replyHasFactualOrStateClaim(text string, files []string) bool {
	if len(files) > 0 {
		return true
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if strings.Contains(trimmed, "`") || strings.Contains(trimmed, "~~~") {
		return true
	}
	if chitchatURLOrPathRe.MatchString(trimmed) || chitchatTableRe.MatchString(trimmed) {
		return true
	}
	// Strip leading ordered-list markers ("1. ", "2) ", "1、", "1）") so pure opinion
	// lists do not count as numeric data while real metrics/ports/versions do.
	bodyNoListNums := orderedListMarkerRe.ReplaceAllString(trimmed, "")
	for _, r := range bodyNoListNums {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return factualClaimZHRe.MatchString(trimmed) || factualClaimENRe.MatchString(trimmed)
}

// ---------------------------------------------------------------- tool & shell classification

type routerToolFlags struct {
	hasLive     bool
	hasMemory   bool
	hasDispatch bool
	hasAdmin    bool
}

var (
	groundingIgnoredTools = map[string]bool{
		"todowrite": true, "todo_write": true, "todoread": true, "todo_read": true,
		"update_steps": true, "updatesteps": true, "update_plan": true, "updateplan": true,
		"ask_question": true, "askuserquestion": true, "enterplanmode": true, "exitplanmode": true,
		"define_subagent": true, "manage_subagents": true, "manage_task": true,
		"schedule": true, "sleep": true, "send_message": true,
	}
	groundingShellTools = map[string]bool{
		"bash": true, "run_command": true, "local_shell_call": true, "exec_command": true,
		"shell": true, "shell_command": true, "terminal.exec": true, "execute": true,
		"command_status": true, "send_command_input": true,
	}
	groundingFileToolKind = map[string]string{
		"read": "read", "read_file": "read", "view_file": "read", "view_file_outline": "read",
		"view_code_item": "read", "list_dir": "read", "fs.read": "read",
		"edit": "edit", "edit_file": "edit", "multiedit": "edit", "multi_edit": "edit",
		"write": "edit", "write_file": "edit", "write_to_file": "edit",
		"replace_file_content": "edit", "multi_replace_file_content": "edit",
		"apply_patch": "edit", "notebookedit": "edit", "fs.patch": "edit", "fs.write": "edit",
		"grep": "search", "grep_search": "search", "glob": "search", "find_by_name": "search",
		"workspace.search": "search", "ripgrep": "search", "rg": "search", "search": "search",
	}
	groundingMemoryOnlyTools = map[string]bool{
		"memory_read": true, "read_memory": true, "memory_write": true, "write_memory": true,
		"save_memory": true, "memory_search": true, "search_memory": true, "list_memory": true,
	}
	shellNoopBuiltins = map[string]bool{
		"cd": true, "pushd": true, "popd": true, "export": true, "unset": true,
		"set": true, "shopt": true, "true": true, "false": true, ":": true,
		"sleep": true, "wait": true, "hash": true, "alias": true, "unalias": true,
	}
	shellFileInspectBins = map[string]bool{
		"cat": true, "head": true, "tail": true, "less": true, "more": true,
		"nl": true, "wc": true, "sed": true, "awk": true, "grep": true,
		"egrep": true, "fgrep": true, "rg": true, "ag": true, "ls": true,
		"ll": true, "find": true, "fd": true, "stat": true, "file": true,
		"tee": true, "touch": true, "mkdir": true, "rm": true, "cp": true,
		"mv": true, "bat": true, "tree": true,
	}
	purePipeFilterBins = map[string]bool{
		"head": true, "tail": true, "grep": true, "egrep": true, "fgrep": true, "rg": true,
		"sed": true, "awk": true, "cut": true, "tr": true, "sort": true, "uniq": true,
		"wc": true, "jq": true, "yq": true, "cat": true, "nl": true, "fmt": true,
		"column": true, "fold": true, "rev": true, "less": true, "more": true,
	}
	shellHeredocStartRe = regexp.MustCompile(`<<-?\s*(?:'([^']+)'|"([^"]+)"|\\?([A-Za-z0-9_.-]+))`)
	calicoEntryRefRe    = regexp.MustCompile(`^#?[te]\d+$`)
)

func normalizeGroundingToolName(name string) string {
	low := strings.ToLower(strings.TrimSpace(name))
	for _, pfx := range []string{"default_api:", "functions.", "tools.", "tool:"} {
		low = strings.TrimPrefix(low, pfx)
	}
	return low
}

func classifyRouterToolCall(m *Message, routerDir string) routerToolFlags {
	if m == nil || m.Kind != "tool" {
		return routerToolFlags{}
	}
	low := normalizeGroundingToolName(m.Name)
	if groundingIgnoredTools[low] || isPlanToolName(low) {
		return routerToolFlags{}
	}
	if groundingMemoryOnlyTools[low] || strings.HasPrefix(low, "memory/") {
		return routerToolFlags{hasMemory: true}
	}
	if groundingShellTools[low] || m.Category == "command" {
		return classifyShellCommand(extractShellCommandText(m), routerDir)
	}
	if kind, ok := groundingFileToolKind[low]; ok || m.Category == "read" || m.Category == "edit" || m.Category == "search" {
		if kind == "" {
			kind = m.Category
		}
		paths := extractToolFilePaths(m, kind)
		if len(paths) > 0 && allMemoryOrInstructionPaths(paths, routerDir) {
			return routerToolFlags{hasMemory: true}
		}
		return routerToolFlags{hasLive: true}
	}
	return routerToolFlags{hasLive: true}
}

func extractShellCommandText(m *Message) string {
	if m == nil {
		return ""
	}
	if d := strings.TrimSpace(m.Detail); d != "" {
		if strings.HasPrefix(d, "{") {
			var obj map[string]any
			if json.Unmarshal([]byte(d), &obj) == nil {
				if cmd := argString(obj, "command", "cmd", "CommandLine"); cmd != "" {
					return cmd
				}
			}
		} else {
			return d
		}
	}
	return strings.TrimSpace(firstNonEmpty(m.Input, m.Summary))
}

func classifyShellCommand(raw, routerDir string) routerToolFlags {
	if strings.TrimSpace(raw) == "" {
		return routerToolFlags{}
	}
	var agg routerToolFlags
	for _, stmt := range splitShellStatements(stripShellHeredocs(raw)) {
		res := classifyShellPipeline(splitShellPipeline(stmt), routerDir)
		agg.hasLive = agg.hasLive || res.hasLive
		agg.hasMemory = agg.hasMemory || res.hasMemory
		agg.hasDispatch = agg.hasDispatch || res.hasDispatch
		agg.hasAdmin = agg.hasAdmin || res.hasAdmin
	}
	return agg
}

func stripShellHeredocs(cmd string) string {
	norm := strings.ReplaceAll(cmd, "\r\n", "\n")
	if !strings.Contains(norm, "<<") {
		return norm
	}
	lines := strings.Split(norm, "\n")
	out := make([]string, 0, len(lines))
	var pendingDelims []string
	for _, line := range lines {
		if len(pendingDelims) > 0 {
			if strings.TrimLeft(line, "\t ") == pendingDelims[0] {
				pendingDelims = pendingDelims[1:]
			}
			continue
		}
		out = append(out, line)
		for _, m := range shellHeredocStartRe.FindAllStringSubmatch(line, -1) {
			if delim := firstNonEmpty(m[1], m[2], m[3]); delim != "" {
				pendingDelims = append(pendingDelims, delim)
			}
		}
	}
	return strings.Join(out, "\n")
}

func splitShellStatements(cmd string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	parenDepth := 0
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if quote != 0 {
			cur.WriteByte(c)
			if c == '\\' && quote == '"' && i+1 < len(cmd) {
				i++
				cur.WriteByte(cmd[i])
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\\' && i+1 < len(cmd) {
			cur.WriteByte(c)
			i++
			cur.WriteByte(cmd[i])
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			cur.WriteByte(c)
			continue
		}
		if c == '(' {
			parenDepth++
			cur.WriteByte(c)
			continue
		}
		if c == ')' && parenDepth > 0 {
			parenDepth--
			cur.WriteByte(c)
			continue
		}
		if parenDepth == 0 {
			if c == ';' || c == '\n' {
				flush()
				continue
			}
			if (c == '&' && i+1 < len(cmd) && cmd[i+1] == '&') ||
				(c == '|' && i+1 < len(cmd) && cmd[i+1] == '|') {
				flush()
				i++
				continue
			}
		}
		cur.WriteByte(c)
	}
	flush()
	return out
}

func splitShellPipeline(stmt string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	parenDepth := 0
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(stmt); i++ {
		c := stmt[i]
		if quote != 0 {
			cur.WriteByte(c)
			if c == '\\' && quote == '"' && i+1 < len(stmt) {
				i++
				cur.WriteByte(stmt[i])
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\\' && i+1 < len(stmt) {
			cur.WriteByte(c)
			i++
			cur.WriteByte(stmt[i])
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			cur.WriteByte(c)
			continue
		}
		if c == '(' {
			parenDepth++
			cur.WriteByte(c)
			continue
		}
		if c == ')' && parenDepth > 0 {
			parenDepth--
			cur.WriteByte(c)
			continue
		}
		if parenDepth == 0 && c == '|' {
			flush()
			continue
		}
		cur.WriteByte(c)
	}
	flush()
	return out
}

func classifyShellPipeline(stages []string, routerDir string) routerToolFlags {
	if len(stages) == 0 {
		return routerToolFlags{}
	}
	if len(stages) >= 2 {
		lastBin, lastArgs, _ := parseShellStageFull(stages[len(stages)-1])
		if lastBin == "calico" && len(lastArgs) > 0 {
			sub := strings.ToLower(lastArgs[0])
			if sub == "reply" || sub == "react" || sub == "send" || sub == "spawn" {
				allPlumbing := true
				for _, st := range stages[:len(stages)-1] {
					b, a, redirs := parseShellStageFull(st)
					if len(redirs) > 0 || (b != "echo" && b != "printf" && !(b == "cat" && len(nonFlagArgs(a)) == 0)) {
						allPlumbing = false
						break
					}
				}
				if allPlumbing {
					if sub == "send" || sub == "spawn" {
						return routerToolFlags{hasDispatch: true}
					}
					return routerToolFlags{}
				}
			}
		}
	}

	agg := classifyShellStage(stages[0], routerDir)
	for _, st := range stages[1:] {
		bin, args, redirs := parseShellStageFull(st)
		if !agg.hasLive && purePipeFilterBins[bin] && len(redirs) == 0 && !filterHasNonMemoryFileArg(bin, args, routerDir) {
			continue
		}
		next := classifyShellStage(st, routerDir)
		agg.hasLive = agg.hasLive || next.hasLive
		agg.hasMemory = agg.hasMemory || next.hasMemory
		agg.hasDispatch = agg.hasDispatch || next.hasDispatch
		agg.hasAdmin = agg.hasAdmin || next.hasAdmin
	}
	return agg
}

func filterHasNonMemoryFileArg(bin string, args []string, routerDir string) bool {
	switch bin {
	case "cat", "head", "tail", "wc", "sort", "uniq", "nl", "cut", "tr":
		files := extractSimpleFileArgs(bin, args)
		return len(files) > 0 && !allMemoryOrInstructionPaths(files, routerDir)
	}
	return false
}

func classifyShellStage(stage, routerDir string) routerToolFlags {
	bin, args, redirs := parseShellStageFull(stage)
	if bin == "" || shellNoopBuiltins[bin] {
		return routerToolFlags{}
	}
	if bin == "echo" || bin == "printf" {
		if len(redirs) == 0 {
			return routerToolFlags{}
		}
		if allMemoryOrInstructionPaths(redirs, routerDir) {
			return routerToolFlags{hasMemory: true}
		}
		return routerToolFlags{hasLive: true}
	}
	if bin == "calico" {
		return classifyCalicoSubcommand(args)
	}
	if (bin == "sh" || bin == "bash" || bin == "zsh") && len(args) >= 2 && (args[0] == "-c" || args[0] == "-lc") {
		return classifyShellCommand(args[1], routerDir)
	}
	if shellFileInspectBins[bin] {
		paths := extractShellCommandPaths(bin, args, redirs)
		if len(paths) > 0 && allMemoryOrInstructionPaths(paths, routerDir) {
			return routerToolFlags{hasMemory: true}
		}
		if len(paths) == 0 && (bin == "cat" || bin == "head" || bin == "tail" || bin == "wc" || bin == "tee") {
			return routerToolFlags{}
		}
		return routerToolFlags{hasLive: true}
	}
	return routerToolFlags{hasLive: true}
}

func classifyCalicoSubcommand(args []string) routerToolFlags {
	sub := ""
	subIdx := -1
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			sub = strings.ToLower(a)
			subIdx = i
			break
		}
	}
	if sub == "" {
		return routerToolFlags{}
	}
	rest := args[subIdx+1:]
	switch sub {
	case "reply", "react", "list", "ls", "version", "help", "whoami":
		return routerToolFlags{}
	case "memory", "search":
		return routerToolFlags{hasMemory: true}
	case "spawn", "send":
		return routerToolFlags{hasDispatch: true}
	case "timer", "stop", "subscribe", "unsubscribe", "answer", "pause", "resume", "pin", "unpin", "cancel", "delete":
		return routerToolFlags{hasAdmin: true}
	case "show":
		return classifyCalicoShow(rest)
	default:
		return routerToolFlags{hasLive: true}
	}
}

func classifyCalicoShow(args []string) routerToolFlags {
	hasScreen := false
	target := ""
	valueFlags := map[string]bool{
		"-n": true, "--lines": true, "-lines": true, "--tail": true, "-tail": true,
		"--limit": true, "-limit": true, "--format": true, "-format": true,
		"--since": true, "--until": true,
		"--context": true, "-context": true, "-c": true,
		"--source": true, "-source": true,
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		low := strings.ToLower(a)
		if low == "--screen" || low == "-screen" {
			hasScreen = true
			continue
		}
		if strings.HasPrefix(low, "--screen=") || strings.HasPrefix(low, "-screen=") {
			hasScreen = true
			continue
		}
		if valueFlags[low] {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		if target == "" {
			target = a
		}
	}
	if hasScreen {
		return routerToolFlags{hasLive: true}
	}
	if target == "" {
		return routerToolFlags{}
	}
	if calicoEntryRefRe.MatchString(strings.ToLower(target)) {
		return routerToolFlags{hasMemory: true}
	}
	return routerToolFlags{hasLive: true}
}

func parseShellStageFull(stage string) (bin string, args []string, redirs []string) {
	toks := splitShellTokens(stage)
	if len(toks) == 0 {
		return "", nil, nil
	}
	cleaned := make([]string, 0, len(toks))
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if isRedirOp(t) {
			if i+1 < len(toks) {
				target := toks[i+1]
				if !strings.HasPrefix(target, "&") && target != "/dev/null" {
					redirs = append(redirs, target)
				}
				i++
			}
			continue
		}
		if _, target, ok := splitAttachedRedir(t); ok {
			if target != "" && !strings.HasPrefix(target, "&") && target != "/dev/null" {
				redirs = append(redirs, target)
			}
			continue
		}
		cleaned = append(cleaned, t)
	}
	for i := 0; i < len(cleaned); {
		t := cleaned[i]
		if isEnvAssignToken(t) {
			i++
			continue
		}
		b := strings.ToLower(path.Base(strings.ReplaceAll(t, "\\", "/")))
		if b == "env" {
			i++
			for i < len(cleaned) {
				nt := cleaned[i]
				if nt == "-u" || nt == "-C" || nt == "--unset" {
					i += 2
					continue
				}
				if strings.HasPrefix(nt, "-") || isEnvAssignToken(nt) {
					i++
					continue
				}
				break
			}
			continue
		}
		if b == "command" || b == "exec" || b == "nohup" || b == "time" {
			i++
			for i < len(cleaned) && strings.HasPrefix(cleaned[i], "-") {
				i++
			}
			continue
		}
		if b == "timeout" {
			i++
			for i < len(cleaned) && strings.HasPrefix(cleaned[i], "-") {
				if cleaned[i] == "-s" || cleaned[i] == "-k" || cleaned[i] == "--signal" || cleaned[i] == "--kill-after" {
					i += 2
				} else {
					i++
				}
			}
			if i < len(cleaned) {
				i++
			}
			continue
		}
		return b, cleaned[i+1:], redirs
	}
	return "", nil, redirs
}

func splitShellTokens(s string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	inTok := false
	flush := func() {
		if inTok {
			out = append(out, cur.String())
			cur.Reset()
			inTok = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
				continue
			}
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
			continue
		}
		if c == '\\' && i+1 < len(s) {
			i++
			cur.WriteByte(s[i])
			inTok = true
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			inTok = true
			continue
		}
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			flush()
			continue
		}
		cur.WriteByte(c)
		inTok = true
	}
	flush()
	return out
}

func isEnvAssignToken(t string) bool {
	eq := strings.IndexByte(t, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := t[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_' || (i > 0 && c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func isRedirOp(t string) bool {
	switch t {
	case ">", ">>", "<", "1>", "1>>", "2>", "2>>", "&>", "&>>", ">|", "<<<":
		return true
	}
	return false
}

func splitAttachedRedir(t string) (op, target string, ok bool) {
	for _, pfx := range []string{"2>>", "1>>", "&>>", ">>", "2>", "1>", "&>", ">|", ">", "<"} {
		if strings.HasPrefix(t, pfx) && len(t) > len(pfx) {
			return pfx, t[len(pfx):], true
		}
	}
	return "", "", false
}

func nonFlagArgs(args []string) []string {
	var out []string
	afterDD := false
	for _, a := range args {
		if !afterDD && a == "--" {
			afterDD = true
			continue
		}
		if !afterDD && strings.HasPrefix(a, "-") {
			continue
		}
		out = append(out, a)
	}
	return out
}

func extractSimpleFileArgs(bin string, args []string) []string {
	valueFlags := map[string]bool{"-n": true, "-c": true, "-d": true, "-f": true, "-k": true, "-t": true, "-o": true}
	if bin == "head" || bin == "tail" {
		valueFlags["--lines"] = true
		valueFlags["--bytes"] = true
	}
	var out []string
	afterDD := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !afterDD && a == "--" {
			afterDD = true
			continue
		}
		if !afterDD && valueFlags[a] {
			i++
			continue
		}
		if !afterDD && strings.HasPrefix(a, "-") {
			continue
		}
		out = append(out, a)
	}
	return out
}

func extractShellCommandPaths(bin string, args, redirs []string) []string {
	paths := append([]string(nil), redirs...)
	switch bin {
	case "grep", "egrep", "fgrep", "rg", "ag":
		hasExplicitPattern := false
		valFlags := map[string]bool{
			"-e": true, "-f": true, "-m": true, "-A": true, "-B": true, "-C": true,
			"-g": true, "-t": true, "-T": true, "--glob": true, "--type": true,
			"--max-count": true, "--regexp": true, "--file": true,
		}
		var pos []string
		afterDD := false
		for i := 0; i < len(args); i++ {
			a := args[i]
			if !afterDD && a == "--" {
				afterDD = true
				continue
			}
			if !afterDD && valFlags[a] {
				if a == "-e" || a == "--regexp" || a == "-f" || a == "--file" {
					hasExplicitPattern = true
				}
				i++
				continue
			}
			if !afterDD && strings.HasPrefix(a, "-") {
				continue
			}
			pos = append(pos, a)
		}
		if hasExplicitPattern {
			paths = append(paths, pos...)
		} else if len(pos) > 1 {
			paths = append(paths, pos[1:]...)
		}
	case "sed", "awk":
		hasScriptFlag := false
		var pos []string
		afterDD := false
		for i := 0; i < len(args); i++ {
			a := args[i]
			if !afterDD && a == "--" {
				afterDD = true
				continue
			}
			if !afterDD && (a == "-e" || a == "-f" || a == "-F" || a == "-v" || a == "-i") {
				if a == "-e" || a == "-f" {
					hasScriptFlag = true
				}
				if a != "-i" {
					i++
				}
				continue
			}
			if !afterDD && strings.HasPrefix(a, "-") {
				continue
			}
			pos = append(pos, a)
		}
		if hasScriptFlag {
			paths = append(paths, pos...)
		} else if len(pos) > 1 {
			paths = append(paths, pos[1:]...)
		}
	case "find":
		for _, a := range args {
			if strings.HasPrefix(a, "-") || a == "(" || a == "!" {
				break
			}
			paths = append(paths, a)
		}
	case "head", "tail", "cut", "sort":
		paths = append(paths, extractSimpleFileArgs(bin, args)...)
	default:
		paths = append(paths, nonFlagArgs(args)...)
	}
	return paths
}

// isMemoryOrInstructionPath identifies Router memory files (memory/...) and
// agent instruction files (ROUTER.md, CLAUDE.md, AGENTS.md, GEMINI.md) inside
// routerDir (or relative to it), while keeping sibling-repo memory/ paths as
// real live checks.
func isMemoryOrInstructionPath(raw, routerDir string) bool {
	p := strings.TrimSpace(raw)
	p = strings.Trim(p, "\"'`(),:")
	if p == "" {
		return false
	}
	p = strings.ReplaceAll(p, "\\", "/")
	if idx := strings.IndexByte(p, '#'); idx > 0 {
		p = p[:idx]
	}
	if idx := strings.LastIndexByte(p, ':'); idx > 1 {
		if suffix := p[idx+1:]; suffix != "" && allDigitsOrDash(suffix) {
			p = p[:idx]
		}
	}
	p = strings.TrimSuffix(p, "/")
	if p == "" {
		return false
	}
	cleanOS := filepath.Clean(filepath.FromSlash(p))
	if filepath.IsAbs(cleanOS) && strings.TrimSpace(routerDir) != "" {
		rel, err := filepath.Rel(filepath.Clean(routerDir), cleanOS)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return false
		}
		p = filepath.ToSlash(rel)
	} else {
		p = path.Clean(p)
		if p == ".." || strings.HasPrefix(p, "../") {
			return false
		}
	}
	base := strings.ToLower(path.Base(p))
	switch base {
	case "router.md", "claude.md", "agents.md", "gemini.md":
		return true
	}
	low := strings.ToLower(p)
	return low == "memory" || strings.HasPrefix(low, "memory/")
}

func allDigitsOrDash(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || c == '-' || c == ',') {
			return false
		}
	}
	return true
}

func allMemoryOrInstructionPaths(paths []string, routerDir string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, p := range paths {
		if !isMemoryOrInstructionPath(p, routerDir) {
			return false
		}
	}
	return true
}

func extractToolFilePaths(m *Message, kind string) []string {
	if m == nil {
		return nil
	}
	var paths []string
	addPath := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" {
			paths = append(paths, p)
		}
	}
	if kind == "search" {
		if d := strings.TrimSpace(m.Detail); d != "" {
			if strings.HasPrefix(d, "{") {
				var obj map[string]any
				if json.Unmarshal([]byte(d), &obj) == nil {
					if p := argString(obj, "path", "dir", "SearchPath", "SearchDirectory", "TargetDir", "directory", "cwd"); p != "" {
						addPath(p)
					}
				}
			} else {
				for _, line := range strings.Split(d, "\n") {
					low := strings.ToLower(strings.TrimSpace(line))
					for _, pfx := range []string{"in ", "path:", "dir:"} {
						if strings.HasPrefix(low, pfx) {
							addPath(strings.TrimSpace(line[len(pfx):]))
						}
					}
				}
			}
		}
		if len(paths) == 0 {
			if inp := strings.TrimSpace(m.Input); inp != "" && (strings.Contains(inp, "/") || strings.Contains(inp, "\\") || strings.HasSuffix(strings.ToLower(inp), ".md")) {
				addPath(inp)
			}
		}
		return paths
	}
	inp := strings.TrimSpace(firstNonEmpty(m.Input, m.Summary))
	if inp != "" {
		if strings.Contains(inp, ", ") {
			for _, part := range strings.Split(inp, ", ") {
				addPath(part)
			}
		} else {
			addPath(inp)
		}
	}
	if len(paths) == 0 && strings.TrimSpace(m.Detail) != "" && strings.HasPrefix(strings.TrimSpace(m.Detail), "{") {
		var obj map[string]any
		if json.Unmarshal([]byte(m.Detail), &obj) == nil {
			if p := argString(obj, "file_path", "path", "Path", "AbsolutePath", "TargetFile"); p != "" {
				addPath(p)
			}
		}
	}
	return paths
}

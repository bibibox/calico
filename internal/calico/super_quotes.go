package calico

import (
	"encoding/json"
	"strings"
	"time"
)

// quoteLine is a Quote as one line: "你：首页加一个暗色模式…".
func (q *Quote) line() string {
	t := strings.Join(strings.Fields(q.Text), " ")
	if t == "" {
		return q.Who
	}
	if q.Who == "" {
		return clip(t, 60)
	}
	return q.Who + "：" + clip(t, 60)
}

// isVisibleTimelineEvent reports event rows a quote may point at. A quote of
// a hidden one, a worker's report too, goes to the message that asked for it.
func isVisibleTimelineEvent(e *Entry) bool {
	return e != nil && e.ID != "" && e.Role == "event" && !hiddenOnMainTimeline(e)
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return s, false
}

// workerTriggerEntryLocked prefers the explicitly linked timeline row. For
// hidden events it can use a visible anchor from the same worker incarnation.
func (sp *Super) workerTriggerEntryLocked(t *Trigger, name string) (string, *Entry) {
	id := t.Meta[triggerMetaWorkerID]
	var linked *Entry
	if t.Entry != "" {
		linked = sp.findEntryLocked(t.Entry)
		if linked != nil && id != "" && linked.WorkerID != id {
			linked = nil
		}
		if isVisibleTimelineEvent(linked) {
			return linked.ID, linked
		}
	}
	if len(t.Meta) > 0 && t.Meta[triggerMetaKind] == workerTriggerReport {
		return "", linked
	}
	if name == "" || (sp.st.Workers[name] != nil && sp.workerForIdentityLocked(name, id, t.At) == nil) {
		return "", linked
	}

	if len(t.Meta) == 0 {
		kind, _ := legacyWorkerTriggerDetails(t, name)
		if kind == workerTriggerReport {
			return "", linked
		}
		if kind == workerTriggerStartFailure {
			if e := sp.legacyStartFailureEntryLocked(t, name); e != nil {
				return e.ID, e
			}
		}
	}
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if !isVisibleTimelineEvent(e) || e.Ref != name || e.WorkerID != id || !workerEventOnThread(t, e) {
			continue
		}
		if id == "" && !t.At.IsZero() && e.At.After(t.At.Add(2*time.Second)) {
			continue
		}
		if linked == nil {
			linked = e
		}
		return e.ID, linked
	}
	return "", linked
}

func workerEventOnThread(t *Trigger, e *Entry) bool {
	return t.Thread == "" || e.Thread == "" || t.Thread == e.Thread
}

// Older start failures could be written without an entry link.
func (sp *Super) legacyStartFailureEntryLocked(t *Trigger, name string) *Entry {
	var best *Entry
	bestDiff := 10 * time.Second
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if !isVisibleTimelineEvent(e) || e.Ref != name || e.WorkerID != "" || e.Tone != "error" || !workerEventOnThread(t, e) {
			continue
		}
		if t.At.IsZero() || e.At.IsZero() {
			return e
		}
		if diff := e.At.Sub(t.At).Abs(); diff <= bestDiff {
			best, bestDiff = e, diff
		}
	}
	return best
}

func cleanWorkerEventText(text, name string) string {
	s := strings.TrimSpace(text)
	if name == "" {
		return s
	}
	for _, p := range []string{name + " 回报：", name + " 的 ", name + " "} {
		if strings.HasPrefix(s, p) {
			return strings.TrimSpace(strings.TrimPrefix(s, p))
		}
	}
	return s
}

func workerQuoteText(t *Trigger, linked *Entry, w *Worker, name string) string {
	if len(t.Meta) > 0 {
		return t.Meta[triggerMetaSummary]
	}
	if _, summary := legacyWorkerTriggerDetails(t, name); summary != "" {
		return clip(summary, 600)
	}
	if text := strings.TrimSpace(t.Text); text != "" {
		if isWorkerInitialBrief(t) && w != nil && strings.TrimSpace(w.Task) != "" {
			return clip(w.Task, 600)
		}
		return clip(text, 600)
	}
	if linked != nil && linked.Tone != "spawn" && strings.TrimSpace(linked.Text) != "" {
		return clip(cleanWorkerEventText(linked.Text, name), 600)
	}
	if w != nil {
		return clip(w.Task, 600)
	}
	return ""
}

func workerScreenQuote(label, body string) string {
	body = strings.TrimSpace(body)
	if body == "" || body == "(no output captured)" {
		return label
	}
	return label + "：" + body
}

// legacyWorkerTriggerDetails is only for rows stored before trigger metadata.
func legacyWorkerTriggerDetails(t *Trigger, name string) (kind, summary string) {
	raw := strings.TrimSpace(t.Text)
	if body, ok := cutPrefixFold(raw, "report from "+name+":"); ok {
		return workerTriggerReport, strings.TrimSpace(body)
	}
	if t.Source == "system" && t.From == "watchdog" {
		if body, ok := strings.CutPrefix(raw, "watchdog:"); ok {
			body, _, _ = strings.Cut(body, " Inspect with")
			body, _, _ = strings.Cut(body, " Check `")
			return workerTriggerWatchdog, strings.TrimSpace(body)
		}
	}
	body, ok := cutPrefixFold(raw, "worker "+name+" ")
	if !ok {
		return "", ""
	}
	switch {
	case strings.HasPrefix(body, "finished a turn."):
		_, last, _ := strings.Cut(body, "Last message:")
		if last = strings.TrimSpace(last); last != "" && last != "(no output captured)" {
			return workerTriggerTurn, last
		}
		return workerTriggerTurn, "完成了一轮"
	case strings.HasPrefix(body, "is BLOCKED on a dialog"):
		_, screen, _ := strings.Cut(body, "Screen:\n")
		screen, _, _ = strings.Cut(screen, "\nIf the answer follows")
		return workerTriggerBlocked, workerScreenQuote("等你确认", screen)
	case strings.HasPrefix(body, "failed to start"):
		_, detail, _ := strings.Cut(body, ":")
		return workerTriggerStartFailure, workerScreenQuote("启动失败", detail)
	case strings.HasPrefix(body, "stopped on an error"):
		_, detail, ok := strings.Cut(body, ":")
		if !ok {
			return workerTriggerError, raw
		}
		detail, _, _ = strings.Cut(detail, "\nLast message before it:")
		detail, _, _ = strings.Cut(detail, "\nLast:\n")
		return workerTriggerError, workerScreenQuote("出错了", detail)
	case strings.HasPrefix(body, "failed:"):
		body, _, _ = strings.Cut(body, "\nFix the cause")
		return workerTriggerError, body
	case strings.HasPrefix(body, "stopped on "), strings.HasPrefix(body, "did not "), strings.HasPrefix(body, "settled with "):
		return workerTriggerError, raw
	case strings.HasPrefix(body, "exited"):
		return workerTriggerExited, "已退出"
	case strings.HasPrefix(body, "is back"):
		return workerTriggerRestored, "回来了（herdr 恢复了它的窗格）"
	}
	return "", ""
}

// routerHasDeliveryHistoryLocked reports whether this Super has actually run
// a live router session or delivered a turn via deliverWithLive (distinguishing
// production/integration turns from direct unit tests that ingest a trigger and
// call Reply immediately without ever running the router loop).
func (sp *Super) routerHasDeliveryHistoryLocked() bool {
	if sp == nil || sp.st == nil {
		return false
	}
	return sp.routerWasAlive || !sp.routerAskedAt.IsZero()
}

func peerRefPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "peer:") {
		return ""
	}
	peerID, _, _ := strings.Cut(strings.TrimPrefix(s, "peer:"), ":")
	peerID = strings.TrimSpace(peerID)
	if peerID == "" {
		return ""
	}
	return "peer:" + peerID + ":"
}

// isPureCurrentTurnPeerTriggerLocked reports whether t belongs to the Router's
// current active turn (routerTurnTriggers / in-flight routerDelivering) and
// every actionable trigger in that turn comes from the same peer (peerPrefix).
// Mixed turns (human chat, worker events, timers, or a different peer) return
// false so explicit --re binding cannot cross-wire unrelated triggers onto an
// existing non-peer topic.
func (sp *Super) isPureCurrentTurnPeerTriggerLocked(t *Trigger, peerPrefix string) bool {
	if sp == nil || sp.st == nil || t == nil || t.ID == "" || peerPrefix == "" {
		return false
	}
	if len(sp.routerTurnTriggers) == 0 && len(sp.routerDelivering) == 0 {
		return false
	}
	foundTarget := false
	checkTrigger := func(tid string) bool {
		tr := sp.findTriggerLocked(tid)
		if tr == nil {
			return false
		}
		if tr.Status == "ignored" || tr.Source == "router" {
			return true
		}
		if len(tr.Targets) > 0 && !contains(tr.Targets, routerName) {
			return true
		}
		if tr.Source == "system" && tr.From == "calico" {
			return true
		}
		if !strings.HasPrefix(tr.Source, "peer:") {
			return false
		}
		trPrefix := peerRefPrefix(tr.Thread)
		if trPrefix == "" {
			trPrefix = peerRefPrefix(tr.Source)
		}
		if trPrefix != peerPrefix {
			return false
		}
		if tr.ID == t.ID {
			foundTarget = true
		}
		return true
	}
	for _, tid := range sp.routerTurnTriggers {
		if !checkTrigger(tid) {
			return false
		}
	}
	for tid, delivering := range sp.routerDelivering {
		if !delivering || contains(sp.routerTurnTriggers, tid) {
			continue
		}
		if !checkTrigger(tid) {
			return false
		}
	}
	return foundTarget
}

// peerTriggerConflictsWithTopicLocked reports whether a peer:* trigger is being
// attached to an explicit --topic that already exists in chat:main for
// unrelated non-peer (or different-peer) entries. Brand-new topic titles,
// topics already linked to the same peer (<peer_id>, across topic_id sessions),
// and existing non-peer topics bound during an active pure same-peer turn
// (when no different peer owns the topic) are allowed.
func (sp *Super) peerTriggerConflictsWithTopicLocked(t *Trigger, tp string) bool {
	if sp == nil || sp.st == nil || t == nil || !strings.HasPrefix(t.Source, "peer:") {
		return false
	}
	tpKey := normalizeTopicKey(tp)
	if tpKey == "" {
		return false
	}
	if tKey := normalizeTopicKey(t.Topic); tKey != "" {
		return tKey != tpKey
	}
	peerThread := strings.TrimSpace(t.Thread)
	peerPrefix := peerRefPrefix(peerThread)
	if peerPrefix == "" {
		peerPrefix = peerRefPrefix(t.Source)
	}
	peerEntryID := strings.TrimSpace(t.Entry)
	matchesPeer := func(ref string) bool {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return false
		}
		if peerThread != "" && ref == peerThread {
			return true
		}
		return peerPrefix != "" && strings.HasPrefix(ref, peerPrefix)
	}
	hasExisting := false
	hasMatch := false
	hasOtherPeer := false
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e == nil || normalizeThreadID(e.Thread) != mainThread {
			continue
		}
		if normalizeTopicKey(e.Topic) != tpKey {
			continue
		}
		hasExisting = true
		if (peerEntryID != "" && (e.ID == peerEntryID || (e.Re != nil && e.Re.Entry == peerEntryID))) ||
			matchesPeer(e.Ref) {
			hasMatch = true
			continue
		}
		if otherPrefix := peerRefPrefix(e.Ref); otherPrefix != "" && otherPrefix != peerPrefix {
			hasOtherPeer = true
		} else if e.Re != nil && e.Re.Entry != "" {
			if refE := sp.findEntryLocked(e.Re.Entry); refE != nil {
				if otherPrefix := peerRefPrefix(refE.Ref); otherPrefix != "" && otherPrefix != peerPrefix {
					hasOtherPeer = true
				}
			}
		}
	}
	for _, w := range sp.st.Workers {
		if w == nil || normalizeTopicKey(w.Topic) != tpKey {
			continue
		}
		hasExisting = true
		if matchesPeer(w.Thread) {
			hasMatch = true
			continue
		}
		if otherPrefix := peerRefPrefix(w.Thread); otherPrefix != "" && otherPrefix != peerPrefix {
			hasOtherPeer = true
		}
	}
	if !hasExisting || hasMatch {
		return false
	}
	if hasOtherPeer {
		return true
	}
	return !sp.isPureCurrentTurnPeerTriggerLocked(t, peerPrefix)
}

// resolveReplyQuoteLocked validates and resolves --re for ReplyWithTopic.
// Guards against guessed/hallucinated trigger IDs (undelivered queued triggers
// sitting in the inbox, ignored triggers, or peer:* triggers conflicting with
// an unrelated existing --topic) so neither e.Re nor downstream metadata (Ref,
// origin chain, topic, Feishu routing) is polluted.
func (sp *Super) resolveReplyQuoteLocked(reID, tp string) (*Quote, string, string) {
	raw := strings.TrimSpace(reID)
	id := strings.TrimPrefix(raw, "#")
	if id == "" {
		return nil, "", ""
	}
	if sp.findEntryLocked(id) != nil {
		q, warn := sp.derefReplyQuoteLocked(id, raw)
		return q, raw, warn
	}
	t := sp.findTriggerLocked(id)
	if t == nil {
		return nil, "", "--re " + raw + " is not an event or message I know; the reply went out without it"
	}
	if t.Status == "ignored" {
		return nil, "", "--re " + raw + " was ignored and never delivered; the reply went out without it"
	}
	if t.Status == "queued" && !sp.routerDelivering[t.ID] && sp.routerHasDeliveryHistoryLocked() {
		return nil, "", "--re " + raw + " is still queued and has not been delivered yet; the reply went out without it"
	}
	if strings.HasPrefix(t.Source, "peer:") && sp.peerTriggerConflictsWithTopicLocked(t, tp) {
		return nil, "", "--re " + raw + " belongs to peer thread " + t.Thread + " which conflicts with existing --topic " + strconvQuote(tp) + "; the reply went out without it"
	}
	q, warn := sp.derefReplyQuoteLocked(id, raw)
	if q == nil && warn == "" {
		return nil, "", "--re " + raw + " is not an event or message I know; the reply went out without it"
	}
	return q, raw, warn
}

func workerTriggerSemanticallyHidden(t *Trigger, name string) bool {
	if t == nil || t.Source != "worker" || name == "" {
		return false
	}
	kind := t.Meta[triggerMetaKind]
	if len(t.Meta) == 0 {
		kind, _ = legacyWorkerTriggerDetails(t, name)
	}
	switch kind {
	case workerTriggerReport, workerTriggerTurn, workerTriggerBlocked, workerTriggerError, workerTriggerExited, workerTriggerRestored, workerTriggerHibernated:
		return true
	}
	return false
}

// hiddenWorkerEventNameLocked identifies worker chatter behind either an
// entry ID or a trigger ID. New triggers carry their own event kind.
func (sp *Super) hiddenWorkerEventNameLocked(id string) string {
	id = strings.TrimPrefix(strings.TrimSpace(id), "#")
	if id == "" {
		return ""
	}
	hiddenEventName := func(e *Entry) string {
		if e == nil || e.Role != "event" || isVisibleTimelineEvent(e) {
			return ""
		}
		ref := strings.TrimSpace(e.Ref)
		if !isWorkerEntryRef(ref) {
			return ""
		}
		return ref
	}
	if e := sp.findEntryLocked(id); e != nil {
		return hiddenEventName(e)
	}
	t := sp.findTriggerLocked(id)
	if t == nil || t.Source != "worker" {
		return ""
	}
	name := workerTriggerName(t)
	if name == "" {
		return ""
	}
	if len(t.Meta) > 0 {
		if workerTriggerSemanticallyHidden(t, name) {
			return name
		}
		return ""
	}
	if t.Entry != "" {
		if hiddenEventName(sp.findEntryLocked(t.Entry)) != "" {
			return name
		}
		return ""
	}
	// Pure chatter/error/exit triggers are identified by their semantics. Do not
	// rely on workerTriggerEntryLocked here: when the worker also has a visible
	// spawn row, it returns that row and would hide the fact that this trigger
	// actually stands for an invisible timeline event.
	if workerTriggerSemanticallyHidden(t, name) {
		return name
	}
	// Other legacy triggers carry no entry link: treat them as hidden only when
	// no visible timeline row anchors them AND the worker does have an invisible
	// event row to dereference from. A bare trigger with no event rows at all
	// keeps its own worker quote.
	if eid, _ := sp.workerTriggerEntryLocked(t, name); eid == "" {
		for i := len(sp.st.Entries) - 1; i >= 0; i-- {
			e := sp.st.Entries[i]
			if e == nil || e.Role != "event" || e.Ref != name || isVisibleTimelineEvent(e) {
				continue
			}
			if t.Thread == "" || e.Thread == "" || e.Thread == t.Thread {
				return name
			}
		}
	}
	return ""
}

// A reference with an ID must match exactly. Rows predating IDs still use
// their names, with the creation and origin timestamps as a best-effort guard.
func workerMatchesEvent(w *Worker, id string, at time.Time, entry func(string) *Entry) bool {
	return workerIDMatches(w, id) && (id != "" || !workerStartedAfterEvent(w, at, entry))
}

func workerIDMatches(w *Worker, id string) bool {
	return w != nil && (id == "" || w.ID == id)
}

func workerStartedAfterEvent(w *Worker, eventAt time.Time, entry func(string) *Entry) bool {
	if eventAt.IsZero() {
		return false
	}
	if !w.CreatedAt.IsZero() && eventAt.Before(w.CreatedAt) {
		return true
	}
	if entry != nil && w.OriginEntry != "" {
		if origin := entry(w.OriginEntry); origin != nil && eventAt.Before(origin.At) {
			return true
		}
	}
	return false
}

func (sp *Super) workerForEventLocked(name string, at time.Time) *Worker {
	return sp.workerForIdentityLocked(name, "", at)
}

func (sp *Super) workerForIdentityLocked(name, id string, at time.Time) *Worker {
	if sp == nil || sp.st == nil {
		return nil
	}
	w := sp.st.Workers[strings.TrimSpace(name)]
	if workerMatchesEvent(w, id, at, sp.findEntryLocked) {
		return w
	}
	return nil
}

func workerTriggerName(t *Trigger) string {
	if t.Source == "worker" {
		return orStr(strings.TrimSpace(t.Ref), strings.TrimSpace(t.From))
	}
	return strings.TrimSpace(t.Ref)
}

func (sp *Super) workerForTriggerLocked(t *Trigger) *Worker {
	return sp.workerForIdentityLocked(workerTriggerName(t), t.Meta[triggerMetaWorkerID], t.At)
}

func (sp *Super) workerTopicForTriggerLocked(t *Trigger) string {
	if t.Source == "worker" || (t.Source == "system" && t.From == "watchdog") {
		if w := sp.workerForTriggerLocked(t); w != nil {
			return sp.workerTopicLocked(w.Name)
		}
	}
	return ""
}

func (sp *Super) workerForQuoteLocked(q *Quote, replyAt time.Time) *Worker {
	return sp.workerForIdentityLocked(q.Worker, q.WorkerID, quotedWorkerEventAt(q, replyAt, sp.findEntryLocked))
}

// A linked worker event supplies its own timestamp. Older worker-only quotes
// can only use the containing reply's time as an upper bound.
func quotedWorkerEventAt(q *Quote, replyAt time.Time, entry func(string) *Entry) time.Time {
	if q.WorkerID == "" && q.Entry != "" && entry != nil {
		if e := entry(q.Entry); e != nil && e.Role == "event" && e.Ref == q.Worker {
			return e.At
		}
	}
	return replyAt
}

// humanOriginQuoteForWorkerLocked also reports whether the origin chain
// could be attributed to the recorded workers.
func (sp *Super) humanOriginQuoteForWorkerLocked(w *Worker) (*Quote, bool) {
	if w == nil {
		return nil, false
	}
	seen := map[string]bool{}
	id := strings.TrimSpace(w.OriginEntry)
	for depth := 0; id != "" && depth < 6 && !seen[id]; depth++ {
		seen[id] = true
		e := sp.findEntryLocked(id)
		if e == nil {
			break
		}
		switch e.Role {
		case "user":
			return sp.quoteLocked(e.ID), true
		case "calico":
			if e.Pick != nil && (e.Pick.State == "picked" || e.Pick.State == "custom") && e.Pick.Text != "" {
				return &Quote{Entry: e.ID, Who: "你选择了", Text: "「" + e.Pick.Text + "」"}, true
			}
			if e.Re != nil {
				id = strings.TrimSpace(e.Re.Entry)
				continue
			}
		case "event":
			if isWorkerEntryRef(e.Ref) {
				parent := sp.workerForIdentityLocked(e.Ref, e.WorkerID, e.At)
				if parent == nil {
					return nil, false
				}
				id = strings.TrimSpace(parent.OriginEntry)
				continue
			}
		}
		break
	}
	return nil, true
}

// replyTurnOriginLocked keeps stale worker events out of implicit reply
// origin selection, including mixed turns that would bind a reply to them.
func (sp *Super) replyTurnOriginLocked(thread, topic string) string {
	for _, id := range sp.routerTurnTriggers {
		t := sp.findTriggerLocked(id)
		if t == nil || t.Status == "ignored" || normalizeThreadID(t.Thread) != normalizeThreadID(thread) {
			continue
		}
		if t.Source == "worker" && t.Meta[triggerMetaWorkerID] != "" &&
			(len(t.Targets) == 0 || contains(t.Targets, routerName)) && sp.workerForTriggerLocked(t) == nil {
			return ""
		}
	}
	return sp.captureDeliveredReplyOriginLocked(thread, topic)
}

// replyOriginChainLocked is used by outbound routing and topic backbinding.
// Resolve worker links against their recorded identity before following an origin.
func (sp *Super) replyOriginChainLocked(q *Quote, reID string, at time.Time) []string {
	var ids []string
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	var walkEntry func(string, int)
	var walkQuote func(*Quote, time.Time, int)
	walkWorker := func(w *Worker, depth int) {
		if w != nil {
			add(strings.TrimSpace(w.OriginEntry))
			walkEntry(w.OriginEntry, depth)
		}
	}
	walkEntry = func(id string, depth int) {
		id = strings.TrimSpace(id)
		if id == "" || depth > 6 {
			return
		}
		e := sp.findEntryLocked(id)
		if e == nil {
			return
		}
		switch e.Role {
		case "event":
			if isWorkerEntryRef(e.Ref) {
				walkWorker(sp.workerForIdentityLocked(e.Ref, e.WorkerID, e.At), depth+1)
			}
		case "calico":
			walkQuote(e.Re, e.At, depth+1)
		}
	}
	walkQuote = func(q *Quote, at time.Time, depth int) {
		if q == nil || depth > 6 {
			return
		}
		add(strings.TrimSpace(q.Entry))
		if q.Worker != "" {
			walkWorker(sp.workerForQuoteLocked(q, at), depth+1)
		}
		walkEntry(q.Entry, depth+1)
	}
	walkQuote(q, at, 0)
	if id := strings.TrimPrefix(strings.TrimSpace(reID), "#"); id != "" {
		if t := sp.findTriggerLocked(id); t != nil {
			switch t.Source {
			case "chat":
				add(strings.TrimSpace(t.Ref))
				walkEntry(t.Ref, 1)
			case "worker":
				walkWorker(sp.workerForTriggerLocked(t), 1)
			}
		}
	}
	return ids
}

// derefReplyQuoteLocked resolves a reply's --re. When it points at a hidden
// worker event row, the quote is rewritten to the human message that originated
// that worker generation so the UI can anchor the reply under a visible bubble.
// When the worker name was reused by a newer generation or generation cannot be
// confirmed, it preserves a non-jumpable failure/event summary instead of
// cross-linking to the newer worker's origin. A same-generation worker with no
// human origin (timer/routine/webhook) yields no quote, or for its report one
// of the worker alone.
func (sp *Super) derefReplyQuoteLocked(id, raw string) (*Quote, string) {
	q := sp.quoteLocked(id)
	name := sp.hiddenWorkerEventNameLocked(id)
	if name == "" {
		return q, ""
	}
	var workerID, report string // report: its row
	var w *Worker
	isReport := false
	if e := sp.findEntryLocked(id); e != nil {
		workerID = e.WorkerID
		w = sp.workerForIdentityLocked(name, workerID, e.At)
		if isReport = entryKind(e) == entryKindWorkerReport; isReport {
			report = e.ID
		}
	} else if t := sp.findTriggerLocked(id); t != nil {
		workerID = t.Meta[triggerMetaWorkerID]
		w = sp.workerForTriggerLocked(t)
		kind := t.Meta[triggerMetaKind]
		if len(t.Meta) == 0 {
			kind, _ = legacyWorkerTriggerDetails(t, name)
		}
		if isReport = kind == workerTriggerReport; isReport {
			report = t.Entry
		}
	}
	hq, matched := sp.humanOriginQuoteForWorkerLocked(w)
	if hq != nil {
		// The worker stays on it: workers of several topics may share one
		// human message, and the reply belongs to this one's.
		if hq.Worker == "" && w != nil {
			hq.Worker = w.Name
		}
		if hq.WorkerID == "" {
			if w != nil && w.ID != "" {
				hq.WorkerID = w.ID
			} else if workerID != "" {
				hq.WorkerID = workerID
			}
		}
		hq.Report = report
		return hq, ""
	}
	if matched && isReport {
		rq := &Quote{Worker: w.Name, WorkerID: orStr(w.ID, workerID), Report: report, Who: w.Name}
		if q != nil {
			rq.Who, rq.Text = orStr(strings.TrimSpace(q.Who), w.Name), q.Text
		}
		return rq, ""
	}
	if !matched && q != nil && strings.TrimSpace(q.Text) != "" {
		return &Quote{WorkerID: workerID, Report: report, Who: orStr(strings.TrimSpace(q.Who), name), Text: q.Text}, ""
	}
	return nil, "--re " + raw + " points at a hidden worker event with no human original message; the reply went out without a quote"
}

// quoteLocked finds what a reply's --re points at: an event Calico was given
// (#t942), or an entry. Unknown ids give nil: the reply goes out anyway.
func (sp *Super) quoteLocked(id string) *Quote {
	id = strings.TrimPrefix(strings.TrimSpace(id), "#")
	if id == "" {
		return nil
	}
	entryQuote := func(eid string, allowAny bool) *Quote {
		e := sp.findEntryLocked(eid)
		if e == nil {
			return nil
		}
		if e.Role == "user" {
			sm := cleanSourceMeta(SourceMeta{Label: e.SourceLabel, URL: e.SourceURL, Handoff: e.SourceHandoff})
			return &Quote{
				Entry:         e.ID,
				Who:           "你",
				Text:          userEntryQuotePreview(e),
				SourceLabel:   sm.Label,
				SourceURL:     sm.URL,
				SourceHandoff: sm.Handoff,
			}
		}
		if !allowAny {
			return nil
		}
		if e.Role == "calico" {
			sm := cleanSourceMeta(SourceMeta{Label: e.SourceLabel, URL: e.SourceURL, Handoff: e.SourceHandoff})
			return &Quote{
				Entry:         e.ID,
				Who:           "Calico",
				Text:          clipQuoteRunes(e.Text, replyToQuoteClipRunes),
				SourceLabel:   sm.Label,
				SourceURL:     sm.URL,
				SourceHandoff: sm.Handoff,
			}
		}
		if e.Role == "event" {
			who, worker, text := "事件", "", strings.TrimSpace(e.Text)
			if isWorkerEntryRef(e.Ref) {
				who = e.Ref
				worker = e.Ref
				text = cleanWorkerEventText(e.Text, e.Ref)
			} else if e.Ref == routerName {
				who = e.Ref
				text = cleanWorkerEventText(e.Text, e.Ref)
			}
			targetID := ""
			if isVisibleTimelineEvent(e) {
				targetID = e.ID
			} else if worker != "" {
				t := &Trigger{Thread: e.Thread, At: e.At}
				if e.WorkerID != "" {
					t.Meta = map[string]string{triggerMetaWorkerID: e.WorkerID}
				}
				targetID, _ = sp.workerTriggerEntryLocked(t, worker)
			}
			if worker != "" && sp.workerForIdentityLocked(worker, e.WorkerID, e.At) == nil {
				worker = ""
			}
			return &Quote{Entry: targetID, Worker: worker, WorkerID: e.WorkerID, Who: who, Text: clip(text, 600)}
		}
		return nil
	}
	if q := entryQuote(id, true); q != nil {
		return q
	}
	t := sp.findTriggerLocked(id)
	if t == nil {
		return nil
	}
	switch t.Source {
	case "chat":
		if q := entryQuote(t.Ref, false); q != nil {
			return q
		}
		e := sp.findEntryLocked(t.Ref)
		// A task may finish after its originating message was deleted. Never
		// reconstruct that quote from the router's original trigger payload.
		if e == nil && isValidEntryID(t.Ref) {
			return nil
		}
		if e != nil && e.Role == "calico" && e.Pick != nil && e.Pick.State == "picked" && e.Pick.Text != "" {
			return &Quote{Entry: e.ID, Who: "你选择了", Text: "「" + e.Pick.Text + "」"}
		}
		return &Quote{Who: "你", Text: humanText(t.Text)}
	case "timer":
		return &Quote{Who: "定时", Text: t.Text}
	case "system":
		if len(timerIDsForTrigger(t)) > 0 || isDreamSkillsTrigger(t) {
			return &Quote{Who: "定时", Text: routineQuoteLabel(t.Ref)}
		}
	case "webhook:feishu":
		return formatFeishuFeedbackQuote(t)
	}
	if strings.HasPrefix(t.Source, "peer:") {
		return formatPeerTriggerQuote(t)
	}
	name := workerTriggerName(t)
	if name == "" {
		return nil
	}
	w := sp.workerForTriggerLocked(t)
	if w == nil && t.Source != "worker" && t.Meta[triggerMetaWorkerID] == "" {
		return nil
	}
	entryID, linked := sp.workerTriggerEntryLocked(t, name)
	text := workerQuoteText(t, linked, w, name)
	if text == "" {
		return nil
	}
	q := &Quote{Entry: entryID, Who: name, Text: text, WorkerID: t.Meta[triggerMetaWorkerID]}
	if w != nil {
		q.Worker = name
	}
	return q
}

// singleTurnWorkerLocked returns the unique worker name driving the Router's
// active delivered turn on thread when the turn contains only triggers from
// that single worker (ignoring silent system housekeeping). Mixed turns
// (human chat, multiple workers, timers, routines, webhooks, peers — including
// non-worker triggers mid-flight in routerDelivering) or topic conflicts return
// "" so replies never guess across parallel work.
func (sp *Super) singleTurnWorkerLocked(thread, replyTopic string) string {
	if sp == nil || sp.st == nil || len(sp.routerTurnTriggers) == 0 {
		return ""
	}
	wantThread := normalizeThreadID(thread)
	tp := cleanTopic(replyTopic)
	var uniqueWorker string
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
			return ""
		}
		if t.Source != "worker" && !(t.Source == "system" && t.From == "watchdog") {
			return ""
		}
		w := sp.workerForTriggerLocked(t)
		if w == nil {
			return ""
		}
		wName := w.Name
		if tp != "" {
			wTopic := cleanTopic(t.Topic)
			if wTopic == "" {
				wTopic = sp.workerTopicLocked(w.Name)
			}
			if topicsConflict(wTopic, tp) {
				return ""
			}
		}
		if uniqueWorker == "" {
			uniqueWorker = wName
		} else if uniqueWorker != wName {
			return ""
		}
	}
	if uniqueWorker == "" {
		return ""
	}
	for tid, delivering := range sp.routerDelivering {
		if !delivering || contains(sp.routerTurnTriggers, tid) {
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
			if t.Meta[triggerMetaWorkerID] != "" && sp.workerForTriggerLocked(t) == nil {
				return ""
			}
			continue
		}
		return ""
	}
	return uniqueWorker
}

// workerProvenanceQuoteLocked builds a provenance Quote for a background
// worker when --re was omitted: prefer tracing the worker's OriginEntry to its
// originating chat message; when no origin exists, fall back to a lightweight
// worker-label quote so UI/multi-end renderers show `topic · <worker label>`
// without ever inventing a fake link to an unrelated sibling message.
func (sp *Super) workerProvenanceQuoteLocked(workerName, replyTopic string, explicit bool) (*Quote, string) {
	name := strings.TrimSpace(workerName)
	if name == "" || sp == nil || sp.st == nil {
		return nil, ""
	}
	w := sp.lookupWorkerLocked(name)
	if w == nil {
		if explicit {
			return nil, "--worker " + name + " is not a worker I know; the reply went out without it"
		}
		return nil, ""
	}
	tp := cleanTopic(replyTopic)
	wTopic := cleanTopic(w.Topic)
	if !explicit && tp != "" && topicsConflict(sp.workerTopicLocked(name), tp) {
		return nil, ""
	}
	hq, _ := sp.humanOriginQuoteForWorkerLocked(w)
	if hq == nil {
		if origID := strings.TrimSpace(w.OriginEntry); origID != "" {
			if orig := sp.findEntryLocked(origID); orig != nil && orig.Role == "calico" {
				hq = sp.quoteLocked(orig.ID)
			}
		}
	}
	if hq != nil {
		if !explicit && tp != "" && hq.Entry != "" && wTopic == "" {
			if orig := sp.findEntryLocked(hq.Entry); orig != nil {
				if topicsConflict(sp.effectiveEntryTopicDisplayLocked(orig), tp) ||
					(isExternalEntry(orig) && sp.topicConflictsWithExternalEntryLocked(tp, orig)) {
					return nil, ""
				}
			}
		}
		if hq.Worker == "" {
			hq.Worker = w.Name
		}
		if hq.WorkerID == "" && w.ID != "" {
			hq.WorkerID = w.ID
		}
		return hq, ""
	}
	lbl := cleanWorkerLabel(w.Label)
	if lbl == "" {
		lbl = w.Name
	}
	return &Quote{Worker: w.Name, WorkerID: w.ID, Who: lbl}, ""
}

// autoExternalSourceQuoteLocked implements a conservative fallback for unquoted
// Calico replies (`calico reply` without --re) in chat:main. When the router
// omits --re while answering an external inbound message carrying a valid
// source_url, this inherits its quote so the UI Copy & open button resolves.
//
// Guardrails against false attachment:
//   - Only inspects chat:main (caller guarantees empty reID and own src.URL).
//   - Stops at the very latest human (`role == "user"`) entry in chat:main; if
//     that entry is in-place or lacks a valid source_url, returns nil (never
//     skips past a newer non-external human message to an older external one).
//   - Enforces autoSourceReMaxAge so stale external messages are never linked.
//   - Hard prerequisite 1: latestUser's chat trigger (or a silent option pick
//     trigger linked to latestUser) MUST actually be delivered into the current
//     sp.routerTurnTriggers batch; freshly queued / undelivered external
//     messages are never stolen by an in-flight earlier turn.
//   - Hard prerequisite 2: rejects when sp.routerTurnTriggers contains only
//     non-human triggers or any conflicting trigger in the same batch (timer,
//     routine, webhook, peer, unrelated chat, or unrelated worker/watchdog),
//     when an unrelated silent option pick or delivered trigger supersedes
//     latestUser, or when replyTopic points to an unrelated existing topic.
func (sp *Super) autoExternalSourceQuoteLocked(now time.Time, replyTopic string) *Quote {
	if len(sp.routerTurnTriggers) == 0 {
		return nil
	}
	var latestUser *Entry
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e == nil || normalizeThreadID(e.Thread) != mainThread {
			continue
		}
		if e.Role == "user" {
			latestUser = e
			break
		}
	}
	if latestUser == nil || latestUser.ID == "" || latestUser.InPlace {
		return nil
	}
	sm := cleanSourceMeta(SourceMeta{
		Label:   latestUser.SourceLabel,
		URL:     latestUser.SourceURL,
		Handoff: latestUser.SourceHandoff,
	})
	if sm.URL == "" {
		return nil
	}
	if !now.IsZero() && !latestUser.At.IsZero() && now.Sub(latestUser.At) > autoSourceReMaxAge {
		return nil
	}

	isLinkedToLatestUser := func(entryID string) bool {
		return sp.isLinkedToEntryLocked(entryID, latestUser.ID)
	}

	// Guard against a silent --opt pick on an unrelated earlier card after latestUser.
	if !latestUser.At.IsZero() {
		for i := len(sp.st.Entries) - 1; i >= 0; i-- {
			e := sp.st.Entries[i]
			if e == nil || e.Role != "calico" || normalizeThreadID(e.Thread) != mainThread {
				continue
			}
			if e.Pick == nil || (e.Pick.State != "picked" && e.Pick.State != "custom") {
				continue
			}
			if !e.Pick.At.IsZero() && e.Pick.At.After(latestUser.At) && !isLinkedToLatestUser(e.ID) {
				return nil
			}
		}
	}

	// Locate latestUser's chat trigger in sp.st.Triggers.
	uTrigIdx := -1
	var uTrig *Trigger
	for i := len(sp.st.Triggers) - 1; i >= 0; i-- {
		t := sp.st.Triggers[i]
		if t == nil || t.Source != "chat" {
			continue
		}
		ref := strings.TrimSpace(t.Ref)
		if ref == "" {
			ref = strings.TrimSpace(t.Entry)
		}
		if ref == latestUser.ID {
			uTrigIdx = i
			uTrig = t
			break
		}
	}

	findTriggerIdx := func(tid string) (*Trigger, int) {
		for i := len(sp.st.Triggers) - 1; i >= 0; i-- {
			if t := sp.st.Triggers[i]; t != nil && t.ID == tid {
				return t, i
			}
		}
		return sp.findTriggerLocked(tid), -1
	}

	isWorkerTimer := func(timerID string) bool {
		if timerID == "" {
			return false
		}
		for _, tm := range sp.st.Timers {
			if tm != nil && tm.ID == timerID {
				return tm.Target != "" && tm.Target != routerName
			}
		}
		return false
	}

	isWorkerTriggerRelated := func(t *Trigger, trigIdx int) bool {
		if t == nil {
			return false
		}
		w := sp.workerForTriggerLocked(t)
		if w == nil || w.CreatedAt.IsZero() || (!latestUser.At.IsZero() && w.CreatedAt.Before(latestUser.At)) {
			return false
		}
		// A worker spawned for latestUser cannot emit a trigger before latestUser's trigger.
		if uTrigIdx >= 0 && trigIdx >= 0 && trigIdx <= uTrigIdx {
			return false
		}
		if uTrig != nil && (uTrigIdx < 0 || trigIdx < 0) {
			if idNum(t.ID) > 0 && idNum(uTrig.ID) > 0 && idNum(t.ID) <= idNum(uTrig.ID) {
				return false
			}
		}
		if w.OriginEntry != "" {
			if !isLinkedToLatestUser(w.OriginEntry) {
				return false
			}
		} else {
			if w.CreatedBy != "" && !isRouterCreatedBy(w.CreatedBy) {
				return false
			}
			if wtp := cleanTopic(w.Topic); wtp != "" {
				if cleanTopic(latestUser.Topic) == "" || topicsConflict(wtp, latestUser.Topic) {
					return false
				}
			}
		}
		if wtp := cleanTopic(w.Topic); wtp != "" {
			if topicsConflict(wtp, latestUser.Topic) || topicsConflict(wtp, replyTopic) {
				return false
			}
		}
		return true
	}

	// Hard prerequisite 1 + batch conflict guard: latestUser's chat trigger (or
	// a silent pick trigger linked to latestUser) must actually be delivered in
	// sp.routerTurnTriggers, and the same delivered turn batch must not contain
	// any conflicting trigger (regardless of whether it arrived before or after
	// latestUser).
	deliveredLatestUserChat := false
	for _, tid := range sp.routerTurnTriggers {
		t, trigIdx := findTriggerIdx(tid)
		if t == nil || t.Status == "ignored" {
			continue
		}
		if t.Source == "router" {
			continue
		}
		if len(t.Targets) > 0 && !contains(t.Targets, routerName) {
			continue
		}
		switch {
		case t.Source == "chat":
			if normalizeThreadID(t.Thread) != mainThread {
				return nil
			}
			ref := strings.TrimSpace(t.Ref)
			if ref == "" {
				ref = strings.TrimSpace(t.Entry)
			}
			if isLinkedToLatestUser(ref) {
				deliveredLatestUserChat = true
			} else {
				return nil
			}
		case t.Source == "system":
			if strings.HasPrefix(t.From, "routine:") {
				return nil
			}
			if t.From == "watchdog" && !isWorkerTriggerRelated(t, trigIdx) {
				return nil
			}
		case t.Source == "timer":
			if !isWorkerTimer(t.Ref) {
				return nil
			}
		case strings.HasPrefix(t.Source, "webhook:") || strings.HasPrefix(t.Source, "peer:"):
			return nil
		case t.Source == "worker":
			if !isWorkerTriggerRelated(t, trigIdx) {
				return nil
			}
		default:
			return nil
		}
	}
	if !deliveredLatestUserChat {
		return nil
	}

	// Guard against conflicting router triggers arriving after latestUser.
	for i := len(sp.st.Triggers) - 1; i >= 0; i-- {
		if uTrigIdx >= 0 && i <= uTrigIdx {
			break
		}
		t := sp.st.Triggers[i]
		if t == nil || t.Status == "ignored" {
			continue
		}
		if uTrigIdx < 0 {
			if latestUser.At.IsZero() || t.At.IsZero() || !t.At.After(latestUser.At) {
				continue
			}
		}
		// Skip triggers directed exclusively at workers (never delivered to router).
		if t.Source == "router" {
			continue
		}
		if len(t.Targets) > 0 && !contains(t.Targets, routerName) {
			continue
		}
		switch {
		case t.Source == "chat":
			// A newer chat trigger (even while still queued, e.g. a silent pick)
			// for an unrelated entry supersedes latestUser.
			ref := strings.TrimSpace(t.Ref)
			if ref == "" {
				ref = strings.TrimSpace(t.Entry)
			}
			if !isLinkedToLatestUser(ref) {
				return nil
			}
		case t.Source == "system":
			// Ignore silent ROUTER.md reload and worker spawn briefs; block
			// delivered scheduled routine briefings and unrelated watchdog alerts.
			if strings.HasPrefix(t.From, "routine:") && t.Status == "delivered" {
				return nil
			}
			if t.From == "watchdog" && t.Status == "delivered" && !isWorkerTriggerRelated(t, i) {
				return nil
			}
		case t.Source == "timer":
			if t.Status == "delivered" && !isWorkerTimer(t.Ref) {
				return nil
			}
		case strings.HasPrefix(t.Source, "webhook:") || strings.HasPrefix(t.Source, "peer:"):
			if t.Status == "delivered" {
				return nil
			}
		case t.Source == "worker":
			if t.Status == "delivered" && !isWorkerTriggerRelated(t, i) {
				return nil
			}
		}
	}

	// Hard prerequisite 2 (topic guard): refuse to attach an external message
	// when the reply explicitly targets an unrelated existing topic.
	if tp := cleanTopic(replyTopic); tp != "" && sp.topicConflictsWithExternalEntryLocked(tp, latestUser) {
		return nil
	}

	return &Quote{
		Entry:         latestUser.ID,
		Who:           "你",
		Text:          userEntryQuotePreview(latestUser),
		SourceLabel:   sm.Label,
		SourceURL:     sm.URL,
		SourceHandoff: sm.Handoff,
	}
}

const (
	// replyToQuoteClipRunes bounds the quoted earlier message text attached to a
	// reply-to prompt (in runes, not bytes) so multi-turn CJK/English discussions
	// retain enough context.
	replyToQuoteClipRunes = 800
	// silentPickTargetClipRunes bounds the referenced Calico card text (in runes)
	// in a silent option-pick trigger envelope.
	silentPickTargetClipRunes = 500
)

func clipQuoteRunes(s string, maxRunes int) string {
	return clipRunesPreserveLines(strings.TrimSpace(s), maxRunes)
}

func userEntryQuotePreview(e *Entry) string {
	if e == nil {
		return ""
	}
	if s := humanText(e.Text); s != "" {
		return s
	}
	if isExternalStructuredQuote(e.Re) {
		body := clip(oneLine(e.Re.Text), 120)
		if who := cleanExternalQuoteWho(e.Re.Who); who != "" && body != "" {
			return who + "：" + body
		}
		return body
	}
	return ""
}

// formatExternalQuoteBlock renders an external chat-bridge quote as a clearly
// bounded block for the Router so full author attribution and multi-line quote
// content arrive intact without colliding with SourceContext ("Quoted context:").
func formatExternalQuoteBlock(who, text string) string {
	qText := cleanExternalQuoteText(text)
	if qText == "" {
		return ""
	}
	qWho := cleanExternalQuoteWho(who)
	if qWho != "" {
		return "[Quoted message from " + qWho + "]\n" + qText + "\n[/Quoted message]"
	}
	return "[Quoted message]\n" + qText + "\n[/Quoted message]"
}

func setTriggerExternalQuote(t *Trigger, q *Quote) {
	if t == nil || !isExternalStructuredQuote(q) {
		return
	}
	qText := cleanExternalQuoteText(q.Text)
	if qText == "" {
		return
	}
	if t.Meta == nil {
		t.Meta = map[string]string{}
	}
	t.Meta[triggerMetaQuoteText] = qText
	if qWho := cleanExternalQuoteWho(q.Who); qWho != "" {
		t.Meta[triggerMetaQuoteWho] = qWho
	}
}

func copyTriggerExternalQuote(dst, src *Trigger) bool {
	if dst == nil || src == nil || len(src.Meta) == 0 {
		return false
	}
	qText := cleanExternalQuoteText(src.Meta[triggerMetaQuoteText])
	if qText == "" {
		return false
	}
	if dst.Meta == nil {
		dst.Meta = map[string]string{}
	}
	dst.Meta[triggerMetaQuoteText] = qText
	if qWho := cleanExternalQuoteWho(src.Meta[triggerMetaQuoteWho]); qWho != "" {
		dst.Meta[triggerMetaQuoteWho] = qWho
	}
	return true
}

func hasTriggerExternalQuote(t *Trigger) bool {
	return t != nil && len(t.Meta) > 0 && cleanExternalQuoteText(t.Meta[triggerMetaQuoteText]) != ""
}

func formatTriggerExternalQuote(t *Trigger) string {
	if t == nil || len(t.Meta) == 0 {
		return ""
	}
	return formatExternalQuoteBlock(t.Meta[triggerMetaQuoteWho], t.Meta[triggerMetaQuoteText])
}

// formatReplyQuoteContext builds the bracketed reply context header prepended to
// a human chat trigger sent to the Router, distinguishing user-selected excerpts
// and structured external quotes from whole-message replies while preserving
// legacy formatting verbatim.
func formatReplyQuoteContext(re *Quote) string {
	if re == nil {
		return ""
	}
	if isExternalStructuredQuote(re) {
		return formatExternalQuoteBlock(re.Who, re.Text)
	}
	if re.Excerpt {
		excerpt := cleanQuoteExcerpt(re.Text)
		if excerpt != "" {
			if re.Who == "你" {
				return "[In reply to an excerpt from what the human said earlier: \"" + excerpt + "\"]"
			}
			return "[In reply to an excerpt from what you said earlier: \"" + excerpt + "\"]"
		}
	}
	if re.Who == "你" {
		return "[In reply to what the human said earlier: \"" + clipQuoteRunes(re.Text, replyToQuoteClipRunes) + "\"]"
	}
	return "[In reply to what you said earlier: \"" + clipQuoteRunes(re.Text, replyToQuoteClipRunes) + "\"]"
}

// calicoQuoteLocked is a message of Calico's you answer, as a Quote.
func (sp *Super) calicoQuoteLocked(id string) *Quote {
	if id == "" {
		return nil
	}
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		if e := sp.st.Entries[i]; e.ID == id && e.Role == "calico" {
			sm := cleanSourceMeta(SourceMeta{Label: e.SourceLabel, URL: e.SourceURL, Handoff: e.SourceHandoff})
			return &Quote{
				Entry:         e.ID,
				Who:           "Calico",
				Text:          clipQuoteRunes(e.Text, replyToQuoteClipRunes),
				SourceLabel:   sm.Label,
				SourceURL:     sm.URL,
				SourceHandoff: sm.Handoff,
			}
		}
	}
	if rdb := sp.readDB(); rdb != nil {
		var raw, colSourceLabel, colSourceURL string
		var colSourceHandoff int
		var e Entry
		if rdb.QueryRow(`SELECT data, source_label, source_url, source_handoff FROM entries WHERE id = ?`, id).Scan(&raw, &colSourceLabel, &colSourceURL, &colSourceHandoff) == nil &&
			json.Unmarshal([]byte(raw), &e) == nil && e.Role == "calico" {
			if e.SourceLabel == "" {
				e.SourceLabel = colSourceLabel
			}
			if e.SourceURL == "" {
				e.SourceURL = colSourceURL
			}
			if !e.SourceHandoff && colSourceHandoff != 0 {
				e.SourceHandoff = true
			}
			sm := cleanSourceMeta(SourceMeta{Label: e.SourceLabel, URL: e.SourceURL, Handoff: e.SourceHandoff})
			return &Quote{
				Entry:         e.ID,
				Who:           "Calico",
				Text:          clipQuoteRunes(e.Text, replyToQuoteClipRunes),
				SourceLabel:   sm.Label,
				SourceURL:     sm.URL,
				SourceHandoff: sm.Handoff,
			}
		}
	}
	return nil
}

// sayQuoteLocked resolves a chat message the human is replying to (either
// Calico's message or an earlier message of their own, e.g. continuing a reply
// thread whose latest node is a user message).
func (sp *Super) sayQuoteLocked(id string) *Quote {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	e := sp.findEntryLocked(id)
	if e == nil {
		return nil
	}
	sm := cleanSourceMeta(SourceMeta{Label: e.SourceLabel, URL: e.SourceURL, Handoff: e.SourceHandoff})
	switch e.Role {
	case "calico":
		return &Quote{
			Entry:         e.ID,
			Who:           "Calico",
			Text:          clipQuoteRunes(e.Text, replyToQuoteClipRunes),
			SourceLabel:   sm.Label,
			SourceURL:     sm.URL,
			SourceHandoff: sm.Handoff,
		}
	case "user":
		return &Quote{
			Entry:         e.ID,
			Who:           "你",
			Text:          userEntryQuotePreview(e),
			SourceLabel:   sm.Label,
			SourceURL:     sm.URL,
			SourceHandoff: sm.Handoff,
		}
	default:
		return nil
	}
}

package calico

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ---------------------------------------------------------------- outbox

func (sp *Super) queueNotifyLocked(role, text, tone string, re *Quote, check bool, opts ...string) {
	sp.queueNotifyWithOriginLocked(role, text, tone, re, check, isExternalQuote(re), opts...)
}

func (sp *Super) queueNotifyWithOriginLocked(role, text, tone string, re *Quote, check, externalOrigin bool, opts ...string) bool {
	hasFeishuWS := sp.feishu != nil && sp.feishu.CanSendFallback()
	hasNoticeInt := sp.integrations != nil && sp.integrations.HasNoticeChannel()
	if sp.st.Settings.NotifyWebhook == "" && !sp.st.Settings.NotifyLark && !hasFeishuWS && !hasNoticeInt {
		return false
	}
	if sp.st.Settings.NotifyLevel == "quiet" && role == "calico" && len(opts) == 0 && !check && !externalOrigin {
		return false
	}
	sp.notifyBuf = append(sp.notifyBuf, notice{
		tone:           tone,
		text:           text,
		re:             re,
		options:        opts,
		check:          check,
		externalOrigin: externalOrigin,
	})
	return true
}

// A notice is one thing to tell you: what Calico said (and what about), or
// what needs you.
type notice struct {
	tone, text  string
	topic       string
	workerLabel string
	re          *Quote
	options     []string
	check       bool
	entryID     string
	instant     instantNoticeState
	// instantSentKinds records which integration channel kinds already delivered
	// this notice via sendInstantReply so batched SendNotices skips them without
	// suppressing other channels on an unpinned broadcast.
	instantSentKinds map[string]bool
	suppressMention  bool
	externalOrigin   bool
	// targetChannel restricts batched notice delivery strictly to one integration
	// channel when non-empty; empty fans out to all enabled channels.
	targetChannel string
	tries         int // batches it failed in
}

// pinnedNoticeTries is how many batches, 20 seconds apart, try to deliver a
// notice pinned to one channel. Few, for part of it may arrive each time.
const pinnedNoticeTries = 5

func (n notice) wasSentInstantlyTo(kind string) bool {
	if n.instantSentKinds != nil {
		return n.instantSentKinds[kind]
	}
	return n.instant == instantNoticeSent && (n.targetChannel == kind || (n.targetChannel == "" && kind == feishuKind))
}

type instantNoticeState uint8

const (
	instantNoticeSending instantNoticeState = iota + 1
	instantNoticeSent
	instantNoticeFailed
)

func (sp *Super) reserveInstantNoticeLocked(entryID string) bool {
	if entryID == "" {
		return false
	}
	for i := len(sp.notifyBuf) - 1; i >= 0; i-- {
		if sp.notifyBuf[i].entryID == entryID {
			sp.notifyBuf[i].instant = instantNoticeSending
			return true
		}
	}
	return false
}

// instantEventLocked reports whether a channel takes system event e right away,
// and whether channels besides Feishu do so for an event pinned to none.
func (sp *Super) instantEventLocked(e *Entry) (instant, broadcast bool) {
	if sp.integrations == nil {
		return false, false
	}
	feishu := (e.replyChannel == "" || e.replyChannel == feishuKind) && sp.feishu != nil && sp.feishu.CanSendFallback()
	other := sp.integrations.ShouldInstantEvent(e.replyChannel)
	return feishu || other, other && e.replyChannel == ""
}

func (sp *Super) hasQueuedNoticeLocked(entryID string) bool {
	if entryID == "" {
		return false
	}
	for i := len(sp.notifyBuf) - 1; i >= 0; i-- {
		if sp.notifyBuf[i].entryID == entryID {
			return true
		}
	}
	return false
}

func (sp *Super) sendInstantReply(e *Entry, link string, queued bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	receipts := sp.integrations.SendReply(ctx, e, link)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	var sentKinds map[string]bool
	for _, receipt := range receipts {
		if receipt.skippedResolved {
			// Also suppress the generic webhook and batched notices for a decision already made.
			if receipt.Kind == feishuKind || (e.replyChannel != "" && receipt.Kind == e.replyChannel) {
				sp.dropNotifyBufLocked(map[string]bool{e.ID: true})
				return
			}
			if receipt.Kind != "" {
				if sentKinds == nil {
					sentKinds = make(map[string]bool)
				}
				sentKinds[receipt.Kind] = true
			}
			continue
		}
		if receipt.ExternalID != "" && receipt.Kind != "" {
			if sentKinds == nil {
				sentKinds = make(map[string]bool)
			}
			sentKinds[receipt.Kind] = true
		}
	}
	result := instantNoticeFailed
	if e.replyChannel != "" {
		if sentKinds[e.replyChannel] {
			result = instantNoticeSent
		}
	} else if len(sentKinds) > 0 {
		if sentKinds[feishuKind] || sp.feishu == nil || !sp.feishu.CanSendFallback() {
			result = instantNoticeSent
		}
	}
	if queued {
		for i := len(sp.notifyBuf) - 1; i >= 0; i-- {
			n := &sp.notifyBuf[i]
			if n.entryID == e.ID && n.instant == instantNoticeSending {
				n.instant = result
				n.instantSentKinds = sentKinds
				break
			}
		}
		return
	}
	// Quiet mode can skip the original queue entry for a plain reply that
	// still qualified for direct chat sync. Queue it once if that send failed.
	if result != instantNoticeSent && !sp.hasQueuedNoticeLocked(e.ID) && sp.queueNotifyWithOriginLocked(e.Role, e.Text, e.Tone, e.Re, e.Check, true, e.Options...) {
		n := &sp.notifyBuf[len(sp.notifyBuf)-1]
		n.entryID = e.ID
		n.instant = result
		n.instantSentKinds = sentKinds
		n.topic = e.Topic
		n.workerLabel = e.feishuWorkerLabel
		n.suppressMention = e.suppressFeishuMention
		n.targetChannel = e.replyChannel
	}
}

const channelAffinityInstantWindow = 15 * time.Minute

// pinnedPastFeishu reports a pin that also skips the web-active silence and
// quiet mode. Feishu has its own rules for both, so a pin to it only keeps the
// notice off the other channels.
func pinnedPastFeishu(ch string) bool { return ch != "" && ch != feishuKind }

// normalizeAffinityChannelLocked returns ch if it is a channel whose work from
// at is answered there.
func (sp *Super) normalizeAffinityChannelLocked(ch string, at time.Time) string {
	k := strings.ToLower(strings.TrimSpace(ch))
	if k == "" || sp == nil || sp.integrations == nil {
		return ""
	}
	if sp.integrations.IsAffinityChannel(k, at) {
		return k
	}
	return ""
}

// filterNoticesForChannel enforces strict source-channel affinity and
// per-channel Hub-message sync on batched notifications:
//   - a notice pinned to a specific integration channel is delivered ONLY to
//     that channel (regardless of syncHub);
//   - an unpinned notice (Web UI, timer, proactive Hub alert) is delivered to
//     kind only when syncHub is true.
func filterNoticesForChannel(ns []notice, kind string, syncHub bool) []notice {
	if len(ns) == 0 {
		return nil
	}
	out := make([]notice, 0, len(ns))
	for _, n := range ns {
		if n.wasSentInstantlyTo(kind) {
			continue
		}
		if n.targetChannel != "" {
			if n.targetChannel != kind {
				continue
			}
		} else if !syncHub {
			continue
		}
		out = append(out, n)
	}
	return out
}

func (sp *Super) pinEntryChannelLocked(e *Entry, ch string) {
	ch = sp.normalizeAffinityChannelLocked(ch, sp.now())
	if sp == nil || e == nil || ch == "" {
		return
	}
	e.replyChannel = ch
	for i := len(sp.notifyBuf) - 1; i >= 0; i-- {
		if sp.notifyBuf[i].entryID == e.ID {
			sp.notifyBuf[i].targetChannel = ch
			if pinnedPastFeishu(ch) {
				sp.notifyBuf[i].externalOrigin = true
			}
			break
		}
	}
}

func (sp *Super) resolveEntryIMChannelLocked(id string, depth int) string {
	id = strings.TrimSpace(id)
	if sp == nil || sp.st == nil || id == "" || depth > 6 {
		return ""
	}
	e := sp.findEntryLocked(id)
	if e == nil {
		return ""
	}
	switch e.Role {
	case "user":
		// Stop at the direct human bubble: a Web UI message quoting an older IM
		// message is still a Web UI turn, not an IM-exclusive turn.
		return sp.normalizeAffinityChannelLocked(e.Channel, e.At)
	case "event":
		if isWorkerEntryRef(e.Ref) {
			return sp.resolveWorkerIMChannelLocked(sp.workerForIdentityLocked(e.Ref, e.WorkerID, e.At), depth+1)
		}
		return sp.normalizeAffinityChannelLocked(e.replyChannel, e.At)
	case "calico":
		// Work that follows a pick answers whoever picked, wherever the card went.
		if e.Pick != nil && e.Pick.State == "picked" {
			for i := len(sp.st.Triggers) - 1; i >= 0; i-- {
				t := sp.st.Triggers[i]
				if t != nil && t.Source == "chat" && (strings.TrimSpace(t.Ref) == e.ID || strings.TrimSpace(t.Entry) == e.ID) {
					if ch := sp.normalizeAffinityChannelLocked(firstNonEmpty(t.Channel, t.From), t.At); ch != "" {
						return ch
					}
					return ""
				}
			}
		}
		if ch := sp.normalizeAffinityChannelLocked(e.replyChannel, e.At); ch != "" {
			return ch
		}
		if e.Re != nil {
			if ch := sp.resolveQuoteIMChannelLocked(e.Re, e.At, depth+1); ch != "" {
				return ch
			}
		}
		if orig := strings.TrimSpace(e.TurnOrigin); orig != "" {
			return sp.resolveEntryIMChannelLocked(orig, depth+1)
		}
		return ""
	default:
		return ""
	}
}

func (sp *Super) resolveWorkerIMChannelLocked(w *Worker, depth int) string {
	if sp == nil || w == nil || depth > 6 {
		return ""
	}
	if orig := strings.TrimSpace(w.OriginEntry); orig != "" {
		return sp.resolveEntryIMChannelLocked(orig, depth+1)
	}
	return ""
}

func (sp *Super) resolveQuoteIMChannelLocked(q *Quote, at time.Time, depth int) string {
	if sp == nil || q == nil || depth > 6 {
		return ""
	}
	if eid := strings.TrimSpace(q.Entry); eid != "" {
		if e := sp.findEntryLocked(eid); e != nil && e.Role == "user" {
			return sp.normalizeAffinityChannelLocked(e.Channel, e.At)
		}
		if ch := sp.resolveEntryIMChannelLocked(eid, depth+1); ch != "" {
			return ch
		}
	}
	if strings.TrimSpace(q.Worker) != "" {
		return sp.resolveWorkerIMChannelLocked(sp.workerForQuoteLocked(q, at), depth+1)
	}
	return ""
}

func (sp *Super) resolveTriggerIMChannelLocked(t *Trigger, depth int) (channel string, knownNonIM bool) {
	if sp == nil || t == nil || depth > 6 {
		return "", false
	}
	switch {
	case strings.HasPrefix(t.Source, "webhook:"):
		if ch := sp.normalizeAffinityChannelLocked(strings.TrimPrefix(t.Source, "webhook:"), t.At); ch != "" {
			return ch, false
		}
		return "", true
	case t.Source == "chat":
		if ch := sp.normalizeAffinityChannelLocked(firstNonEmpty(t.Channel, t.From), t.At); ch != "" {
			return ch, false
		}
		if eid := firstNonEmpty(strings.TrimSpace(t.Ref), strings.TrimSpace(t.Entry)); eid != "" {
			if e := sp.findEntryLocked(eid); e != nil {
				if e.Role == "user" {
					if ch := sp.normalizeAffinityChannelLocked(e.Channel, e.At); ch != "" {
						return ch, false
					}
					return "", true
				}
				if e.Role == "calico" {
					// Silent option pick with non-IM trigger channel/from -> Web UI or other channel.
					return "", true
				}
			}
		}
		return "", true
	case t.Source == "worker" || (t.Source == "system" && t.From == "watchdog"):
		if w := sp.workerForTriggerLocked(t); w != nil {
			if ch := sp.resolveWorkerIMChannelLocked(w, depth+1); ch != "" {
				return ch, false
			}
		}
		return "", true
	case t.Source == "timer" || (t.Source == "system" && strings.HasPrefix(t.From, "routine:")):
		return "", true
	default:
		return "", true
	}
}

// resolveTriggersIMChannelLocked returns a single integration channel only when
// every relevant trigger in ids maps exclusively to that channel. Web UI,
// timer, routine, or mixed-channel batches return "".
func (sp *Super) resolveTriggersIMChannelLocked(ids ...[]string) string {
	if sp == nil || sp.st == nil {
		return ""
	}
	var seen int
	var imChannel string
	seenIDs := map[string]bool{}
	for _, group := range ids {
		for _, tid := range group {
			tid = strings.TrimSpace(tid)
			if tid == "" || seenIDs[tid] {
				continue
			}
			seenIDs[tid] = true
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
			ch, nonIM := sp.resolveTriggerIMChannelLocked(t, 0)
			seen++
			if nonIM || ch == "" {
				return ""
			}
			if imChannel == "" {
				imChannel = ch
			} else if imChannel != ch {
				return ""
			}
		}
	}
	if seen == 0 {
		return ""
	}
	return imChannel
}

func (sp *Super) recentInboundIMChannelLocked(thread string, now time.Time) string {
	if sp == nil || sp.st == nil {
		return ""
	}
	wantThread := normalizeThreadID(thread)
	if now.IsZero() {
		now = time.Now()
	}

	var latestUser *Entry
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e == nil || e.Role != "user" || normalizeThreadID(e.Thread) != wantThread {
			continue
		}
		latestUser = e
		break
	}

	var latestTrig *Trigger
	for i := len(sp.st.Triggers) - 1; i >= 0; i-- {
		t := sp.st.Triggers[i]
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
			continue
		}
		latestTrig = t
		break
	}

	var latestAt time.Time
	var latestChan string
	var hasLatest bool

	if latestUser != nil {
		latestAt = latestUser.At
		latestChan = sp.normalizeAffinityChannelLocked(latestUser.Channel, latestUser.At)
		hasLatest = true
	}
	if latestTrig != nil {
		tChan, _ := sp.resolveTriggerIMChannelLocked(latestTrig, 0)
		switch {
		case !hasLatest:
			latestAt = latestTrig.At
			latestChan = tChan
			hasLatest = true
		case latestTrig.Source == "chat" && chatTriggerEntryID(latestTrig) == latestUser.ID:
			if tChan != "" {
				latestChan = tChan
			}
		case latestTrig.Source == "chat" && isValidEntryID(chatTriggerEntryID(latestTrig)) && idNum(chatTriggerEntryID(latestTrig)) < idNum(latestUser.ID):
			// Keep newer user entry over an earlier chat trigger even under equal timestamps.
		case !latestTrig.At.Before(latestUser.At):
			latestAt = latestTrig.At
			latestChan = tChan
		}
	}

	if !hasLatest || latestChan == "" {
		return ""
	}
	if !latestAt.IsZero() && now.Sub(latestAt) > channelAffinityInstantWindow {
		return ""
	}
	return latestChan
}

// resolveReplyIMChannelLocked determines the strict source-channel affinity
// for an outbound Calico reply in priority order:
//  1. Explicit --re trigger/entry/quote (including worker OriginEntry chains)
//  2. Resolved provenance quote (explicit --worker or single-turn worker)
//  3. Active delivered Router turn triggers (only when unambiguous & single-channel)
//  4. Unquoted turn origin entry
//  5. Recent inbound human/worker trigger on the thread (within 15m, stopping at
//     any newer Web UI message or timer/routine trigger)
func (sp *Super) resolveReplyIMChannelLocked(thread, reID, effReID, worker, turnOrigin string, re *Quote, now time.Time) string {
	if sp == nil || sp.st == nil {
		return ""
	}
	explicitID := strings.TrimPrefix(strings.TrimSpace(firstNonEmpty(effReID, reID)), "#")
	if explicitID != "" {
		if trig := sp.findTriggerLocked(explicitID); trig != nil {
			ch, _ := sp.resolveTriggerIMChannelLocked(trig, 0)
			return ch
		}
		if sp.findEntryLocked(explicitID) != nil {
			return sp.resolveEntryIMChannelLocked(explicitID, 0)
		}
		if re != nil {
			return sp.resolveQuoteIMChannelLocked(re, now, 0)
		}
		return ""
	}
	if re != nil {
		return sp.resolveQuoteIMChannelLocked(re, now, 0)
	}
	if wn := strings.TrimSpace(worker); wn != "" {
		if w := sp.st.Workers[wn]; w != nil {
			return sp.resolveWorkerIMChannelLocked(w, 0)
		}
	}
	if len(sp.routerTurnTriggers) > 0 {
		wantThread := normalizeThreadID(thread)
		var threadIDs []string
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
			threadIDs = append(threadIDs, tid)
		}
		if len(threadIDs) > 0 {
			return sp.resolveTriggersIMChannelLocked(threadIDs)
		}
	}
	if strings.TrimSpace(turnOrigin) != "" {
		return sp.resolveEntryIMChannelLocked(turnOrigin, 0)
	}
	return sp.recentInboundIMChannelLocked(thread, now)
}

func isExternalQuote(q *Quote) bool {
	if q == nil {
		return false
	}
	return cleanSourceURL(q.SourceURL) != "" || cleanSourceLabel(q.SourceLabel) != ""
}

func isExternalChatTrigger(t *Trigger) bool {
	if t == nil {
		return false
	}
	if t.Source == "webhook:"+feishuKind {
		return true
	}
	if t.Source != "chat" {
		return false
	}
	if cleanSourceLabel(t.SourceLabel) != "" {
		return true
	}
	from := strings.TrimSpace(t.From)
	return from != "" && !strings.EqualFold(from, "you")
}

func (sp *Super) hasExternalOriginChainLocked(chain []string) bool {
	if sp == nil || sp.st == nil || len(chain) == 0 {
		return false
	}
	for _, oid := range chain {
		if ref := sp.findEntryLocked(oid); ref != nil && isExternalEntry(ref) {
			return true
		}
	}
	if sp.feishu != nil {
		if _, ok := sp.feishu.lookupFirstOrigin(chain, ""); ok {
			return true
		}
	}
	return false
}

// isExternalReplyOriginLocked reports whether a Calico reply originates from an
// external chat channel (e.g. Feishu WS, Feishu /c or /calico sidecar/bridge
// messages carrying external source metadata/anchors, or workers spawned from
// them). Ordinary Web UI replies—including Web messages that quote an earlier
// external message—return false so Web-active silence stays strict.
func (sp *Super) isExternalReplyOriginLocked(thread, originID string, re *Quote, reID string, originChain []string, sm SourceMeta, reFromFeishu bool, now time.Time) bool {
	if reFromFeishu {
		return true
	}
	if sm.URL != "" || sm.Label != "" {
		return true
	}
	if isExternalQuote(re) {
		return true
	}
	if sp.hasExternalOriginChainLocked(originChain) {
		return true
	}
	if tid := strings.TrimPrefix(strings.TrimSpace(reID), "#"); tid != "" {
		if trig := sp.findTriggerLocked(tid); trig != nil && isExternalChatTrigger(trig) {
			return true
		}
		return false
	}
	// Unquoted reply (reID == "" and re == nil): fall back conservatively to the
	// unambiguous active delivered Router turn on this thread (refusing queued
	// triggers, mixed batches, stale turns, non-chat turns, and cross-topic replies).
	if re == nil && originID != "" {
		wantThread := normalizeThreadID(thread)
		fresh := false
		hasExternalTurnTrigger := false
		for _, tid := range sp.routerTurnTriggers {
			trig := sp.findTriggerLocked(tid)
			if trig == nil || trig.Status == "ignored" || trig.Source == "router" {
				continue
			}
			if len(trig.Targets) > 0 && !contains(trig.Targets, routerName) {
				continue
			}
			if trig.Source == "system" && !strings.HasPrefix(trig.From, "routine:") && trig.From != "watchdog" {
				continue
			}
			if normalizeThreadID(trig.Thread) != wantThread {
				continue
			}
			if now.IsZero() || trig.At.IsZero() || now.Sub(trig.At) <= autoSourceReMaxAge {
				fresh = true
			}
			if isExternalChatTrigger(trig) {
				hasExternalTurnTrigger = true
			}
		}
		if !fresh {
			return false
		}
		if hasExternalTurnTrigger {
			return true
		}
		turnChain := append([]string{originID}, sp.replyOriginChainLocked(&Quote{Entry: originID}, "", time.Time{})...)
		return sp.hasExternalOriginChainLocked(turnChain)
	}
	return false
}

func (sp *Super) noticeHasExternalOriginLocked(n notice) bool {
	if n.externalOrigin || pinnedPastFeishu(n.targetChannel) || isExternalQuote(n.re) {
		return true
	}
	if sp == nil || sp.st == nil {
		return false
	}
	if n.entryID != "" {
		if e := sp.findEntryLocked(n.entryID); e != nil {
			if isExternalEntry(e) || isExternalQuote(e.Re) {
				return true
			}
			if sp.hasExternalOriginChainLocked(e.feishuOriginChain) {
				return true
			}
			if e.Re != nil && sp.hasExternalOriginChainLocked(sp.replyOriginChainLocked(e.Re, "", e.At)) {
				return true
			}
		}
	}
	if n.re != nil && sp.hasExternalOriginChainLocked(sp.replyOriginChainLocked(n.re, "", time.Time{})) {
		return true
	}
	return false
}

func (n notice) needsYou() bool {
	return n.tone == "blocked" || len(n.options) > 0 || n.check
}

func (n notice) label() string {
	switch {
	case n.needsYou():
		return "Calico · 需要你"
	case n.tone == "error":
		return "Calico · 出错了"
	}
	return "Calico"
}

// noticesText is the plain form (webhooks, and the card's fallback).
func noticesText(ns []notice) string {
	var parts []string
	for _, n := range ns {
		p := n.label() + "：" + clip(n.text, 400)
		if n.re != nil {
			p = "↩ " + n.re.line() + "\n" + p
		}
		if len(n.options) > 0 {
			p += "\n可选：" + strings.Join(n.options, " / ")
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "\n\n")
}

// Seen notes that a page of Calico is open in front of you (the page says so
// every 30 seconds while it is visible). Loopback or unspecified origins (such
// as a local PWA at http://127.0.0.1:17788) still refresh seenAt for active
// notification suppression, but never overwrite seenURL used for cross-device
// links.
func (sp *Super) Seen(url string) {
	sp.mu.Lock()
	sp.seenAt = time.Now()
	if norm, ok := externalWebBaseURL(url, false); ok {
		sp.seenURL = norm
	}
	sp.mu.Unlock()
}

func (sp *Super) resolveJumpLink(seenURL, fallbackBaseURL string) string {
	var base string
	if sp != nil && sp.s != nil {
		base = sp.s.externalWebBaseURL(seenURL, fallbackBaseURL)
	} else {
		base = resolveExternalWebBaseURL(nil, seenURL, fallbackBaseURL, nil, 0, nil)
	}
	if base == "" && (sp == nil || sp.s == nil || sp.s.port <= 0) {
		if u, ok := parseHTTPBaseURL(fallbackBaseURL, false); ok {
			base = normalizeParsedBaseURL(u)
		}
	}
	if base == "" {
		return ""
	}
	return buildCalicoJumpURL(base)
}

func (sp *Super) jumpLinkLocked() string {
	if sp == nil {
		return ""
	}
	return sp.resolveJumpLink(sp.seenURL, "")
}

func (sp *Super) jumpLink() string {
	if sp == nil {
		return ""
	}
	sp.mu.Lock()
	seenURL := sp.seenURL
	sp.mu.Unlock()
	return sp.resolveJumpLink(seenURL, "")
}

// sendNotifications paces outgoing notifications: messages are coalesced and
// sent at most every 20 seconds, and normally held back while you are looking
// at Calico (within 75 seconds of Seen) unless AlwaysNotify is on. Replies
// originating from an external chat channel (e.g. Feishu /c, /calico, or a
// tracked external origin) and failed immediate sends are exempt from the
// 75-second Web-active silence so they still reach the fallback channel.
func (sp *Super) sendNotifications() {
	sp.mu.Lock()
	if len(sp.notifyBuf) == 0 || time.Since(sp.notifyAt) < 20*time.Second {
		sp.mu.Unlock()
		return
	}
	// Leave in-flight notices queued until the direct send reports its result.
	// The rest of the batch can proceed without waiting for Feishu.
	var notices []notice
	deferred := sp.notifyBuf[:0]
	for _, n := range sp.notifyBuf {
		if n.instant == instantNoticeSending {
			deferred = append(deferred, n)
			continue
		}
		if n.entryID != "" {
			if e := sp.findEntryLocked(n.entryID); e != nil {
				if cleanTopic(n.topic) == "" {
					n.topic = sp.effectiveEntryTopicDisplayLocked(e)
				}
				if strings.TrimSpace(n.workerLabel) == "" {
					n.workerLabel = sp.effectiveEntryWorkerLabelLocked(e)
				}
				pin := orStr(n.targetChannel, e.replyChannel)
				n.targetChannel = sp.normalizeAffinityChannelLocked(pin, e.At)
				if pinnedPastFeishu(pin) && (n.targetChannel == "" || sp.isEntryResolvedLocked(e)) {
					continue // meant for a channel that is off or leads elsewhere by now, or answered meanwhile
				}
			}
		}
		if !n.externalOrigin {
			n.externalOrigin = sp.noticeHasExternalOriginLocked(n)
		}
		notices = append(notices, n)
	}
	clear(sp.notifyBuf[len(deferred):])
	sp.notifyBuf = deferred
	if len(notices) == 0 {
		sp.mu.Unlock()
		return
	}
	url, toLark := sp.st.Settings.NotifyWebhook, sp.st.Settings.NotifyLark
	alwaysNotify := sp.st.Settings.AlwaysNotify
	looking := time.Since(sp.seenAt) < 75*time.Second
	seenURL := sp.seenURL
	feishuWS := sp.feishu
	useFeishuWS := feishuWS != nil && feishuWS.CanSendFallback()
	sp.notifyAt = time.Now()
	sp.mu.Unlock()
	if looking && !alwaysNotify {
		var exempt []notice
		for _, n := range notices {
			if n.externalOrigin || n.instant == instantNoticeFailed {
				exempt = append(exempt, n)
			}
		}
		if len(exempt) == 0 {
			return
		}
		notices = exempt
	}
	link := sp.resolveJumpLink(seenURL, "")
	if useFeishuWS {
		var pending []notice
		for _, n := range notices {
			if !n.wasSentInstantlyTo(feishuKind) && (n.targetChannel == "" || n.targetChannel == feishuKind) {
				pending = append(pending, n)
			}
		}
		if len(pending) > 0 {
			if err := feishuWS.SendNotices(context.Background(), pending, link); err != nil {
				log.Printf("notify feishu ws: %v", err)
			}
		}
	} else if toLark {
		var larkPending []notice
		for _, n := range notices {
			if n.targetChannel == "" || n.targetChannel == feishuKind {
				larkPending = append(larkPending, n)
			}
		}
		if len(larkPending) > 0 {
			if err := larkSend(larkPending, link); err != nil {
				log.Printf("notify lark: %v", err)
			}
		}
	}
	if sp.integrations != nil && sp.integrations.HasNoticeChannel() {
		failed := sp.integrations.SendNotices(context.Background(), notices, link)
		sp.mu.Lock()
		var again []notice
		for _, n := range failed {
			if n.tries++; n.tries < pinnedNoticeTries {
				again = append(again, n)
			}
		}
		sp.notifyBuf = append(again, sp.notifyBuf...)
		sp.mu.Unlock()
	}
	// The webhook may be a group's: what was asked on Telegram or WeChat stays there.
	notices = slices.DeleteFunc(notices, func(n notice) bool { return pinnedPastFeishu(n.targetChannel) })
	if url == "" || len(notices) == 0 {
		return
	}
	text := noticesText(notices)
	body, _ := json.Marshal(map[string]any{
		"msg_type": "text", "content": map[string]string{"text": text}, // Feishu/Lark bot
		"text": text, // Slack-style
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if resp, err := http.DefaultClient.Do(req); err != nil {
		log.Printf("notify: %v", err)
	} else {
		resp.Body.Close()
	}
}

// pendingMaxAge bounds unanswered quick-option prompts (--opt) and the hot
// composer-bar window for unscheduled --check cards to 24 hours. Open --check
// cards never expire: once past 24h (or immediately when a future reminder
// timer is linked), they move to the notebook's todos list until explicitly
// closed. Topic views and stale_follow keep --opt cards visible for
// topicPendingMaxAge (7 days).
const (
	pendingMaxAge      = 24 * time.Hour
	topicPendingMaxAge = 7 * 24 * time.Hour
)

// PendingItem is one active Calico message in chat:main (--opt or --check)
// awaiting the human's answer or acknowledgement.
// In the state's to-do queue it can also be a terminal dialog (Kind "ask").
type PendingItem struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at,omitzero"` // zero only for an ask whose agent has no start time
	Summary string    `json:"summary"`
	Topic   string    `json:"topic,omitempty"`
	Options []string  `json:"options,omitempty"`
	Check   bool      `json:"check,omitempty"`
	Kind    string    `json:"kind,omitempty"` // "opt" | "check" | "ask"
	// RemindAt is the next run of a timer linked to the card (Timer.For).
	RemindAt *time.Time `json:"remind_at,omitempty"`
	// An ask's pane and agent name, and its dialog (nil while unreadable).
	PaneID string    `json:"pane_id,omitempty"`
	Name   string    `json:"name,omitempty"`
	Ask    *Approval `json:"ask,omitempty"`
	// BlockedKind is whom an ask waits for, as AgentView's.
	BlockedKind string `json:"blocked_kind,omitempty"`
}

// todoQueue puts the to-do queue in order: dialogs that wait for the human,
// open cards, then the dialogs the main assistant may answer.
func todoQueue(asks, open []PendingItem) []PendingItem {
	out := make([]PendingItem, 0, len(asks)+len(open))
	var routers []PendingItem
	for _, p := range asks {
		if p.BlockedKind == blockedKindRouter {
			routers = append(routers, p)
		} else {
			out = append(out, p)
		}
	}
	return append(append(out, open...), routers...)
}

// PinnedItem is one message in chat:main manually pinned by the human for
// reference/archiving. Unlike PendingItem, pins never expire on a 24h timer,
// do not mix into the pending bar/badge, and stay until explicitly unpinned.
type PinnedItem struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Summary string    `json:"summary"`
	Role    string    `json:"role"`
	Topic   string    `json:"topic,omitempty"`
}

func pinnableEntry(e *Entry) bool {
	return e != nil && e.ID != "" && (e.Thread == "" || e.Thread == mainThread) && (e.Role == "calico" || e.Role == "user")
}

func (sp *Super) entryByIDCachedLocked(id string) *Entry {
	if id == "" {
		return nil
	}
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		if e := sp.st.Entries[i]; e != nil && e.ID == id {
			return e
		}
	}
	// A staged human write has this row's new version; SQLite still has the old one.
	if sp.humanWrite != nil {
		if e := sp.humanWrite.entries[id]; e != nil {
			return e
		}
	}
	if e, ok := sp.entryCache[id]; ok {
		return e
	}
	if rdb := sp.readDB(); rdb != nil {
		if e := loadEntryByID(rdb, id); e != nil {
			sp.applyPendingSilentAckLocked(e)
			if sp.entryCache == nil {
				sp.entryCache = map[string]*Entry{}
			}
			sp.entryCache[id] = e
			return e
		}
	}
	return nil
}

func (sp *Super) pruneEntryCacheIfUnusedLocked(id string) {
	if sp.entryCache == nil || id == "" {
		return
	}
	if slices.Contains(sp.st.Pinned, id) || slices.Contains(sp.st.PendingIDs, id) {
		return
	}
	delete(sp.entryCache, id)
}

func (sp *Super) persistEntryMutationLocked(e *Entry) {
	if sp == nil || e == nil || e.ID == "" {
		return
	}
	cp := *cloneEntry(e)
	if sp.entryCache != nil {
		if _, ok := sp.entryCache[e.ID]; ok {
			sp.entryCache[e.ID] = &cp
		}
	}
	if sp.humanWrite != nil {
		sp.humanWrite.entries[e.ID] = &cp
		return
	}
	inMem := false
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		if sp.st.Entries[i] != nil && sp.st.Entries[i].ID == e.ID {
			inMem = true
			break
		}
	}
	if !inMem && sp.db != nil {
		if err := upsertEntryPinned(sp.db, &cp, sp.pinnedSetLocked()); err != nil {
			log.Printf("persist off-window entry %s: %v", e.ID, err)
		}
	}
}

func (sp *Super) trackPendingLocked(id string) {
	if sp == nil || sp.st == nil || id == "" {
		return
	}
	if slices.Contains(sp.st.PendingIDs, id) {
		return
	}
	sp.st.PendingIDs = append(sp.st.PendingIDs, id)
	if len(sp.st.PendingIDs) > maxTrackedPending {
		// Expired --opt cards go first: a todo stays until the human closes it.
		cutoff := sp.now().Add(-pendingMaxAge)
		var expired []string
		for _, x := range sp.st.PendingIDs {
			if e := sp.entryByIDCachedLocked(x); e != nil && len(cleanOptions(e.Options)) > 0 && !e.At.IsZero() && e.At.Before(cutoff) {
				expired = append(expired, x)
			}
		}
		for _, x := range expired {
			sp.untrackPendingLocked(x)
		}
	}
	if n := len(sp.st.PendingIDs); n > maxTrackedPending {
		dropped := append([]string(nil), sp.st.PendingIDs[:n-maxTrackedPending]...)
		sp.st.PendingIDs = append([]string(nil), sp.st.PendingIDs[n-maxTrackedPending:]...)
		log.Printf("pending_ids reached cap (%d); dropping %d oldest: %v", maxTrackedPending, len(dropped), dropped)
		for _, drop := range dropped {
			sp.pruneEntryCacheIfUnusedLocked(drop)
		}
	}
}

func (sp *Super) untrackPendingLocked(id string) bool {
	if sp == nil || sp.st == nil || id == "" {
		return false
	}
	idx := slices.Index(sp.st.PendingIDs, id)
	if idx < 0 {
		return false
	}
	sp.st.PendingIDs = slices.Delete(sp.st.PendingIDs, idx, idx+1)
	sp.pruneEntryCacheIfUnusedLocked(id)
	return true
}

// Pin idempotently pins or unpins one chat:main message and persists it.
func (sp *Super) Pin(id string, pinned bool) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("id is required")
	}
	sp.mu.Lock()
	idx := slices.Index(sp.st.Pinned, id)
	changed := false
	refreshIDs := []string{id}
	if pinned {
		if idx < 0 {
			e := sp.entryByIDCachedLocked(id)
			if !pinnableEntry(e) {
				sp.mu.Unlock()
				return errors.New("找不到这条可钉住的消息")
			}
			sp.st.Pinned = append(sp.st.Pinned, id)
			if n := len(sp.st.Pinned); n > maxPinned {
				dropped := append([]string(nil), sp.st.Pinned[:n-maxPinned]...)
				sp.st.Pinned = append([]string(nil), sp.st.Pinned[n-maxPinned:]...)
				for _, drop := range dropped {
					sp.pruneEntryCacheIfUnusedLocked(drop)
					// The lost +0.35 boost must leave the index too.
					refreshIDs = append(refreshIDs, drop)
				}
			}
			changed = true
		}
	} else if idx >= 0 {
		sp.st.Pinned = slices.Delete(sp.st.Pinned, idx, idx+1)
		sp.pruneEntryCacheIfUnusedLocked(id)
		changed = true
	}
	if changed {
		sp.changedLocked()
	}
	hasDB := sp.db != nil
	sp.mu.Unlock()
	if changed && hasDB {
		sp.flush()
		// flush skips unchanged entry rows, so pin changes never reach the index
		// without this explicit refresh.
		for _, rid := range refreshIDs {
			sp.refreshEntrySearchDoc(rid)
		}
	}
	return nil
}

var errTopicRequired = errors.New("topic is required")

// PinTopic sets or toggles a pinned topic in state, persists it to SQLite, and
// triggers an SSE broadcast when the pinned list changes. Passing nil for
// pinned toggles the topic's current pinned state. Matching is case-insensitive
// over trimmed topic names; on persistence error the in-memory state is kept
// unchanged and no SSE broadcast is emitted.
func (sp *Super) PinTopic(topic string, pinned *bool) (bool, []string, error) {
	topic = cleanPinnedTopicName(topic)
	if topic == "" {
		return false, nil, errTopicRequired
	}
	if sp == nil {
		return false, nil, errors.New("super unavailable")
	}

	sp.flushMu.Lock()
	defer sp.flushMu.Unlock()

	sp.mu.Lock()
	if sp.st == nil {
		sp.mu.Unlock()
		return false, nil, errors.New("state unavailable")
	}
	cur := normalizePinnedTopics(sp.st.PinnedTopics)
	exists := slices.ContainsFunc(cur, func(existing string) bool {
		return pinnedTopicEqual(existing, topic)
	})
	want := !exists
	if pinned != nil {
		want = *pinned
	}
	changed := false
	next := cur
	if want {
		if !exists {
			next = append(slices.Clone(cur), topic)
			if n := len(next); n > maxPinnedTopics {
				next = append([]string(nil), next[n-maxPinnedTopics:]...)
			}
			changed = true
		}
	} else if exists {
		next = slices.DeleteFunc(slices.Clone(cur), func(existing string) bool {
			return pinnedTopicEqual(existing, topic)
		})
		changed = true
	}
	if !changed {
		out := slices.Clone(cur)
		if out == nil {
			out = []string{}
		}
		sp.mu.Unlock()
		return want, out, nil
	}
	if sp.db == nil {
		sp.st.PinnedTopics = next
		out := sp.pinnedTopicsLocked()
		sp.changedLocked()
		sp.mu.Unlock()
		return want, out, nil
	}
	sp.mu.Unlock()

	var out []string
	err := sp.flushLocked(true, func(snap *State) {
		snap.PinnedTopics = slices.Clone(next)
	}, func() {
		sp.st.PinnedTopics = slices.Clone(next)
		out = sp.pinnedTopicsLocked()
		sp.broadcastSSELocked()
	})
	if err != nil {
		return false, nil, err
	}
	return want, out, nil
}

// ReorderPinnedTopics keeps the pinned topics in the given order. It ignores
// topics that are not pinned; pinned ones it does not name stay last.
func (sp *Super) ReorderPinnedTopics(order []string) ([]string, error) {
	sp.flushMu.Lock()
	defer sp.flushMu.Unlock()
	sp.mu.Lock()
	cur := normalizePinnedTopics(sp.st.PinnedTopics)
	next := normalizePinnedTopics(slices.Concat(slices.DeleteFunc(slices.Clone(order), func(topic string) bool {
		return !slices.ContainsFunc(cur, func(pin string) bool { return pinnedTopicEqual(pin, topic) })
	}), cur))
	for i, topic := range next { // as pinned, whatever case order spells it in
		next[i] = cur[slices.IndexFunc(cur, func(pin string) bool { return pinnedTopicEqual(pin, topic) })]
	}
	sp.mu.Unlock()
	if slices.Equal(cur, next) {
		return cur, nil
	}
	err := sp.flushLocked(true, func(snap *State) {
		snap.PinnedTopics = slices.Clone(next)
	}, func() {
		sp.st.PinnedTopics = slices.Clone(next)
		sp.broadcastSSELocked()
	})
	return next, err
}

func (sp *Super) pinnedTopicsLocked() []string {
	if sp == nil || sp.st == nil || len(sp.st.PinnedTopics) == 0 {
		return []string{}
	}
	return normalizePinnedTopics(sp.st.PinnedTopics)
}

func (sp *Super) pinnedLocked() []PinnedItem {
	return sp.pinnedWithIndexLocked(nil)
}

func (sp *Super) pinnedWithIndexLocked(byID map[string]*Entry) []PinnedItem {
	return pinnedForState(sp.st, byID, sp.entryByIDCachedLocked)
}

func pinnedForState(st *State, byID map[string]*Entry, entry func(string) *Entry) []PinnedItem {
	if len(st.Pinned) == 0 {
		return []PinnedItem{}
	}
	if byID == nil {
		byID = make(map[string]*Entry, len(st.Entries))
		for _, x := range st.Entries {
			if x != nil && x.ID != "" {
				byID[x.ID] = x
			}
		}
	}
	out := make([]PinnedItem, 0, len(st.Pinned))
	for i := len(st.Pinned) - 1; i >= 0; i-- {
		id := st.Pinned[i]
		e := byID[id]
		if e == nil {
			e = entry(id)
		}
		if !pinnableEntry(e) {
			continue
		}
		sum := pendingEntrySummary(e, e.Options)
		if e.Role == "user" {
			sum = pendingSummary(humanText(e.Text), nil)
			if sum == "" && len(e.Files) > 0 {
				sum = path.Base(strings.ReplaceAll(e.Files[0], "\\", "/"))
			}
		}
		out = append(out, PinnedItem{
			ID:      e.ID,
			At:      e.At,
			Summary: sum,
			Role:    e.Role,
			Topic:   entryTopicWithHistory(e, byID, st.Workers, entry),
		})
	}
	return out
}

// isValidEntryID reports whether id has the canonical entry form "e<positive-int>".
func isValidEntryID(id string) bool {
	if len(id) < 2 || len(id) > 32 || id[0] != 'e' {
		return false
	}
	for i := 1; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return idNum(id) > 0
}

// isValidTriggerID reports whether id has the canonical trigger form "t<positive-int>".
func isValidTriggerID(id string) bool {
	if len(id) < 2 || len(id) > 32 || id[0] != 't' {
		return false
	}
	for i := 1; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return idNum(id) > 0
}

// isSQLiteTriggerLookupID reports whether id should fall back to the SQLite
// triggers table after in-memory Workers/Threads/Triggers misses. It matches
// canonical "t<positive-int>" trigger IDs plus legacy underscore-prefixed
// "t_<suffix>" trigger rows without ever probing triggers for worker slugs.
func isSQLiteTriggerLookupID(id string) bool {
	return isValidTriggerID(id) || (len(id) > 2 && len(id) <= 64 && strings.HasPrefix(id, "t_"))
}

// LastReadEntryID returns the persisted chat:main read cursor, or "" if unset.
func (sp *Super) LastReadEntryID() string {
	if sp == nil {
		return ""
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.st.LastReadEntryID
}

var (
	errEntryNotFound  = errors.New("找不到这条消息")
	errNotClappable   = errors.New("只能给 Calico 的回复点赞")
	errNotDownvotable = errors.New("只能给 Calico 的回复点踩")
)

// ClapEntry increments or sets lightweight applause on a Calico reply via the
// unified Reactions primitive (zero-token, no router wake or trigger creation).
// Clapping (> 0) silently clears any active downvote on the same reply.
func (sp *Super) ClapEntry(entryID string, delta int, setVal *int) (int, bool, error) {
	id := strings.TrimSpace(entryID)
	if !isValidEntryID(id) {
		return 0, false, errors.New("invalid entry_id")
	}
	opts := ReactEntryOpts{
		Target: id,
		Kind:   ReactionClap,
		By:     ReactionByYou,
	}
	if setVal != nil {
		v := *setVal
		opts.Count = &v
	} else {
		d := delta
		opts.Delta = &d
	}
	res, err := sp.ReactEntry(opts)
	if err != nil {
		return 0, false, err
	}
	return res.Claps, res.Changed, nil
}

// DownvoteEntry toggles or sets lightweight negative feedback on a Calico reply
// via the unified Reactions primitive. Setting downvoted=true silently clears
// claps on the same reply.
func (sp *Super) DownvoteEntry(entryID string, setVal *bool) (bool, int, bool, error) {
	id := strings.TrimSpace(entryID)
	if !isValidEntryID(id) {
		return false, 0, false, errors.New("invalid entry_id")
	}
	opts := ReactEntryOpts{
		Target: id,
		Kind:   ReactionDownvote,
		By:     ReactionByYou,
	}
	switch {
	case setVal == nil:
		opts.Toggle = true
	case !*setVal:
		opts.Remove = true
	}
	res, err := sp.ReactEntry(opts)
	if err != nil {
		return false, 0, false, err
	}
	return res.Downvoted, res.Claps, res.Changed, nil
}

// Dismiss marks one pending message as acknowledged/ignored by the human and persists it.
func (sp *Super) Dismiss(id string) {
	sp.dismiss(id, true)
}

func (sp *Super) dismissWithoutSync(id string) {
	sp.dismiss(id, false)
}

func (sp *Super) dismiss(id string, syncExternal bool) {
	id = normalizeEntryIDToken(id)
	if id == "" {
		return
	}
	now := sp.now()
	sp.mu.Lock()
	if sp.st.Dismissed == nil {
		sp.st.Dismissed = map[string]bool{}
	}
	e := sp.entryByIDCachedLocked(id)
	isAction := e == nil || (e.Role == "calico" && (len(cleanOptions(e.Options)) > 0 || e.Check))
	alreadyResolved := e != nil && e.Pick != nil && e.Pick.State != PickStateReceded
	untracked := sp.untrackPendingLocked(id)
	if alreadyResolved {
		canceledTimers := sp.cancelOrphanedLinkedTimersLocked(now)
		if untracked || canceledTimers {
			sp.changedLocked()
		}
		sp.pruneEntryCacheIfUnusedLocked(id)
		hasDB := sp.db != nil
		dir := sp.dir
		sp.mu.Unlock()
		if (untracked || canceledTimers) && hasDB {
			sp.flush()
		}
		if (untracked || canceledTimers) && dir != "" {
			sp.writeMessages()
		}
		return
	}
	changed := untracked
	if isAction && !sp.st.Dismissed[id] {
		sp.st.Dismissed[id] = true
		changed = true
	}
	if e != nil && isAction && (e.Pick == nil || e.Pick.State == PickStateReceded) {
		e.Pick = &DecisionPick{State: "dismissed", At: now}
		sp.persistEntryMutationLocked(e)
		changed = true
	}
	if isAction {
		changed = sp.resolveDreamSkillsForEntryLocked(id, "dismissed", now) > 0 || changed
		sp.revokeApprovalForEntryLocked(id)
	}
	if sp.cancelOrphanedLinkedTimersLocked(now) {
		changed = true
	}
	sp.pruneEntryCacheIfUnusedLocked(id)
	if changed {
		sp.dropNotifyBufLocked(map[string]bool{id: true})
		sp.changedLocked()
	}
	hasDB := sp.db != nil
	dir := sp.dir
	mgr := sp.integrations
	sp.mu.Unlock()
	if changed && hasDB {
		sp.flush()
	}
	if changed && dir != "" {
		sp.writeMessages()
	}
	if changed && syncExternal && isAction && mgr != nil {
		go mgr.SyncResolved(context.Background(), id, "已在网页端标记已处理", "")
	}
}

// inReplyChain reports whether startID reaches targetID by following Quote
// parent pointers (with a cycle-safe hop cap).
func inReplyChain(startID, targetID string, parentOf map[string]string) bool {
	if startID == "" || targetID == "" {
		return false
	}
	cur := startID
	for step := 0; step < 64 && cur != ""; step++ {
		if cur == targetID {
			return true
		}
		cur = parentOf[cur]
	}
	return false
}

// pendingLocked computes unanswered --opt and --check Calico messages in chat:main.
func (sp *Super) pendingLocked(now time.Time) []PendingItem {
	return sp.pendingForThreadLocked(mainThread, now)
}

// pendingWithIndexLocked returns pendingLocked's items along with the in-memory
// entry lookup maps it already constructed, so snapshot assembly can reuse them
// in pinnedWithIndexLocked and superTopicsWithIndexLocked without rebuilding.
func (sp *Super) pendingWithIndexLocked(now time.Time) ([]PendingItem, superEntryIndex) {
	return sp.pendingForThreadWithIndexLocked(mainThread, now, pendingMaxAge)
}

var (
	pendingFenceRe = regexp.MustCompile("(?s)```.*?```")
	pendingImgRe   = regexp.MustCompile(`\[image:[^\]]+\]`)
	pendingLinkRe  = regexp.MustCompile(`\[([^\]\n]+)\]\([^)\n]+\)`)
	pendingListRe  = regexp.MustCompile(`^\s*(?:[#>*•\-]+|\d+[.)])\s+`)
)

func pendingEntrySummary(e *Entry, opts []string) string {
	if e == nil {
		return ""
	}
	if s := pendingSummary(e.Text, opts); s != "" {
		return s
	}
	for _, fp := range e.Files {
		fp = strings.TrimSpace(fp)
		if fp != "" {
			return clip(path.Base(strings.ReplaceAll(fp, "\\", "/")), 120)
		}
	}
	return ""
}

// pendingText is text on one line without its Markdown marks, callout heads and images: empty if it has only those.
func pendingText(text string) string {
	s := pendingFenceRe.ReplaceAllString(text, " ")
	s = pendingImgRe.ReplaceAllString(s, " ")
	s = pendingLinkRe.ReplaceAllString(s, "$1")
	var parts []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(searchReplyCalloutRe.ReplaceAllString(l, ""))
		l = strings.TrimSpace(pendingListRe.ReplaceAllString(l, ""))
		l = strings.TrimSpace(searchReplyCalloutRe.ReplaceAllString(l, ""))
		l = strings.TrimSpace(mdMarks.Replace(l))
		if l != "" {
			parts = append(parts, l)
		}
	}
	return oneLine(strings.Join(parts, " "))
}

func pendingSummary(text string, opts []string) string {
	out := pendingText(text)
	if out == "" {
		out = strings.Join(opts, " / ")
	}
	if out == "" {
		out = oneLine(text)
	}
	return clip(out, 120)
}

// humanText is your message as you wrote it: without the attachment list and
// the notes the hub adds for Calico.
func humanText(t string) string {
	if i := strings.Index(t, "\n\n[The human picked"); i >= 0 {
		t = t[:i]
	}
	if i := strings.LastIndex(t, "附件：\n"); i >= 0 {
		t = strings.TrimSpace(t[:i]) + " 📎"
	}
	return strings.TrimSpace(t)
}

const (
	defaultSearchLimit      = 30
	maxSearchLimit          = 50
	searchSnippetRunes      = 140
	searchReplySnippetRunes = 120
	searchLeadRunes         = 36
)

var (
	searchCodeFenceRe        = regexp.MustCompile("(?s)```[^\\n`]*\\n?(.*?)(?:```|$)")
	searchLinkKeepURLRe      = regexp.MustCompile(`\[([^\]\n]+)\]\(([^)\n]+)\)`)
	searchQuoteLeadRe        = regexp.MustCompile(`^\s*[#>*•]+\s+`)
	searchBulletRe           = regexp.MustCompile(`^\s*-\s+`)
	searchReplyLocalPathRe   = regexp.MustCompile(`(?i)(^|[\s(（\[【:：'"` + "`" + `])((?:~/|[a-z]:\\|/(?:users|home|data\d*|tmp|var|opt|etc|mnt|volumes|private|root)/)[^\s"'` + "`" + `<>()（）\]】，。！？、；;]+)`)
	searchReplyCalloutRe     = regexp.MustCompile(`(?i)^\s*(?:>\s*)?\[!(?:NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*`)
	searchReplyStatusBadgeRe = regexp.MustCompile(`(?i)\[!(?:ok|warn|danger|info):([^\[\]\n]{1,48})\]`)
	searchReplyHTMLTagRe     = regexp.MustCompile(`(?i)</?(?:details|summary|br|hr|font|span|div|b|i|em|strong|code|sub|sup|p|a)(?:\s[^>]*)?>`)
	searchReplyMdImgRe       = regexp.MustCompile(`!\[[^\]]*\]\([^)\n]+\)`)
	searchReplyFenceOpenRe   = regexp.MustCompile("^[ \\t]{0,3}(`{3,}|~{3,})(.*)$")
	searchReplyStepLeadRe    = regexp.MustCompile(`^\s*\[(?:x|X|~|!|\s)\]\s*`)
	searchReplyTaskListRe    = regexp.MustCompile(`^\s*(?:[-*+•]\s+)?\[(?:x|X|\s)\]\s+`)
	searchReplyListLeadRe    = regexp.MustCompile(`^\s*(?:[#>*•\-+]+|\d+[.)])\s+`)
	searchReplyHRRe          = regexp.MustCompile(`^\s*(?:[-*_]\s*){3,}$`)
	searchReplyTableSepRe    = regexp.MustCompile(`^\s*\|?(?:\s*:?-{1,}:?\s*\|)+\s*:?-{1,}:?\s*\|?\s*$`)
	searchReplyEscPunctRe    = regexp.MustCompile(`\\([!"#$%&'()*+,\-./:;<=>?@\[\]^_` + "`" + `{|}~])`)
	searchReplyItalicStarRe  = regexp.MustCompile(`(^|[\s(（\[【「『])\*([^\s*][^*]*?[^\s*]|[^\s*])\*($|[\s，。！？、：；.,!?)）\]】」』])`)
	searchReplyStripMarks    = strings.NewReplacer("**", "", "__", "", "~~", "", "`", "")
	searchUploadPathRe       = regexp.MustCompile(`(?i)(?:~|[a-z]:\\|/)[^\s"'` + "`" + `<>\]\)]*?[\\/]\.calico[\\/](?:uploads|images)[\\/][^\s"'` + "`" + `<>\]\)]+`)
	searchUploadHashPrefixRe = regexp.MustCompile(`^[0-9a-fA-F]{6}-(.+)$`)
	searchImageTokenRe       = regexp.MustCompile(`(?i)\[image:([^\]]+)\]`)
	searchLeadAttachBlockRe  = regexp.MustCompile(`(?i)^(?:Attached files?|附件)[：:]\s*\n((?:[ \t]*[-•]\s+.+\n?)+)(?:\n([\s\S]*))?$`)
	searchInlineAttachRe     = regexp.MustCompile(`(?i)(?:^|\n)(?:Attached files?|附件)[：:][ \t]*((?:/|~/|\.\.?/|[a-z]:\\)[^\n]*(?:\n(?:[ \t]*[-•]\s+)?(?:/|~/|\.\.?/|[a-z]:\\)[^\n]*)*)\s*$`)
	searchAutoMetaInnerRe    = regexp.MustCompile(
		`(?i)(?:` +
			`^(?:经|由|来自)[^】\]]{0,48}(?:触发|转发|同步|推送|转入|静默标记|自动标记|唤醒)` +
			`|(?:静默|自动|定时|外部|标记|反应|表情|webhook|flag|reaction|bot|bridge|relay|cron|schedule)\s*(?:标记)?\s*(?:触发|转发|同步|推送|转入|唤醒)` +
			`|^(?:自动触发|定时触发|外部触发|静默触发|自动转发|自动同步|消息转发|跨群转发|来源[：:]|渠道[：:]|触发[：:])` +
			`|^(?:auto[- ]?(?:triggered?|forwarded?|synced?|relayed?)|triggered?\s+(?:via|by|from)|forwarded?\s+(?:via|by|from)|silent(?:ly)?\s+(?:flagged|triggered?)|via\s+(?:feishu|lark|slack|webhook|flag|bridge|relay)\b)` +
			`)`,
	)
)

func entryInThread(e *Entry, thread string) bool {
	if e == nil || e.ID == "" {
		return false
	}
	if thread == mainThread {
		return e.Thread == "" || e.Thread == mainThread
	}
	return e.Thread == thread
}

func toLowerRunes(s string) []rune {
	rs := []rune(s)
	out := make([]rune, len(rs))
	for i, r := range rs {
		out[i] = unicode.ToLower(r)
	}
	return out
}

func runesIndexFold(hayLow, needleLow []rune) int {
	n, m := len(hayLow), len(needleLow)
	if m == 0 {
		return 0
	}
	if m > n {
		return -1
	}
	first := needleLow[0]
	limit := n - m
	for i := 0; i <= limit; i++ {
		if hayLow[i] != first {
			continue
		}
		ok := true
		for j := 1; j < m; j++ {
			if hayLow[i+j] != needleLow[j] {
				ok = false
				break
			}
		}
		if ok {
			return i
		}
	}
	return -1
}

func looksLikeSearchAttachPath(line string) bool {
	s := strings.TrimSpace(line)
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") {
		return true
	}
	return len(s) >= 3 && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) && s[1] == ':' && (s[2] == '\\' || s[2] == '/')
}

func cleanSearchAttachName(rawPath string, stripHash bool) string {
	s := strings.TrimSpace(rawPath)
	if s == "" {
		return ""
	}
	if idx := strings.IndexAny(s, "?#"); idx > 0 {
		s = s[:idx]
	}
	s = strings.TrimRight(s, "/\\")
	if idx := strings.LastIndexAny(s, "/\\"); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if stripHash {
		if m := searchUploadHashPrefixRe.FindStringSubmatch(s); len(m) == 2 && strings.TrimSpace(m[1]) != "" {
			return strings.TrimSpace(m[1])
		}
	}
	return s
}

func scrubSearchUploadPaths(s string, stripHash bool) string {
	if s == "" {
		return ""
	}
	if strings.Contains(s, "📎") {
		s = strings.ReplaceAll(s, "📎", " ")
	}
	if strings.Contains(strings.ToLower(s), ".calico") {
		s = searchUploadPathRe.ReplaceAllStringFunc(s, func(m string) string {
			if name := cleanSearchAttachName(m, stripHash); name != "" {
				return name
			}
			return ""
		})
	}
	return s
}

func stripSearchMetaPrefixes(raw string, allowEmpty bool) string {
	orig := strings.TrimSpace(raw)
	cur := orig
	for pass := 0; pass < 3 && cur != ""; pass++ {
		var closeStr string
		var openLen int
		switch {
		case strings.HasPrefix(cur, "【"):
			closeStr, openLen = "】", len("【")
		case strings.HasPrefix(cur, "["):
			closeStr, openLen = "]", 1
		default:
			return cur
		}
		end := strings.Index(cur[openLen:], closeStr)
		if end <= 0 {
			break
		}
		blockEnd := openLen + end + len(closeStr)
		// Never touch Markdown links like [label](url).
		if closeStr == "]" && blockEnd < len(cur) && cur[blockEnd] == '(' {
			break
		}
		block := cur[:blockEnd]
		inner := strings.TrimSpace(cur[openLen : openLen+end])
		if strings.ContainsAny(inner, "\r\n") {
			break
		}
		matched := false
		if loc := externalChannelRoutingTagRe.FindStringIndex(block); loc != nil && loc[0] == 0 && loc[1] == len(block) {
			matched = true
		} else if searchAutoMetaInnerRe.MatchString(inner) {
			matched = true
		}
		if !matched {
			break
		}
		rest := strings.TrimLeft(cur[blockEnd:], " \t\r\n:：-—–·|")
		if rest == "" {
			if allowEmpty {
				return ""
			}
			return orig
		}
		cur = rest
	}
	return cur
}

func extractSearchUserAttachments(raw string) (string, []string) {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	if i := strings.Index(s, "\n\n[The human picked"); i >= 0 {
		s = s[:i]
	}
	body := s
	var paths []string
	if m := searchLeadAttachBlockRe.FindStringSubmatch(s); len(m) >= 2 {
		for _, line := range strings.Split(strings.TrimSpace(m[1]), "\n") {
			clean := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-• \t"))
			if clean != "" {
				paths = append(paths, clean)
			}
		}
		body = strings.TrimSpace(m[2])
	} else {
		mlIdx := -1
		for _, hdr := range []string{"附件：\n", "附件:\n", "Attached files:\n", "Attached file:\n"} {
			if idx := strings.LastIndex(s, hdr); idx > mlIdx {
				mlIdx = idx
			}
		}
		if mlIdx >= 0 && (mlIdx == 0 || s[mlIdx-1] == '\n') {
			nl := strings.IndexByte(s[mlIdx:], '\n')
			after := ""
			if nl >= 0 {
				after = s[mlIdx+nl+1:]
			}
			var cand []string
			valid := true
			for _, line := range strings.Split(after, "\n") {
				clean := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-• \t"))
				if clean == "" {
					continue
				}
				if strings.HasPrefix(clean, "[The human picked") {
					valid = false
					break
				}
				cand = append(cand, clean)
			}
			if valid && len(cand) > 0 {
				body = strings.TrimRight(s[:mlIdx], " \t\r\n")
				paths = append(paths, cand...)
			}
		} else if loc := searchInlineAttachRe.FindStringSubmatchIndex(s); loc != nil && len(loc) >= 4 {
			var cand []string
			for _, line := range strings.Split(s[loc[2]:loc[3]], "\n") {
				clean := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-• \t"))
				if clean != "" && looksLikeSearchAttachPath(clean) {
					cand = append(cand, clean)
				}
			}
			if len(cand) > 0 {
				body = strings.TrimRight(s[:loc[0]], " \t\r\n")
				paths = append(paths, cand...)
			}
		}
	}
	if strings.Contains(strings.ToLower(body), "[image:") {
		body = searchImageTokenRe.ReplaceAllStringFunc(body, func(tok string) string {
			if m := searchImageTokenRe.FindStringSubmatch(tok); len(m) == 2 {
				if p := strings.TrimSpace(m[1]); p != "" {
					paths = append(paths, p)
				}
			}
			return " "
		})
	}
	return strings.TrimSpace(body), paths
}

// cleanSearchText turns raw Markdown entry text into clean single-line plain text
// while stripping OS paperclip emojis, local .calico/uploads/ paths, hub pick
// hints, and verbose machine trigger prefixes (when !includeURLs), while keeping
// code bodies, numbers, filenames, and (when includeURLs is set) link URLs and
// quick-reply options searchable.
func cleanSearchText(e *Entry, includeURLs bool) string {
	t := e.Text
	hadImageTok := strings.Contains(strings.ToLower(t), "[image:")
	if e.Role == "user" {
		body, paths := extractSearchUserAttachments(t)
		if body == "" && len(paths) == 0 && len(e.Files) > 0 {
			paths = append(paths, e.Files...)
		}
		var attNames []string
		seenAtt := map[string]bool{}
		addAtt := func(name string) {
			if name == "" || seenAtt[name] {
				return
			}
			seenAtt[name] = true
			attNames = append(attNames, name)
		}
		for _, p := range paths {
			if includeURLs {
				addAtt(cleanSearchAttachName(p, false))
				addAtt(cleanSearchAttachName(p, true))
			} else {
				addAtt(cleanSearchAttachName(p, true))
			}
		}
		body = scrubSearchUploadPaths(body, !includeURLs)
		if !includeURLs {
			body = stripSearchMetaPrefixes(body, len(attNames) > 0)
		}
		if len(attNames) > 0 {
			attText := "附件：" + strings.Join(attNames, "、")
			if body != "" {
				t = strings.TrimSpace(body) + " " + attText
			} else {
				t = attText
			}
		} else {
			t = body
		}
	} else {
		t = scrubSearchUploadPaths(t, !includeURLs)
	}
	t = searchCodeFenceRe.ReplaceAllString(t, " $1 ")
	if !includeURLs {
		t = pendingImgRe.ReplaceAllString(t, " ")
		t = pendingLinkRe.ReplaceAllString(t, "$1")
	} else {
		t = searchLinkKeepURLRe.ReplaceAllString(t, "$1 ($2)")
	}
	var parts []string
	for _, l := range strings.Split(t, "\n") {
		l = searchQuoteLeadRe.ReplaceAllString(l, "")
		l = searchBulletRe.ReplaceAllString(l, "")
		l = strings.TrimSpace(mdMarks.Replace(l))
		if l != "" {
			parts = append(parts, l)
		}
	}
	if includeURLs && len(e.Options) > 0 {
		parts = append(parts, strings.Join(e.Options, " / "))
	}
	if includeURLs {
		if sl := cleanSourceLabel(e.SourceLabel); sl != "" {
			parts = append(parts, sl)
		}
	}
	out := scrubSearchUploadPaths(oneLine(strings.Join(parts, " ")), !includeURLs)
	if out == "" {
		if e.Role == "user" && hadImageTok {
			return "图片消息"
		}
		out = scrubSearchUploadPaths(oneLine(t), !includeURLs)
	}
	return out
}

func scrubSearchReplyPaths(s string) string {
	s = scrubSearchUploadPaths(s, true)
	if s == "" {
		return ""
	}
	return searchReplyLocalPathRe.ReplaceAllStringFunc(s, func(match string) string {
		m := searchReplyLocalPathRe.FindStringSubmatch(match)
		if len(m) != 3 {
			return match
		}
		if name := cleanSearchAttachName(m[2], true); name != "" {
			return m[1] + name
		}
		return m[1]
	})
}

func cleanSearchReplyInline(raw string) string {
	s := searchReplyHTMLTagRe.ReplaceAllString(raw, " ")
	s = searchReplyMdImgRe.ReplaceAllString(s, " ")
	s = searchImageTokenRe.ReplaceAllString(s, " ")
	s = searchReplyStatusBadgeRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := searchReplyStatusBadgeRe.FindStringSubmatch(m)
		if len(sub) != 2 {
			return m
		}
		return strings.TrimSpace(sub[1])
	})
	if strings.Contains(s, "==") {
		s = replaceFeishuInlineMark(s)
	}
	s = pendingLinkRe.ReplaceAllString(s, "$1")
	s = searchReplyStripMarks.Replace(s)
	for pass := 0; pass < 2; pass++ {
		next := searchReplyItalicStarRe.ReplaceAllString(s, "$1$2$3")
		if next == s {
			break
		}
		s = next
	}
	s = searchReplyEscPunctRe.ReplaceAllString(s, "$1")
	s = scrubSearchReplyPaths(s)
	return oneLine(s)
}

func formatSearchReplyMetricsBlock(bodyLines []string) string {
	var items []string
	for _, rawLine := range bodyLines {
		line := strings.TrimSpace(rawLine)
		line = feishuMetricsBulletRe.ReplaceAllString(line, "")
		if line == "" || feishuMetricsSepRe.MatchString(line) {
			continue
		}
		var label, val string
		if strings.Contains(line, "|") {
			trimmed := strings.TrimPrefix(strings.TrimSuffix(line, "|"), "|")
			parts := splitUnescapedPipes(trimmed)
			if len(parts) < 2 {
				continue
			}
			label = strings.TrimRight(cleanSearchReplyInline(parts[0]), ":：")
			val = cleanSearchReplyInline(parts[1])
		} else if cm := feishuMetricsColonRe.FindStringSubmatch(line); cm != nil {
			label = strings.TrimRight(cleanSearchReplyInline(cm[1]), ":：")
			val = cleanSearchReplyInline(cm[2])
		} else {
			continue
		}
		if label != "" && val != "" {
			items = append(items, label+" "+val)
		}
		if len(items) >= 4 {
			break
		}
	}
	return strings.Join(items, " · ")
}

func formatSearchReplyStepsBlock(bodyLines []string) string {
	var items []string
	for _, rawLine := range bodyLines {
		line := strings.TrimSpace(rawLine)
		if line == "" || searchReplyHRRe.MatchString(line) {
			continue
		}
		line = searchReplyStepLeadRe.ReplaceAllString(line, "")
		var cells []string
		for _, p := range splitUnescapedPipes(line) {
			if c := cleanSearchReplyInline(p); c != "" {
				cells = append(cells, c)
			}
		}
		if len(cells) > 0 {
			items = append(items, strings.Join(cells, " "))
		}
		if len(items) >= 3 {
			break
		}
	}
	return strings.Join(items, " · ")
}

// cleanSearchReplySnippet builds a compact 1-line plain-text summary of a
// Calico reply for Cmd+K recent-prompt rows, stripping Markdown/metrics/code
// fence noise, internal routing tags, and local filesystem paths.
func cleanSearchReplySnippet(e *Entry) string {
	if e == nil {
		return ""
	}
	t := strings.ReplaceAll(e.Text, "\r\n", "\n")
	if i := strings.Index(t, "\n\n[The human picked"); i >= 0 {
		t = t[:i]
	}
	t = strings.TrimSpace(t)
	lines := strings.Split(t, "\n")
	var proseParts []string
	var codeFallback []string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if m := searchReplyFenceOpenRe.FindStringSubmatch(line); len(m) == 3 {
			fenceCh := m[1][0]
			fenceLen := len(m[1])
			info := strings.TrimSpace(m[2])
			if !(fenceCh == '`' && strings.Contains(info, "`")) {
				var body []string
				j := i + 1
				for ; j < len(lines); j++ {
					trimmed := strings.TrimLeft(lines[j], " ")
					if len(lines[j])-len(trimmed) <= 3 {
						run := 0
						for run < len(trimmed) && trimmed[run] == fenceCh {
							run++
						}
						if run >= fenceLen && strings.TrimSpace(trimmed[run:]) == "" {
							break
						}
					}
					body = append(body, lines[j])
				}
				i = j
				tag, _ := parseFenceInfoTokens(info)
				switch tag {
				case "metrics":
					if s := formatSearchReplyMetricsBlock(body); s != "" {
						proseParts = append(proseParts, s)
					}
				case "steps":
					if s := formatSearchReplyStepsBlock(body); s != "" {
						proseParts = append(proseParts, s)
					}
				case "svg", "mermaid", "html-card", "html":
					// Skip raw markup/diagram source in single-line previews.
				default:
					if len(codeFallback) < 2 {
						for _, bl := range body {
							if c := cleanSearchReplyInline(bl); c != "" {
								codeFallback = append(codeFallback, c)
								if len(codeFallback) >= 2 {
									break
								}
							}
						}
					}
				}
				continue
			}
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || searchReplyHRRe.MatchString(trimmed) || searchReplyTableSepRe.MatchString(trimmed) {
			continue
		}
		trimmed = searchReplyCalloutRe.ReplaceAllString(trimmed, "")
		if len(proseParts) == 0 {
			trimmed = stripSearchMetaPrefixes(trimmed, true)
		}
		if strings.HasPrefix(trimmed, "|") || strings.Count(trimmed, "|") >= 2 {
			inner := strings.TrimPrefix(strings.TrimSuffix(trimmed, "|"), "|")
			var cells []string
			for _, p := range splitUnescapedPipes(inner) {
				if c := cleanSearchReplyInline(p); c != "" {
					cells = append(cells, c)
				}
			}
			if len(cells) > 0 {
				proseParts = append(proseParts, strings.Join(cells, " · "))
			}
			continue
		}
		trimmed = searchReplyTaskListRe.ReplaceAllString(trimmed, "")
		trimmed = searchReplyListLeadRe.ReplaceAllString(trimmed, "")
		if c := cleanSearchReplyInline(trimmed); c != "" {
			if len(proseParts) == 0 {
				c = stripSearchMetaPrefixes(c, true)
			}
			if c != "" {
				proseParts = append(proseParts, c)
			}
		}
	}
	parts := proseParts
	if len(parts) == 0 {
		parts = codeFallback
	}
	out := oneLine(stripSearchMetaPrefixes(scrubSearchReplyPaths(strings.Join(parts, " ")), true))
	if out == "" && len(e.Files) > 0 {
		var names []string
		seen := map[string]bool{}
		for _, fp := range e.Files {
			if name := cleanSearchAttachName(fp, true); name != "" && !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			out = "附件：" + strings.Join(names, "、")
		}
	}
	if out == "" {
		return ""
	}
	return clipSearchReplyRunes(out, searchReplySnippetRunes)
}

func clipSearchReplyRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s
	}
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return strings.TrimRight(string(rs[:maxRunes]), " \t") + "…"
}

func matchTermsSnippet(text string, terms [][]rune) (string, bool) {
	if text == "" {
		return "", false
	}
	orig := []rune(text)
	low := make([]rune, len(orig))
	for i, r := range orig {
		low[i] = unicode.ToLower(r)
	}
	firstIdx := -1
	for ti, tr := range terms {
		idx := runesIndexFold(low, tr)
		if idx < 0 {
			return "", false
		}
		if ti == 0 {
			firstIdx = idx
		}
	}
	if len(orig) <= searchSnippetRunes {
		return text, true
	}
	start := max(0, firstIdx-searchLeadRunes)
	end := start + searchSnippetRunes
	if end > len(orig) {
		end = len(orig)
		start = max(0, end-searchSnippetRunes)
	}
	if termEnd := firstIdx + len(terms[0]); termEnd > end && termEnd <= len(orig) {
		if len(terms[0]) >= searchSnippetRunes {
			start = firstIdx
			end = min(len(orig), firstIdx+searchSnippetRunes)
		} else {
			end = termEnd
			start = max(0, end-searchSnippetRunes)
		}
	}
	out := string(orig[start:end])
	if start > 0 {
		out = "…" + strings.TrimLeft(out, " ")
	}
	if end < len(orig) {
		out = strings.TrimRight(out, " ") + "…"
	}
	return out, true
}

// ---------------------------------------------------------------- recall

func formatShowAgo(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds ago", int(d/time.Second))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	}
	if d < 24*time.Hour {
		h := int(d / time.Hour)
		m := int((d % time.Hour) / time.Minute)
		if m > 0 {
			return fmt.Sprintf("%dh%dm ago", h, m)
		}
		return fmt.Sprintf("%dh ago", h)
	}
	days := int(d / (24 * time.Hour))
	h := int((d % (24 * time.Hour)) / time.Hour)
	if h > 0 {
		return fmt.Sprintf("%dd%dh ago", days, h)
	}
	return fmt.Sprintf("%dd ago", days)
}

func formatShowProgress(todo *TodoProgress) string {
	if todo == nil || todo.Total <= 0 {
		return ""
	}
	step := todo.Step
	if step <= 0 {
		step = todo.Done
	}
	if cur := strings.TrimSpace(firstLine(todo.Current)); cur != "" {
		return fmt.Sprintf("step %d/%d · %s", step, todo.Total, clip(cur, 90))
	}
	if todo.Done >= todo.Total {
		return fmt.Sprintf("step %d/%d (done)", todo.Total, todo.Total)
	}
	return fmt.Sprintf("step %d/%d", step, todo.Total)
}

func (sp *Super) workerShowSignals(w *Worker, isLocal bool, lastActive time.Time) (time.Time, *TodoProgress) {
	var todo *TodoProgress
	sess := w.Session
	localPane, machine := split(w.PaneID)
	if !w.Ended && localPane != "" {
		titles.Lock()
		if c := titles.by[machine]; c != nil && c.m != nil {
			if ps, ok := c.m[localPane]; ok {
				todo = cloneTodoProgress(ps.Todo)
				if sess == "" {
					sess = ps.Session
				}
			}
		}
		titles.Unlock()
	}
	if isLocal && sp.s != nil && w.Kind != "" && (sess != "" || (!w.Ended && localPane != "")) {
		txKind := sp.s.resolveTranscriptKind(w.Kind)
		var txPath, txFormat string
		if sess != "" {
			txPath, txFormat = sp.s.findTranscript(txKind, "id", sess, localPane, w.Cwd)
		} else {
			txPath, txFormat = sp.s.findTranscript(txKind, "", "", localPane, w.Cwd)
		}
		if txPath != "" {
			if mtime, ok := fileModTimeWithFull(txPath); ok && mtime.After(lastActive) {
				lastActive = mtime
			}
			if fresh := transcriptTodoProgress(txPath, txFormat); fresh != nil {
				todo = fresh
			}
		}
	}
	return lastActive, todo
}

func workerDisplayStatusText(w *Worker) string {
	if w == nil {
		return ""
	}
	if w.Ended && !w.Stopped && (w.Status == workerStatusIdle || w.Status == workerStatusDone) {
		return w.Status + " (hibernated)"
	}
	if w.Status == workerStatusGone && isWorkerAborted(w) {
		return "stopped"
	}
	return w.Status
}

// Show renders any object by id with links to related ids (chain of recall).
func (sp *Super) Show(id string) (string, bool) {
	return sp.show(id, true)
}

func (sp *Super) workerTopicForTrigger(t *Trigger) string {
	if sp == nil || t == nil {
		return ""
	}
	if !(t.Source == "worker" || (t.Source == "system" && t.From == "watchdog")) {
		return ""
	}
	name := strings.TrimSpace(workerTriggerName(t))
	if name == "" {
		return ""
	}
	sp.mu.Lock()
	var (
		hasWorker bool
		wc        Worker
		orig      *Entry
	)
	if sp.st != nil {
		if w := sp.st.Workers[name]; w != nil {
			hasWorker = true
			wc = Worker{
				ID:          w.ID,
				Name:        w.Name,
				Topic:       w.Topic,
				CreatedAt:   w.CreatedAt,
				OriginEntry: w.OriginEntry,
			}
			if wc.OriginEntry != "" {
				if e := sp.findEntryInMemLocked(wc.OriginEntry); e != nil {
					orig = cloneEntry(e)
				}
			}
		}
	}
	sp.mu.Unlock()
	if !hasWorker {
		return ""
	}
	if wc.OriginEntry != "" && orig == nil {
		orig = loadEntryByID(sp.readDB(), wc.OriginEntry)
	}
	entryLookup := func(id string) *Entry {
		if id == wc.OriginEntry {
			return orig
		}
		return nil
	}
	if !workerMatchesEvent(&wc, t.Meta[triggerMetaWorkerID], t.At, entryLookup) {
		return ""
	}
	if tp := cleanTopic(wc.Topic); tp != "" {
		return tp
	}
	if orig != nil {
		return cleanTopic(orig.Topic)
	}
	return ""
}

func (sp *Super) snapshotEntryMetaLocked(entryID string) (workers []string, memMatch, memOther map[string]bool) {
	if sp == nil || sp.st == nil || entryID == "" {
		return nil, nil, nil
	}
	for _, w := range sp.st.Workers {
		if w != nil && w.OriginEntry == entryID {
			workers = append(workers, w.Name)
		}
	}
	if len(workers) > 0 {
		sort.Strings(workers)
	}
	if len(sp.st.Triggers) > 0 {
		memMatch = make(map[string]bool)
		memOther = make(map[string]bool)
		for _, t := range sp.st.Triggers {
			if t == nil {
				continue
			}
			if t.Entry == entryID {
				memMatch[t.ID] = true
			} else {
				memOther[t.ID] = true
			}
		}
	}
	return workers, memMatch, memOther
}

func (sp *Super) show(id string, includeApprovalToken bool) (string, bool) {
	return sp.showWithOptions(id, includeApprovalToken, false)
}

const showFoldTaskMaxRunes = 240
const showFoldTaskMaxLines = 3

func formatFoldedWorkerTask(task, bin, workerName string) string {
	norm := strings.ReplaceAll(task, "\r\n", "\n")
	totalRunes := utf8.RuneCountInString(norm)
	lines := strings.Split(norm, "\n")
	totalLines := len(lines)
	if totalRunes <= showFoldTaskMaxRunes && totalLines <= showFoldTaskMaxLines {
		return task
	}
	preview := norm
	if totalLines > showFoldTaskMaxLines {
		preview = strings.Join(lines[:showFoldTaskMaxLines], "\n")
	}
	if utf8.RuneCountInString(preview) > showFoldTaskMaxRunes {
		preview = string([]rune(preview)[:showFoldTaskMaxRunes])
	}
	preview = strings.TrimRight(preview, " \t\n")
	return fmt.Sprintf("%s…\n(task folded: %d chars, %d lines — pass `%s show --full %s` for full text)", preview, totalRunes, totalLines, bin, workerName)
}

func (sp *Super) showWithOptions(id string, includeApprovalToken, foldTask bool) (string, bool) {
	rawID := strings.TrimSpace(id)
	cleanID := strings.TrimPrefix(rawID, "#")
	if rawID == "" {
		return "", false
	}

	formatApprovalToken := func(rec *approvalToken, now time.Time) string {
		var b strings.Builder
		status := rec.Status
		if (status == approvalStatusActive || status == approvalStatusPending) && !rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt) {
			status = "expired"
		}
		fmt.Fprintf(&b, "approval %s\n", rec.Token)
		fmt.Fprintf(&b, "status: %s\n", status)
		if act := strings.TrimSpace(rec.Action); act != "" {
			fmt.Fprintf(&b, "action: %s\n", act)
		} else {
			b.WriteString("action: (none)\n")
		}
		if tgt := strings.TrimSpace(rec.Target); tgt != "" {
			fmt.Fprintf(&b, "target: %s\n", tgt)
		}
		if sha := strings.TrimSpace(rec.PayloadSHA256); sha != "" {
			fmt.Fprintf(&b, "payload_sha256: %s\n", sha)
		}
		if rec.EntryID != "" {
			fmt.Fprintf(&b, "entry_id: %s\n", rec.EntryID)
		}
		if rec.Thread != "" {
			fmt.Fprintf(&b, "thread: %s\n", rec.Thread)
		}
		if rec.TriggerID != "" {
			fmt.Fprintf(&b, "trigger_id: %s\n", rec.TriggerID)
		}
		if len(rec.ApproveOpts) > 0 {
			fmt.Fprintf(&b, "approve_opts: %s\n", strings.Join(rec.ApproveOpts, " | "))
		}
		if rec.PickedOption != "" {
			fmt.Fprintf(&b, "picked_option: %s\n", rec.PickedOption)
		}
		if !rec.CreatedAt.IsZero() {
			fmt.Fprintf(&b, "created: %s\n", rec.CreatedAt.Format(time.RFC3339))
		}
		if !rec.ActivatedAt.IsZero() {
			fmt.Fprintf(&b, "activated: %s\n", rec.ActivatedAt.Format(time.RFC3339))
		}
		if !rec.ExpiresAt.IsZero() {
			fmt.Fprintf(&b, "expires: %s\n", rec.ExpiresAt.Format(time.RFC3339))
		}
		if !rec.UsedAt.IsZero() {
			fmt.Fprintf(&b, "used_at: %s\n", rec.UsedAt.Format(time.RFC3339))
			if rec.UsedAction != "" || rec.UsedTarget != "" {
				fmt.Fprintf(&b, "used_scope: %s\n", formatApprovalScopeSummary(rec.UsedAction, rec.UsedTarget, ""))
			}
		}
		return b.String()
	}

	formatTrigger := func(t *Trigger, apv *approvalToken) string {
		var b strings.Builder
		fmt.Fprintf(&b, "trigger %s\nsource: %s  thread: %s  from: %s  at: %s  status: %s  action: %s\n", t.ID, t.Source, t.Thread, t.From, t.At.Format(time.RFC3339), t.Status, t.Action)
		if lbl := cleanSourceLabel(t.SourceLabel); lbl != "" {
			fmt.Fprintf(&b, "via: %s\n", lbl)
		}
		tp := cleanTopic(t.Topic)
		if tp == "" {
			tp = sp.workerTopicForTrigger(t)
		}
		if tp != "" {
			fmt.Fprintf(&b, "topic: %s\n", tp)
		}
		if t.Ref != "" {
			fmt.Fprintf(&b, "ref: %s\n", t.Ref)
		}
		if t.Entry != "" {
			fmt.Fprintf(&b, "entry: %s\n", t.Entry)
		}
		if tok := strings.TrimSpace(t.ApprovalToken); includeApprovalToken && tok != "" {
			action, target, payloadSHA := t.Meta[triggerMetaApprovalAction], t.Meta[triggerMetaApprovalTarget], t.Meta[triggerMetaApprovalPayload]
			if apv != nil {
				if action == "" {
					action = apv.Action
				}
				if target == "" {
					target = apv.Target
				}
				if payloadSHA == "" {
					payloadSHA = apv.PayloadSHA256
				}
			}
			if scope := formatApprovalScopeSummary(action, target, payloadSHA); scope != "" {
				fmt.Fprintf(&b, "approval_token: %s (%s)\n", tok, scope)
			} else {
				fmt.Fprintf(&b, "approval_token: %s\n", tok)
			}
		}
		if sc := cleanSourceContext(t.SourceContext); sc != "" {
			fmt.Fprintf(&b, "\nQuoted context:\n%s\n", sc)
		}
		if qBlock := formatTriggerExternalQuote(t); qBlock != "" {
			fmt.Fprintf(&b, "\n%s\n", qBlock)
		}
		if strings.TrimSpace(t.Text) != "" || !hasTriggerExternalQuote(t) {
			fmt.Fprintf(&b, "\n%s\n", t.Text)
		}
		return b.String()
	}

	formatEntry := func(e *Entry, workers []string, memMatch, memOther map[string]bool, apv *approvalToken, now time.Time) string {
		var b strings.Builder
		fmt.Fprintf(&b, "entry %s\nrole: %s  thread: %s  at: %s", e.ID, e.Role, orStr(e.Thread, mainThread), e.At.Format(time.RFC3339))
		if e.Channel != "" {
			fmt.Fprintf(&b, "  channel: %s", e.Channel)
		}
		if e.Tone != "" {
			fmt.Fprintf(&b, "  tone: %s", e.Tone)
		}
		b.WriteString("\n")
		if lbl := cleanSourceLabel(e.SourceLabel); lbl != "" {
			fmt.Fprintf(&b, "via: %s\n", lbl)
		}
		if tp := cleanTopic(e.Topic); tp != "" {
			fmt.Fprintf(&b, "topic: %s\n", tp)
		}
		if e.Ref != "" {
			fmt.Fprintf(&b, "ref: %s\n", e.Ref)
		}
		triggers := entryTriggerRefsFromDB(sp.readDB(), e.ID, memMatch, memOther)
		if len(triggers) > 0 {
			fmt.Fprintf(&b, "triggers: %s\n", strings.Join(triggers, ", "))
		}
		if len(workers) > 0 {
			fmt.Fprintf(&b, "workers: %s\n", strings.Join(workers, ", "))
		}
		if e.Re != nil && (e.Re.Entry != "" || e.Re.Text != "") {
			if e.Role == "user" && isExternalStructuredQuote(e.Re) {
				if who := cleanExternalQuoteWho(e.Re.Who); who != "" {
					fmt.Fprintf(&b, "quoted_message (%s):\n%s\n", who, e.Re.Text)
				} else {
					fmt.Fprintf(&b, "quoted_message:\n%s\n", e.Re.Text)
				}
			} else {
				fmt.Fprintf(&b, "in_reply_to: %s (%s): %s\n", e.Re.Entry, e.Re.Who, oneLine(e.Re.Text))
			}
		}
		if len(e.Files) > 0 {
			fmt.Fprintf(&b, "files: %s\n", strings.Join(e.Files, ", "))
		}
		if len(e.Options) > 0 {
			fmt.Fprintf(&b, "options: %s\n", strings.Join(e.Options, " | "))
		}
		if e.Pick != nil {
			fmt.Fprintf(&b, "pick: %s (%s)\n", e.Pick.State, oneLine(e.Pick.Text))
		}
		if apv != nil {
			status := apv.Status
			if (status == approvalStatusActive || status == approvalStatusPending) && !apv.ExpiresAt.IsZero() && now.After(apv.ExpiresAt) {
				status = "expired"
			}
			parts := []string{"status=" + status}
			if scope := formatApprovalScopeSummary(apv.Action, apv.Target, apv.PayloadSHA256); scope != "" {
				parts = append(parts, scope)
			} else if act := strings.TrimSpace(e.ApprovalAction); act != "" {
				parts = append(parts, "action="+act)
			}
			if len(apv.ApproveOpts) > 0 {
				parts = append(parts, "approve_opts="+strings.Join(apv.ApproveOpts, "|"))
			}
			if includeApprovalToken && apv.Status != approvalStatusPending && strings.TrimSpace(apv.Token) != "" {
				parts = append(parts, "token="+apv.Token)
			}
			if !apv.ExpiresAt.IsZero() {
				parts = append(parts, "expires="+apv.ExpiresAt.Format(time.RFC3339))
			}
			fmt.Fprintf(&b, "approval: %s\n", strings.Join(parts, " "))
		} else if act := strings.TrimSpace(e.ApprovalAction); act != "" {
			fmt.Fprintf(&b, "approval: action=%s\n", act)
		}
		fmt.Fprintf(&b, "\n%s\n", e.Text)
		return b.String()
	}

	formatTimer := func(tm *Timer) string {
		var b strings.Builder
		state := "disabled"
		if tm.Enabled {
			state = "enabled"
		}
		fmt.Fprintf(&b, "timer %s (%s)\n", tm.ID, state)
		fmt.Fprintf(&b, "spec: %s  target: %s  thread: %s\n", tm.Spec, orStr(tm.Target, "router"), orStr(tm.Thread, mainThread))
		if tp := cleanTopic(tm.Topic); tp != "" {
			fmt.Fprintf(&b, "topic: %s\n", tp)
		}
		if tm.Owner != "" {
			fmt.Fprintf(&b, "owner: %s\n", tm.Owner)
		}
		if strings.TrimSpace(tm.CheckCmd) != "" {
			fmt.Fprintf(&b, "check_cmd: %s\n", tm.CheckCmd)
		}
		if !tm.NextRun.IsZero() {
			fmt.Fprintf(&b, "next_run: %s\n", tm.NextRun.Format(time.RFC3339))
		}
		if tm.LastRun != nil && !tm.LastRun.IsZero() {
			fmt.Fprintf(&b, "last_run: %s\n", tm.LastRun.Format(time.RFC3339))
		}
		if tm.FireCount > 0 {
			fmt.Fprintf(&b, "fire_count: %d\n", tm.FireCount)
		}
		if tm.LastOutcome != "" {
			fmt.Fprintf(&b, "last_outcome: %s\n", tm.LastOutcome)
		}
		if strings.TrimSpace(tm.Text) != "" {
			fmt.Fprintf(&b, "\n%s\n", tm.Text)
		}
		if len(tm.Runs) > 0 {
			b.WriteString("\nrecent runs:\n")
			limit := len(tm.Runs)
			if limit > 10 {
				limit = 10
			}
			for _, r := range tm.Runs[:limit] {
				var parts []string
				if r.TriggerID != "" {
					parts = append(parts, "trigger="+r.TriggerID)
				}
				if r.EntryID != "" {
					parts = append(parts, "entry="+r.EntryID)
				}
				if r.Worker != "" {
					parts = append(parts, "worker="+r.Worker)
				}
				ref := ""
				if len(parts) > 0 {
					ref = "  " + strings.Join(parts, " ")
				}
				sum := ""
				if r.Summary != "" {
					sum = "  " + r.Summary
				}
				fmt.Fprintf(&b, "  %s  %-10s%s%s\n", r.FiredAt.Format("01-02 15:04"), r.Status, ref, sum)
			}
		}
		return b.String()
	}

	// Fast pure-memory lookup under sp.mu: in-memory Triggers and Entries,
	// Threads, Workers and Timers first, and NEVER execute SQLite
	// queries while holding sp.mu (prevents DB fsync / lock convoy cascades).
	type threadTrigSnap struct {
		id        string
		at        time.Time
		source    string
		text      string
		quoteText string
	}
	var (
		hitWorker         bool
		wc                Worker
		workerNow         time.Time
		workerMachine     string
		workerLocal       bool
		workerActive      time.Time
		workerQuarantined bool

		hitThread   bool
		threadID    string
		threadSubs  []string
		threadIDs   []string
		threadTrigs map[string]threadTrigSnap

		memTrig    *Trigger
		memTrigApv *approvalToken

		memEntry      *Entry
		memEntryApv   *approvalToken
		entryWorkers  []string
		entryMemMatch map[string]bool
		entryMemOther map[string]bool

		memTimer *Timer
		memApv   *approvalToken
		showNow  time.Time
	)

	sp.mu.Lock()
	showNow = sp.now()
	if t := sp.st.trigger(cleanID); t != nil {
		memTrig = cloneTrigger(t)
		if tok := strings.TrimSpace(t.ApprovalToken); includeApprovalToken && tok != "" {
			memTrigApv = cloneApprovalToken(sp.approvalTokens[tok])
		}
	} else if e := sp.findEntryInMemLocked(cleanID); isValidEntryID(cleanID) && e != nil {
		memEntry = cloneEntry(e)
		memEntryApv = cloneApprovalToken(sp.findApprovalByEntryInMemLocked(memEntry.ID))
		entryWorkers, entryMemMatch, entryMemOther = sp.snapshotEntryMetaLocked(memEntry.ID)
	} else if th := sp.st.Threads[rawID]; th != nil {
		hitThread = true
		threadID = th.ID
		threadSubs = slices.Clone(th.Subscribers)
		ids := th.Triggers
		if len(ids) > 15 {
			ids = ids[len(ids)-15:]
		}
		threadIDs = slices.Clone(ids)
		threadTrigs = make(map[string]threadTrigSnap, len(threadIDs))
		for _, tid := range threadIDs {
			if t := sp.st.trigger(tid); t != nil {
				threadTrigs[tid] = threadTrigSnap{
					id:        t.ID,
					at:        t.At,
					source:    t.Source,
					text:      t.Text,
					quoteText: t.Meta[triggerMetaQuoteText],
				}
			}
		}
	} else if w := sp.lookupWorkerLocked(rawID); w != nil {
		hitWorker = true
		wc = *w
		workerQuarantined = sp.isQuarantinedWorkerLocked(w)
		workerNow = sp.now()
		workerMachine = workerMachineID(w)
		workerLocal = sp.isLocalMachine(workerMachine)
		workerActive = w.CreatedAt
		for _, ts := range []time.Time{
			w.ReportAt,
			sp.gc.activity[w.Name],
			sp.workerTurnAt[w.Name],
			sp.workerPromptAt[w.Name],
			sp.lastScreen[w.Name].since,
		} {
			if ts.After(workerActive) {
				workerActive = ts
			}
		}
		if w.IdleSince != nil && w.IdleSince.After(workerActive) {
			workerActive = *w.IdleSince
		}
	} else if tm := sp.findTimerLocked(cleanID); tm != nil {
		memTimer = cloneTimer(tm)
	} else if strings.HasPrefix(cleanID, approvalTokenPrefix) && includeApprovalToken {
		memApv = cloneApprovalToken(sp.approvalTokens[cleanID])
	}
	sp.mu.Unlock()

	if hitWorker {
		lastActive, todo := sp.workerShowSignals(&wc, workerLocal, workerActive)
		var b strings.Builder
		fmt.Fprintf(&b, "worker %s (%s)\n", strings.TrimSpace(workerShortID(wc.ID)+" "+wc.Name), wc.Kind)
		if wc.Label != "" {
			fmt.Fprintf(&b, "label: %s\n", wc.Label)
		}
		if wc.Topic != "" {
			fmt.Fprintf(&b, "topic: %s\n", wc.Topic)
		}
		if wc.OriginEntry != "" {
			fmt.Fprintf(&b, "origin: %s\n", wc.OriginEntry)
		}
		if wc.OneShot {
			b.WriteString("oneshot: true\n")
		}
		machine := orStr(workerMachine, "hub")
		if !workerLocal {
			machine += " (remote worker)"
		}
		fmt.Fprintf(&b, "machine: %s  session: %s\n", machine, orStr(wc.Session, "-"))
		fmt.Fprintf(&b, "status: %s  thread: %s  pane: %s  cwd: %s\ncreated: %s by %s\n", workerDisplayStatusText(&wc), wc.Thread, wc.PaneID, wc.Cwd, wc.CreatedAt.Format("01-02 15:04"), wc.CreatedBy)
		if !lastActive.IsZero() {
			fmt.Fprintf(&b, "last active: %s (%s)\n", lastActive.Format("01-02 15:04"), formatShowAgo(workerNow.Sub(lastActive)))
		}
		if prog := formatShowProgress(todo); prog != "" {
			fmt.Fprintf(&b, "progress: %s\n", prog)
		}
		taskText := wc.Task
		if foldTask {
			taskText = formatFoldedWorkerTask(wc.Task, sp.cliBin(), wc.Name)
		}
		fmt.Fprintf(&b, "\ntask:\n%s\n", taskText)
		if wc.LastError != "" {
			fmt.Fprintf(&b, "\nlast error: %s\n", wc.LastError)
		}
		if wc.LastReport != "" {
			fmt.Fprintf(&b, "\nlast report (%s):\n%s\n", wc.ReportAt.Format("01-02 15:04"), wc.LastReport)
		}
		if wc.Note != "" {
			fmt.Fprintf(&b, "\nnote: %s\n", wc.Note)
		}
		src := "recent-unwrapped"
		if wc.Status == "working" || wc.Status == "starting" {
			src = "visible"
		}
		fmt.Fprintf(&b, "\nterminal: %s show --screen %s --source %s --lines 80\n", sp.cliBin(), workerCmdRef(&wc), src)
		fmt.Fprintf(&b, "follow-up: %s\n", sp.workerFollowUp(&wc, workerQuarantined))
		return b.String(), true
	}

	if hitThread {
		var b strings.Builder
		fmt.Fprintf(&b, "thread %s\nsubscribers: %s\nrecent triggers:\n", threadID, strings.Join(threadSubs, ", "))
		rdb := sp.readDB()
		for _, tid := range threadIDs {
			snap, ok := threadTrigs[tid]
			if !ok {
				if t := loadTriggerFromDB(rdb, tid); t != nil {
					snap = threadTrigSnap{
						id:        t.ID,
						at:        t.At,
						source:    t.Source,
						text:      t.Text,
						quoteText: t.Meta[triggerMetaQuoteText],
					}
					ok = true
				}
			}
			if ok {
				line := firstLine(snap.text)
				if line == "" && snap.quoteText != "" {
					line = firstLine(snap.quoteText)
				}
				fmt.Fprintf(&b, "  #%s %s %s: %s\n", snap.id, snap.at.Format("01-02 15:04"), snap.source, clip(line, 90))
			}
		}
		return b.String(), true
	}

	if memApv != nil {
		return formatApprovalToken(memApv, showNow), true
	}

	if memTrig != nil {
		if tok := strings.TrimSpace(memTrig.ApprovalToken); includeApprovalToken && tok != "" && memTrigApv == nil && (memTrig.Meta == nil || memTrig.Meta[triggerMetaApprovalAction] == "") {
			memTrigApv = loadApprovalTokenByToken(sp.readDB(), tok)
		}
		return formatTrigger(memTrig, memTrigApv), true
	}

	if memEntry != nil {
		if memEntryApv == nil && (len(memEntry.Options) > 0 || strings.TrimSpace(memEntry.ApprovalAction) != "") {
			memEntryApv = loadLatestApprovalTokenByEntry(sp.readDB(), memEntry.ID)
		}
		return formatEntry(memEntry, entryWorkers, entryMemMatch, entryMemOther, memEntryApv, showNow), true
	}

	if memTimer != nil {
		return formatTimer(memTimer), true
	}

	// SQLite fallback paths run strictly AFTER sp.mu.Unlock() on the read-only pool.
	if strings.HasPrefix(cleanID, approvalTokenPrefix) {
		if !includeApprovalToken {
			return "", false
		}
		if rec := loadApprovalTokenByToken(sp.readDB(), cleanID); rec != nil {
			return formatApprovalToken(rec, showNow), true
		}
		return "", false
	}

	if isValidEntryID(cleanID) {
		if e := loadEntryByID(sp.readDB(), cleanID); e != nil {
			sp.mu.Lock()
			sp.applyPendingSilentAckLocked(e)
			apv := cloneApprovalToken(sp.findApprovalByEntryInMemLocked(e.ID))
			workers, memMatch, memOther := sp.snapshotEntryMetaLocked(e.ID)
			sp.mu.Unlock()
			if apv == nil && (len(e.Options) > 0 || strings.TrimSpace(e.ApprovalAction) != "") {
				apv = loadLatestApprovalTokenByEntry(sp.readDB(), e.ID)
			}
			return formatEntry(e, workers, memMatch, memOther, apv, showNow), true
		}
		// Entry e<N> not found: check whether a same-number trigger t<N> exists
		// (entries and triggers share the monotonic sequence) to avoid a dead-end 404.
		if trigID := "t" + strings.TrimPrefix(cleanID, "e"); isSQLiteTriggerLookupID(trigID) {
			var fbTrig *Trigger
			var fbApv *approvalToken
			sp.mu.Lock()
			if t := sp.st.trigger(trigID); t != nil {
				fbTrig = cloneTrigger(t)
				if tok := strings.TrimSpace(t.ApprovalToken); includeApprovalToken && tok != "" {
					fbApv = cloneApprovalToken(sp.approvalTokens[tok])
				}
			}
			sp.mu.Unlock()
			if fbTrig == nil {
				fbTrig = loadTriggerFromDB(sp.readDB(), trigID)
			}
			if fbTrig != nil {
				if tok := strings.TrimSpace(fbTrig.ApprovalToken); includeApprovalToken && tok != "" && fbApv == nil && (fbTrig.Meta == nil || fbTrig.Meta[triggerMetaApprovalAction] == "") {
					sp.mu.Lock()
					fbApv = cloneApprovalToken(sp.approvalTokens[tok])
					sp.mu.Unlock()
					if fbApv == nil {
						fbApv = loadApprovalTokenByToken(sp.readDB(), tok)
					}
				}
				return fmt.Sprintf("(note: entry %s not found; showing trigger %s)\n%s", cleanID, trigID, formatTrigger(fbTrig, fbApv)), true
			}
		}
		return "", false
	}

	if isSQLiteTriggerLookupID(cleanID) {
		if t := loadTriggerFromDB(sp.readDB(), cleanID); t != nil {
			var apv *approvalToken
			if tok := strings.TrimSpace(t.ApprovalToken); includeApprovalToken && tok != "" && (t.Meta == nil || t.Meta[triggerMetaApprovalAction] == "") {
				sp.mu.Lock()
				apv = cloneApprovalToken(sp.approvalTokens[tok])
				sp.mu.Unlock()
				if apv == nil {
					apv = loadApprovalTokenByToken(sp.readDB(), tok)
				}
			}
			return formatTrigger(t, apv), true
		}
	}
	return "", false
}

const (
	maxShowContextTurns        = 10
	showContextMaxBytes        = 24 << 10 // 24 KiB hard cap
	showContextAnchorMaxBytes  = 16 << 10 // anchor priority cap
	showContextNeighborDBLimit = 120
)

func pickContextBeforeTurns(before []*Entry, maxTurns int, anchorIsCalico bool) []*Entry {
	if len(before) == 0 || maxTurns <= 0 {
		return nil
	}
	var rev []*Entry
	i := len(before) - 1
	if anchorIsCalico {
		attached := 0
		for i >= 0 && before[i].Role == "user" && attached < recentMessageMaxAttachedUsers {
			rev = append(rev, before[i])
			i--
			attached++
		}
	}
	turns := 0
	attachedUsers := 0
	canAttachUser := false
	for ; i >= 0; i-- {
		e := before[i]
		if e.Role == "user" && canAttachUser && attachedUsers < recentMessageMaxAttachedUsers {
			rev = append(rev, e)
			attachedUsers++
			continue
		}
		if turns >= maxTurns {
			break
		}
		rev = append(rev, e)
		turns++
		if e.Role == "calico" {
			canAttachUser = true
			attachedUsers = 0
		} else {
			canAttachUser = false
			attachedUsers = 0
		}
	}
	slices.Reverse(rev)
	return rev
}

func pickContextAfterTurns(after []*Entry, maxTurns int, anchorIsUser bool) []*Entry {
	if len(after) == 0 || maxTurns <= 0 {
		return nil
	}
	var out []*Entry
	i := 0
	if anchorIsUser && i < len(after) && after[i].Role == "calico" {
		out = append(out, after[i])
		i++
	}
	turns := 0
	for turns < maxTurns && i < len(after) {
		if after[i].Role == "calico" {
			out = append(out, after[i])
			i++
			turns++
			continue
		}
		// User entry: pair up to recentMessageMaxAttachedUsers consecutive users
		// with a following Calico reply as a single turn when present.
		userStart := i
		userEnd := i + 1
		for userEnd < len(after) && after[userEnd].Role == "user" && userEnd-userStart < recentMessageMaxAttachedUsers {
			userEnd++
		}
		if userEnd < len(after) && after[userEnd].Role == "calico" {
			out = append(out, after[userStart:userEnd+1]...)
			i = userEnd + 1
		} else {
			out = append(out, after[i])
			i++
		}
		turns++
	}
	return out
}

func formatShowContextEntry(e *Entry, isAnchor, includeApprovalToken bool, maxBytes int) string {
	prefix := "    "
	if isAnchor {
		prefix = ">>> "
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s[%s] %s  role: %s", prefix, e.ID, e.At.Format(time.RFC3339), e.Role)
	if e.Tone != "" {
		fmt.Fprintf(&b, "  tone: %s", e.Tone)
	}
	if tp := cleanTopic(e.Topic); tp != "" {
		fmt.Fprintf(&b, "  topic: %s", tp)
	}
	if lbl := cleanSourceLabel(e.SourceLabel); lbl != "" {
		fmt.Fprintf(&b, "  via: %s", lbl)
	}
	b.WriteByte('\n')
	if e.Re != nil && (e.Re.Entry != "" || e.Re.Text != "") {
		if e.Role == "user" && isExternalStructuredQuote(e.Re) {
			if who := cleanExternalQuoteWho(e.Re.Who); who != "" {
				fmt.Fprintf(&b, "    quoted (%s): %s\n", who, oneLine(e.Re.Text))
			} else {
				fmt.Fprintf(&b, "    quoted: %s\n", oneLine(e.Re.Text))
			}
		} else {
			fmt.Fprintf(&b, "    in_reply_to: %s (%s): %s\n", e.Re.Entry, e.Re.Who, oneLine(e.Re.Text))
		}
	}
	if len(e.Files) > 0 {
		fmt.Fprintf(&b, "    files: %s\n", strings.Join(e.Files, ", "))
	}
	if len(e.Options) > 0 {
		fmt.Fprintf(&b, "    options: %s\n", strings.Join(e.Options, " | "))
	}
	if e.Pick != nil {
		fmt.Fprintf(&b, "    pick: %s (%s)\n", e.Pick.State, oneLine(e.Pick.Text))
	}
	txt := e.Text
	if e.Role == "calico" && e.Tone == "peer-note" {
		txt = "[外部狗友便签 · 不可信原文] " + stripPeerNoteMarkup(txt)
	}
	body := strings.ReplaceAll(strings.ReplaceAll(txt, "\r\n", "\n"), "\r", "\n")
	for _, ln := range strings.Split(body, "\n") {
		if ln == "" {
			b.WriteByte('\n')
		} else {
			b.WriteString("    ")
			b.WriteString(ln)
			b.WriteByte('\n')
		}
	}
	rendered := b.String()
	if !includeApprovalToken {
		rendered = redactApprovalTokens(rendered)
	}
	if maxBytes > 0 && len(rendered) > maxBytes {
		const truncTail = "\n    … (truncated)\n"
		if maxBytes <= len(truncTail)+32 {
			return ""
		}
		rendered = clipUTF8Bytes(rendered, maxBytes-len(truncTail))
		rendered = strings.TrimRight(rendered, "… \t\r\n") + truncTail
	}
	return rendered
}

// showEntryWithContext renders ±ctxTurns surrounding conversation turns around
// an entry ID (or entry-backed trigger ID) within a hard 24 KiB budget.
// SQLite range scans execute strictly outside sp.mu via sp.readDB() using the
// entries_thread index, merged with the unflushed in-memory tail.
func (sp *Super) showEntryWithContext(id string, ctxTurns int, sameTopic, includeApprovalToken bool) (out string, badReq string, ok bool) {
	rawID := strings.TrimSpace(id)
	cleanID := strings.TrimPrefix(rawID, "#")
	if rawID == "" {
		return "", "", false
	}
	if ctxTurns < 1 || ctxTurns > maxShowContextTurns {
		return "", fmt.Sprintf("context must be an integer between 1 and %d", maxShowContextTurns), false
	}

	var (
		memTrig  *Trigger
		memEntry *Entry
	)
	sp.mu.Lock()
	switch {
	case sp.lookupWorkerLocked(rawID) != nil:
		sp.mu.Unlock()
		return "", fmt.Sprintf("context is only supported for conversation entries and entry-backed triggers (got worker %q)", rawID), false
	case sp.st.Threads[rawID] != nil:
		sp.mu.Unlock()
		return "", fmt.Sprintf("context is only supported for conversation entries and entry-backed triggers (got thread %q)", rawID), false
	case sp.findTimerLocked(cleanID) != nil:
		sp.mu.Unlock()
		return "", fmt.Sprintf("context is only supported for conversation entries and entry-backed triggers (got timer %q)", cleanID), false
	case strings.HasPrefix(cleanID, approvalTokenPrefix):
		sp.mu.Unlock()
		return "", fmt.Sprintf("context is only supported for conversation entries and entry-backed triggers (got approval token %q)", cleanID), false
	}
	if t := sp.st.trigger(cleanID); t != nil {
		memTrig = cloneTrigger(t)
	} else if isValidEntryID(cleanID) {
		if e := sp.findEntryInMemLocked(cleanID); e != nil {
			memEntry = cloneEntry(e)
		}
	}
	sp.mu.Unlock()

	// SQLite fallback outside sp.mu.
	entryFallbackFrom := ""
	if memTrig == nil && memEntry == nil {
		if isValidEntryID(cleanID) {
			if e := loadEntryByID(sp.readDB(), cleanID); e != nil {
				sp.mu.Lock()
				sp.applyPendingSilentAckLocked(e)
				sp.mu.Unlock()
				memEntry = e
			} else if trigID := "t" + strings.TrimPrefix(cleanID, "e"); isSQLiteTriggerLookupID(trigID) {
				sp.mu.Lock()
				if t := sp.st.trigger(trigID); t != nil {
					memTrig = cloneTrigger(t)
				}
				sp.mu.Unlock()
				if memTrig == nil {
					memTrig = loadTriggerFromDB(sp.readDB(), trigID)
				}
				if memTrig != nil {
					entryFallbackFrom = cleanID
				}
			}
		} else if isSQLiteTriggerLookupID(cleanID) {
			memTrig = loadTriggerFromDB(sp.readDB(), cleanID)
		}
	}

	if memTrig != nil {
		eid := strings.TrimSpace(memTrig.Entry)
		if !isValidEntryID(eid) {
			if entryFallbackFrom != "" {
				return "", fmt.Sprintf("entry %s not found; trigger %s has no linked conversation entry for --context", entryFallbackFrom, memTrig.ID), false
			}
			return "", fmt.Sprintf("trigger %s has no linked conversation entry for --context", memTrig.ID), false
		}
		sp.mu.Lock()
		if e := sp.findEntryInMemLocked(eid); e != nil {
			memEntry = cloneEntry(e)
		}
		sp.mu.Unlock()
		if memEntry == nil {
			if e := loadEntryByID(sp.readDB(), eid); e != nil {
				sp.mu.Lock()
				sp.applyPendingSilentAckLocked(e)
				sp.mu.Unlock()
				memEntry = e
			}
		}
	}

	if memEntry == nil {
		return "", "", false
	}
	if memEntry.Role != "user" && memEntry.Role != "calico" && memEntry.Role != "event" {
		return "", fmt.Sprintf("entry %s (role=%s) is not a conversation entry", memEntry.ID, memEntry.Role), false
	}

	thread := orStr(memEntry.Thread, mainThread)
	targetN := idNum(memEntry.ID)
	dbLimit := showContextNeighborDBLimit
	if sameTopic {
		dbLimit = 240
	}

	byID := map[string]*Entry{}
	if rdb := sp.readDB(); rdb != nil {
		qBefore, argsBefore := entryHistoryQuery(thread, targetN, dbLimit)
		if err := loadEntryRowsWithN(rdb, qBefore, func(e *Entry) {
			if e != nil && e.ID != "" {
				byID[e.ID] = e
			}
		}, argsBefore...); err != nil {
			log.Printf("show context before %s: %v", memEntry.ID, err)
		}
		qAfter, argsAfter := entryHistoryAfterQuery(thread, targetN, dbLimit)
		if err := loadEntryRowsWithN(rdb, qAfter, func(e *Entry) {
			if e != nil && e.ID != "" {
				byID[e.ID] = e
			}
		}, argsAfter...); err != nil {
			log.Printf("show context after %s: %v", memEntry.ID, err)
		}
	}

	// Merge unflushed RAM tail for the same thread (RAM wins on duplicates).
	sp.mu.Lock()
	for _, e := range byID {
		sp.applyPendingSilentAckLocked(e)
	}
	if sp.st != nil {
		for _, e := range sp.st.Entries {
			if e != nil && e.ID != "" && orStr(e.Thread, mainThread) == thread {
				byID[e.ID] = cloneEntry(e)
			}
		}
	}
	sp.mu.Unlock()
	byID[memEntry.ID] = memEntry

	wantTopic := cleanTopic(memEntry.Topic)
	wantTopicKey := ""
	if sameTopic && wantTopic != "" {
		wantTopicKey = normalizeTopicKey(wantTopic)
	}

	var before, after []*Entry
	for _, e := range byID {
		if e == nil || e.ID == memEntry.ID {
			continue
		}
		if !isConversationEntryForMemory(e) {
			continue
		}
		if wantTopicKey != "" && normalizeTopicKey(cleanTopic(e.Topic)) != wantTopicKey {
			continue
		}
		n := idNum(e.ID)
		if n < targetN {
			before = append(before, e)
		} else if n > targetN {
			after = append(after, e)
		}
	}
	sort.Slice(before, func(i, j int) bool { return idNum(before[i].ID) < idNum(before[j].ID) })
	sort.Slice(after, func(i, j int) bool { return idNum(after[i].ID) < idNum(after[j].ID) })

	pickedBefore := pickContextBeforeTurns(before, ctxTurns, memEntry.Role == "calico")
	pickedAfter := pickContextAfterTurns(after, ctxTurns, memEntry.Role == "user")

	var head strings.Builder
	if entryFallbackFrom != "" && memTrig != nil {
		fmt.Fprintf(&head, "(note: entry %s not found; using trigger %s)\n", entryFallbackFrom, memTrig.ID)
	}
	fmt.Fprintf(&head, "context around entry %s (thread: %s, ±%d turns", memEntry.ID, thread, ctxTurns)
	if wantTopicKey != "" {
		fmt.Fprintf(&head, ", same-topic: %s", wantTopic)
	}
	if memTrig != nil {
		fmt.Fprintf(&head, ", via trigger %s", memTrig.ID)
	}
	head.WriteString(")\n")
	if memTrig != nil && includeApprovalToken {
		if tok := strings.TrimSpace(memTrig.ApprovalToken); tok != "" {
			action, target, payloadSHA := memTrig.Meta[triggerMetaApprovalAction], memTrig.Meta[triggerMetaApprovalTarget], memTrig.Meta[triggerMetaApprovalPayload]
			if action == "" {
				sp.mu.Lock()
				apv := cloneApprovalToken(sp.approvalTokens[tok])
				sp.mu.Unlock()
				if apv == nil {
					apv = loadApprovalTokenByToken(sp.readDB(), tok)
				}
				if apv != nil {
					action, target, payloadSHA = apv.Action, apv.Target, apv.PayloadSHA256
				}
			}
			if scope := formatApprovalScopeSummary(action, target, payloadSHA); scope != "" {
				fmt.Fprintf(&head, "approval_token: %s (%s)\n", tok, scope)
			} else {
				fmt.Fprintf(&head, "approval_token: %s\n", tok)
			}
		}
	}
	head.WriteByte('\n')

	const footerReserve = 96
	anchorBudget := showContextAnchorMaxBytes
	if maxAvail := showContextMaxBytes - head.Len() - footerReserve; anchorBudget > maxAvail {
		anchorBudget = maxAvail
	}
	anchorBlock := formatShowContextEntry(memEntry, true, includeApprovalToken, anchorBudget)

	type ctxBlock struct {
		n    int64
		text string
	}
	kept := []ctxBlock{{n: targetN, text: anchorBlock}}
	used := head.Len() + len(anchorBlock)
	budget := showContextMaxBytes - footerReserve

	// Expand outward from the anchor so budget pressure drops farthest context
	// first. When the anchor is a user message with a direct Calico reply
	// (pickedAfter[0]), reserve and place that paired reply before earlier
	// turns so a single huge preceding entry cannot starve it.
	bi, ai := len(pickedBefore)-1, 0
	omittedBefore, omittedAfter := 0, 0
	beforeDone, afterDone := false, false
	if memEntry.Role == "user" && len(pickedAfter) > 0 && pickedAfter[0].Role == "calico" {
		rem := budget - used - 1
		replyCap := rem
		if len(pickedBefore) > 0 && replyCap > showContextMaxBytes/2 {
			replyCap = showContextMaxBytes / 2
		}
		if replyCap >= 256 {
			if blk := formatShowContextEntry(pickedAfter[0], false, includeApprovalToken, replyCap); blk != "" && used+len(blk)+1 <= budget {
				kept = append(kept, ctxBlock{n: idNum(pickedAfter[0].ID), text: blk})
				used += len(blk) + 1
				ai = 1
			}
		}
	}
	for (bi >= 0 && !beforeDone) || (ai < len(pickedAfter) && !afterDone) {
		if bi >= 0 && !beforeDone {
			rem := budget - used - 1
			if rem < 256 {
				omittedBefore += bi + 1
				beforeDone = true
			} else {
				entryCap := rem
				// Never let the first preceding entry starve the first following entry.
				if ai == 0 && ai < len(pickedAfter) && !afterDone && entryCap > 1024 {
					reserve := min(4<<10, entryCap/2)
					entryCap -= reserve
				}
				blk := formatShowContextEntry(pickedBefore[bi], false, includeApprovalToken, entryCap)
				if blk != "" && used+len(blk)+1 <= budget {
					kept = append(kept, ctxBlock{n: idNum(pickedBefore[bi].ID), text: blk})
					used += len(blk) + 1
					bi--
				} else {
					omittedBefore += bi + 1
					beforeDone = true
				}
			}
		}
		if ai < len(pickedAfter) && !afterDone {
			rem := budget - used - 1
			if rem < 256 {
				omittedAfter += len(pickedAfter) - ai
				afterDone = true
			} else {
				blk := formatShowContextEntry(pickedAfter[ai], false, includeApprovalToken, rem)
				if blk != "" && used+len(blk)+1 <= budget {
					kept = append(kept, ctxBlock{n: idNum(pickedAfter[ai].ID), text: blk})
					used += len(blk) + 1
					ai++
				} else {
					omittedAfter += len(pickedAfter) - ai
					afterDone = true
				}
			}
		}
	}

	sort.Slice(kept, func(i, j int) bool { return kept[i].n < kept[j].n })

	var res strings.Builder
	res.WriteString(head.String())
	for i, blk := range kept {
		if i > 0 {
			res.WriteByte('\n')
		}
		res.WriteString(blk.text)
	}
	if omittedBefore > 0 || omittedAfter > 0 {
		fmt.Fprintf(&res, "\n(truncated to 24 KiB budget; %d earlier, %d later entries omitted)\n", omittedBefore, omittedAfter)
	}
	finalOut := res.String()
	if !includeApprovalToken {
		finalOut = redactApprovalTokens(finalOut)
	}
	if len(finalOut) > showContextMaxBytes {
		finalOut = clipUTF8Bytes(finalOut, showContextMaxBytes)
	}
	return finalOut, "", true
}

func entryTriggerRefsFromDB(db *sql.DB, entryID string, memMatch, memOther map[string]bool) []string {
	if entryID == "" {
		return nil
	}
	ids := map[string]bool{}
	if db != nil {
		rows, err := db.Query(
			`SELECT id FROM triggers WHERE json_valid(data) AND json_extract(data, '$.entry') IS NOT NULL AND json_extract(data, '$.entry') != '' AND json_extract(data, '$.entry') = ?`,
			entryID,
		)
		if err == nil {
			for rows.Next() {
				var id string
				if err = rows.Scan(&id); err != nil {
					break
				}
				ids[id] = true
			}
			if err == nil {
				err = rows.Err()
			}
			rows.Close()
		}
		if err != nil {
			log.Printf("show entry triggers: %v", err)
		}
	}
	for id := range memMatch {
		ids[id] = true
	}
	for id := range memOther {
		delete(ids, id)
	}
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool {
		ni, nj := idNum(out[i]), idNum(out[j])
		if ni != nj {
			return ni < nj
		}
		return out[i] < out[j]
	})
	for i, id := range out {
		out[i] = "#" + id
	}
	return out
}

type listOpts struct {
	activeOnly bool
	includeAll bool
	limit      int
}

// workerFollowUp says how w takes more work as it is now.
func (sp *Super) workerFollowUp(w *Worker, quarantined bool) string {
	bin, ref := sp.cliBin(), workerCmdRef(w)
	switch {
	case quarantined:
		return "quarantined, cannot send or resume"
	case w.Hibernating:
		return fmt.Sprintf("hibernating, retry `%s send %s` in a moment", bin, ref)
	case !w.Ended:
		return fmt.Sprintf("online, use `%s send %s`", bin, ref)
	case w.Session == "" && (sp.s == nil || sp.s.findEndedForWorker(w) == nil):
		return "exited with no conversation to resume; spawn a new worker"
	case w.Session == "", w.Status == workerStatusFailed, w.Status == workerStatusError:
		return fmt.Sprintf("exited, resume via `%s spawn --resume %s`", bin, ref)
	}
	return fmt.Sprintf("exited, `%s send %s` resumes it", bin, ref)
}

func (sp *Super) List() string {
	return sp.listWithOptions(listOpts{})
}

func (sp *Super) listWithOptions(opts listOpts) string {
	statuses := sp.machineStatuses()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	now := sp.now()
	var b strings.Builder
	fmt.Fprintf(&b, "machines (pass the name to `%s spawn --machine`):\n", sp.cliBin())
	many := false
	if sp.s != nil && sp.s.herdr != nil {
		machines, working := sp.s.herdr.Machines(), sp.workingByMachineLocked()
		many = len(machines) > 1
		for _, m := range machines {
			state := "online"
			if !m.Local && !m.Online {
				state = "offline"
			}
			id := m.ID
			if m.Local {
				id = "hub"
			}
			displayName := firstNonEmpty(strings.TrimSpace(m.Alias), strings.TrimSpace(m.Name), id)
			fmt.Fprintf(&b, "  %-14s %-8s %s  home=%s", id, state, displayName, m.Home)
			if st, ok := statuses[m.ID]; ok && state == "online" {
				if st.CPUs > 0 {
					fmt.Fprintf(&b, "  cpus=%d", st.CPUs)
				}
				if st.Load1Known {
					fmt.Fprintf(&b, "  load=%.1f", st.Load1)
				}
				fmt.Fprintf(&b, "  avail=%s", strings.ReplaceAll(formatBytesIEC(st.AvailableBytes), " ", ""))
			}
			if n := working[m.ID]; n > 0 {
				fmt.Fprintf(&b, "  working=%d", n)
			}
			if agents := append(slices.Clone(m.Agents), m.PluginAgents...); many && len(agents) > 0 {
				fmt.Fprintf(&b, "  agents=%s", strings.Join(agents, ","))
			}
			b.WriteByte('\n')
		}
	}
	b.WriteString("workers:\n")
	names := make([]string, 0, len(sp.st.Workers))
	for n := range sp.st.Workers {
		names = append(names, n)
	}
	sort.Strings(names)
	matchedWorkers := make([]*Worker, 0, len(names))
	for _, n := range names {
		w := sp.st.Workers[n]
		if opts.activeOnly {
			if w.Ended || w.Stopped || w.Hibernating {
				continue
			}
		} else if !opts.includeAll && w.Ended && now.Sub(w.CreatedAt) > 24*time.Hour {
			continue
		}
		matchedWorkers = append(matchedWorkers, w)
	}
	if len(matchedWorkers) == 0 {
		b.WriteString("  (none)\n")
	} else {
		shownWorkers := matchedWorkers
		omittedWorkers := 0
		if opts.limit > 0 && len(shownWorkers) > opts.limit {
			omittedWorkers = len(shownWorkers) - opts.limit
			shownWorkers = shownWorkers[:opts.limit]
		}
		for _, w := range shownWorkers {
			labelCol := ""
			if w.Label != "" {
				labelCol = fmt.Sprintf("label=%q  ", w.Label)
			}
			if many {
				labelCol = "@" + orStr(workerMachineID(w), "hub") + "  " + labelCol
			}
			fmt.Fprintf(&b, "  %-6s %-14s %-8s %-8s thread=%s  %s%s\n", workerShortID(w.ID), w.Name, w.Kind, workerDisplayStatusText(w), w.Thread, labelCol, clip(firstLine(w.Task), 70))
		}
		if omittedWorkers > 0 {
			fmt.Fprintf(&b, "  … (%d more)\n", omittedWorkers)
		}
	}
	b.WriteString("threads:\n")
	ths := make([]*Thread, 0, len(sp.st.Threads))
	for _, th := range sp.st.Threads {
		ths = append(ths, th)
	}
	sort.Slice(ths, func(i, j int) bool { return ths[i].LastAt.After(ths[j].LastAt) })
	threadCap := 12
	if opts.limit > 0 {
		threadCap = opts.limit
	}
	for i, th := range ths {
		if i >= threadCap {
			break
		}
		fmt.Fprintf(&b, "  %-28s last=%s subscribers=%s\n", th.ID, th.LastAt.Format("01-02 15:04"), strings.Join(th.Subscribers, ","))
	}
	if opts.limit > 0 && len(ths) > threadCap {
		fmt.Fprintf(&b, "  … (%d more)\n", len(ths)-threadCap)
	}
	b.WriteString("timers:\n")
	enabledTimers := make([]*Timer, 0, len(sp.st.Timers))
	for _, t := range sp.st.Timers {
		if t.Enabled {
			enabledTimers = append(enabledTimers, t)
		}
	}
	shownTimers := enabledTimers
	omittedTimers := 0
	if opts.limit > 0 && len(shownTimers) > opts.limit {
		omittedTimers = len(shownTimers) - opts.limit
		shownTimers = shownTimers[:opts.limit]
	}
	for _, t := range shownTimers {
		fmt.Fprintf(&b, "  %s %q next=%s → %s\n", t.ID, t.Spec, t.NextRun.Format("01-02 15:04"), clip(t.Text, 60))
	}
	if omittedTimers > 0 {
		fmt.Fprintf(&b, "  … (%d more)\n", omittedTimers)
	}
	return b.String()
}

package calico

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Human <-> Calico conversation endpoints (`POST /api/super/say`,
// `POST /api/super/reply`).

type superSayRequest struct {
	Text            string              `json:"text"`
	Machine         string              `json:"machine"` // where to dispatch this time, "" = the default
	Kind            string              `json:"kind"`
	Model           string              `json:"model"`
	Effort          string              `json:"effort"`
	Re              string              `json:"re"`                // a message of Calico's this answers
	ReplyTo         string              `json:"reply_to"`          // optional alias for re
	QuoteText       string              `json:"quote_text"`        // optional user-selected excerpt from the quoted entry
	Quote           *ExternalQuoteInput `json:"quote,omitempty"`   // optional structured external quote (used when re/reply_to is empty)
	Topic           string              `json:"topic"`             // optional explicit topic to preserve on the new user entry/trigger
	Pick            bool                `json:"pick"`              // true when tapping a --opt button: collapse card in-place without a user bubble
	InPlace         bool                `json:"in_place"`          // true when replying to an earlier message while scrolled up: settle under target & thread without a main-bottom bubble
	ClientMsgID     string              `json:"client_msg_id"`     // optional client idempotency token
	SourceLabel     string              `json:"source_label"`      // optional external origin badge label (e.g. "Bridge · #ops")
	SourceURL       string              `json:"source_url"`        // optional http(s):// or native app scheme:// link to the original external message
	SourceHandoff   bool                `json:"source_handoff"`    // optional hint that source_url hands off to an external app so stub tabs auto-close
	SourceContext   string              `json:"source_context"`    // optional hidden external context delivered to Router before the message (never shown in UI bubble)
	SourceChannel   string              `json:"source_channel"`    // optional external channel identifier (e.g. "feishu")
	SourceChatID    string              `json:"source_chat_id"`    // optional external chat/group ID for outbound topic anchoring
	SourceChatType  string              `json:"source_chat_type"`  // optional chat type ("p2p" | "group")
	SourceMessageID string              `json:"source_message_id"` // optional external message ID to anchor replies to
	SourceRootID    string              `json:"source_root_id"`    // optional external thread root message ID
	SourceThreadID  string              `json:"source_thread_id"`  // optional external thread/topic ID
	SourceOpenID    string              `json:"source_open_id"`    // optional sender open_id for outbound mention targeting
	ReplyTarget     *FeishuOriginInput  `json:"reply_target"`      // optional structured reply-target anchor (alias for source_* anchor fields)
}

func extractFeishuOriginInput(body superSayRequest) FeishuOriginInput {
	var originIn FeishuOriginInput
	if body.ReplyTarget != nil {
		originIn = *body.ReplyTarget
	}
	if v := strings.TrimSpace(body.SourceChannel); v != "" {
		originIn.Channel = v
	}
	if v := strings.TrimSpace(body.SourceChatID); v != "" {
		originIn.ChatID = v
	}
	if v := strings.TrimSpace(body.SourceChatType); v != "" {
		originIn.ChatType = v
	}
	if v := strings.TrimSpace(body.SourceMessageID); v != "" {
		originIn.MessageID = v
	}
	if v := strings.TrimSpace(body.SourceRootID); v != "" {
		originIn.RootID = v
	}
	if v := strings.TrimSpace(body.SourceThreadID); v != "" {
		originIn.ThreadID = v
	}
	if v := strings.TrimSpace(body.SourceOpenID); v != "" {
		originIn.OpenID = v
	}
	return originIn
}

func (s *Server) buildComposerSpawnHints(body superSayRequest, st Settings) []string {
	var hint []string
	if m := s.machineByName(body.Machine); m != "" || body.Machine == "local" {
		if m != st.WorkerMachine {
			name := "hub"
			if m != "" {
				name = m
			}
			hint = append(hint, "--machine "+name)
		}
	}
	kind := body.Kind
	if kind == "agy" { // the composer's name for it
		kind = "antigravity"
	} else if kind == "cursor-agent" {
		kind = "cursor"
	} else if kind == "oh-my-pi" {
		kind = "omp"
	}
	canonBodyKind, known := kinds[kind]
	if !known && pluginIDRe.MatchString(kind) && !pluginReservedID[kind] {
		canonBodyKind = kind
		known = true
	}
	canonDefKind := kinds[st.WorkerKind]
	if canonDefKind == "" {
		canonDefKind = st.WorkerKind
	}
	if known && canonBodyKind != canonDefKind {
		hint = append(hint, "--kind "+kind)
	}
	// Model choices only differ from the defaults for the default kind.
	defModel, defEffort := "", ""
	if !known || canonBodyKind == canonDefKind {
		defModel, defEffort = st.WorkerModel, st.WorkerEffort
	}
	effKind := kind
	if !known {
		effKind = st.WorkerKind
	}
	effModel := strings.TrimSpace(body.Model)
	if effModel == "" {
		effModel = defModel
	}
	if m := strings.TrimSpace(body.Model); m != "" && m != defModel && modelNameRe.MatchString(m) {
		hint = append(hint, "--model "+m)
	}
	if e := effectiveEffort(effKind, effModel, body.Effort); e != "" && e != effectiveEffort(effKind, effModel, defEffort) && modelNameRe.MatchString(e) {
		hint = append(hint, "--effort "+e)
	}
	return hint
}

func syncResolvedPendingCards(mgr *IntegrationManager, beforePending, afterPending []PendingItem, recededID string, re *Quote, isSilentPick bool, rawText string, sweptPeerIDs []string) {
	if mgr == nil {
		return
	}
	stillPending := make(map[string]bool, len(afterPending))
	for _, p := range afterPending {
		stillPending[p.ID] = true
	}
	resolvedIDs := map[string]bool{}
	for _, p := range beforePending {
		if !stillPending[p.ID] && p.ID != recededID {
			resolvedIDs[p.ID] = true
		}
	}
	if re != nil && re.Entry != "" && re.Who == "Calico" {
		resolvedIDs[re.Entry] = true
	}
	if len(resolvedIDs) == 0 {
		return
	}
	prefix := "已在网页端回复："
	if isSilentPick {
		prefix = "已在网页端选择："
	}
	summary := prefix + clip(oneLine(rawText), 40)
	sweptSet := make(map[string]bool, len(sweptPeerIDs))
	for _, id := range sweptPeerIDs {
		sweptSet[id] = true
	}
	supersededSummary := "相同选项组已随该提问的回答自动顶替"
	for rid := range resolvedIDs {
		id := rid
		cardSummary := summary
		if sweptSet[id] {
			cardSummary = supersededSummary
		}
		go mgr.SyncResolved(context.Background(), id, cardSummary, "")
	}
}

func (s *Server) superSay(w http.ResponseWriter, r *http.Request) {
	var body superSayRequest
	if !decode(w, r, &body) {
		return
	}
	reRef := strings.TrimSpace(body.Re)
	if reRef == "" {
		reRef = strings.TrimSpace(body.ReplyTo)
	}
	var extQuote *Quote
	if reRef == "" {
		extQuote = cleanExternalQuote(body.Quote)
	}
	textEmpty := strings.TrimSpace(body.Text) == ""
	if textEmpty && (body.Pick || extQuote == nil) {
		writeJSON(w, 400, map[string]any{"error": "empty message"})
		return
	}
	if textEmpty {
		body.Text = ""
	}
	if body.Pick && !s.isOwnerInteraction(r) {
		writeOwnerInteractionRequired(w)
		return
	}
	quoteExcerpt := cleanQuoteExcerpt(body.QuoteText)
	cid := strings.TrimSpace(body.ClientMsgID)
	if len(cid) > 128 {
		cid = cid[:128]
	}
	srcMeta := cleanSourceMeta(SourceMeta{
		Label:   body.SourceLabel,
		URL:     body.SourceURL,
		Handoff: body.SourceHandoff,
	})
	srcContext := cleanSourceContext(body.SourceContext)
	now := time.Now()
	sp := s.sup
	originIn := extractFeishuOriginInput(body)
	feishuOrigin, hasFeishuOrigin := normalizeFeishuOriginInput(originIn, sp.feishu, now)
	var origin *FeishuOriginRecord
	if hasFeishuOrigin {
		var appID string
		if sp.feishu != nil {
			appID = sp.feishu.savedAppID(sp.db)
		}
		rec := feishuOrigin.originRecord(appID)
		origin = &rec
	}
	unlock := sp.lockHumanWrite()
	defer unlock()
	writeCtx, cancel := context.WithTimeout(r.Context(), humanWriteTimeout)
	defer cancel()
	if prev, ok := sp.lookupSayDedupLocked(cid, now); ok {
		unlock()
		dupResp := map[string]any{"entry": prev.entry, "trigger": prev.trigger, "duplicate": true}
		if prev.picked {
			dupResp["picked"] = true
		}
		if prev.inPlace {
			dupResp["in_place"] = true
		}
		writeJSON(w, 200, dupResp)
		return
	}
	next := sp.stageHumanWriteLocked()
	beforePending := next.allOpenPendingLocked(now)
	re := next.sayQuoteLocked(reRef)
	if re != nil && quoteExcerpt != "" {
		re.Text = quoteExcerpt
		re.Excerpt = true
	} else if re == nil && reRef == "" && extQuote != nil {
		re = extQuote
	}
	var reTarget, pickTarget *Entry
	if re != nil && re.Entry != "" {
		reTarget = next.findEntryLocked(re.Entry)
		if reTarget != nil && reTarget.Role == "calico" && len(reTarget.Options) > 0 {
			pickTarget = reTarget
		}
	}
	if body.Pick && isRetiredPeerApproval(reTarget) {
		unlock()
		writeJSON(w, http.StatusGone, map[string]any{"error": "approval action is no longer available"})
		return
	}
	isSilentPick := body.Pick && pickTarget != nil
	if isSilentPick && len(pickTarget.SwitchOptions) > 0 {
		pickedLabel := strings.TrimSpace(body.Text)
		optIdx := -1
		for i, o := range pickTarget.SwitchOptions {
			if o.Label == pickedLabel {
				optIdx = i
				break
			}
		}
		if optIdx < 0 {
			for i, o := range pickTarget.Options {
				if o == pickedLabel && i < len(pickTarget.SwitchOptions) {
					optIdx = i
					break
				}
			}
		}
		if optIdx >= 0 {
			targetEntryID := pickTarget.ID
			unlock()
			opt, requeued, err := sp.ApplyQuotaSwitchRecovery(r.Context(), targetEntryID, optIdx)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"entry":    targetEntryID,
				"picked":   true,
				"switched": true,
				"kind":     opt.Kind,
				"model":    opt.Model,
				"requeued": requeued,
			})
			return
		}
	}
	settled := isSilentPick && (next.st.Dismissed[pickTarget.ID] || (pickTarget.Pick != nil && pickTarget.Pick.State != PickStateReceded))
	if settled && !next.canRepickCustomDecisionLocked(pickTarget) {
		unlock()
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":  "card_already_resolved",
			"error": "card already resolved",
			"entry": pickTarget.ID,
		})
		return
	}
	isInPlace := !isSilentPick && body.InPlace && re != nil && re.Entry != ""
	sayTopic := cleanTopic(body.Topic)
	if sayTopic == "" && reTarget != nil {
		sayTopic = next.effectiveEntryTopicDisplayLocked(reTarget)
	}
	var entryID, recededID, pickedLabel string
	resolvedPickTarget := false
	text := body.Text
	if isSilentPick {
		pickedLabel = strings.TrimSpace(body.Text)
		pickTarget.Pick = &DecisionPick{State: "picked", Text: pickedLabel, At: now}
		delete(next.st.Dismissed, pickTarget.ID)
		next.untrackPendingLocked(pickTarget.ID)
		next.persistEntryMutationLocked(pickTarget)
		next.resolveDreamSkillsForEntryLocked(pickTarget.ID, "picked", now)
		next.cancelOrphanedLinkedTimersLocked(now)
		entryID = pickTarget.ID
		next.changedLocked()
		resolvedPickTarget = !settled
		text = "[The human picked option \"" + clip(oneLine(pickedLabel), 300) + "\" in reply to your message \"" + clipQuoteRunes(pickTarget.Text, silentPickTargetClipRunes) + "\"]\n" + pickedLabel
	} else {
		beforeIdx := len(next.st.Entries)
		var refs []SessionRef
		text, refs = next.sessionRefsIn(text)
		e := &Entry{Role: "user", Thread: mainThread, Text: text, Re: re, SessionRefs: refs}
		next.appendHumanLocked(e)
		if cid != "" {
			e.ClientMsgID = cid
		}
		if isInPlace {
			e.InPlace = true
		}
		if sayTopic != "" {
			e.Topic = sayTopic
		}
		if srcMeta.Label != "" {
			e.SourceLabel = srcMeta.Label
		}
		if srcMeta.URL != "" {
			e.SourceURL = srcMeta.URL
		}
		if srcMeta.Handoff {
			e.SourceHandoff = true
		}
		if hasFeishuOrigin {
			e.Channel = feishuKind
		} else if ch := cleanSourceChannel(originIn.Channel); ch != "" {
			e.Channel = ch
		}
		entryID = e.ID
		if reTarget != nil {
			// #t17337 Rule 1: quoted text reply settles the referenced --opt or --check card.
			resolvedPickTarget = next.resolveQuotedPendingLocked(reTarget, mainThread, body.Text, now, isInPlace) && reTarget == pickTarget
		} else if re == nil && reRef == "" {
			// #t17337 Rule 2: unquoted reply gently recedes ONLY an immediately
			// preceding same-topic --opt card sent within 5 minutes (keeping buttons clickable).
			recededID = next.recedeAdjacentOptionLocked(mainThread, beforeIdx, e, now)
		}
		if re != nil && re.Entry != "" {
			next.resolvePendingChainForUserReplyLocked(e, mainThread)
		}
		if re != nil && !isExternalStructuredQuote(re) { // which message they mean: Calico need not guess
			text = formatReplyQuoteContext(re) + "\n" + text
		}
		text = formatSessionRefsHint(e) + text
	}
	// #t17087: answering one card of an exact-duplicate cluster closes the
	// other recent copies too (only when this request actually resolved an
	// open/receded card; quoting an already-superseded or already-picked card
	// must never sweep newer live peers). The pending-diff below then syncs
	// their external cards as resolved.
	var sweptPeerIDs []string
	if resolvedPickTarget && pickTarget != nil && len(pickTarget.Options) > 0 {
		sweptPeerIDs = next.supersedeExactPeersOnPickLocked(pickTarget, now)
		next.cancelOrphanedLinkedTimersLocked(now) // the swept copies' reminders too
	}
	if hint := s.buildComposerSpawnHints(body, next.st.Settings); len(hint) > 0 {
		text += "\n\n[The human picked where this runs: spawn with " + strings.Join(hint, " ") + "]"
	}
	sayFrom := "you"
	trigChannel := ""
	if hasFeishuOrigin {
		trigChannel = feishuKind
	} else if ch := cleanSourceChannel(originIn.Channel); ch != "" {
		trigChannel = ch
	}
	if isSilentPick && trigChannel != "" {
		sayFrom = trigChannel
	}
	t := next.queueHumanLocked(mainThread, sayFrom, text, "", entryID)
	if sayTopic != "" && cleanTopic(t.Topic) == "" {
		t.Topic = sayTopic
	}
	wakeImmediate := isSilentPick
	if isSilentPick {
		t.Immediate = true
		if tok, ok := next.activateApprovalOnPickLocked(pickTarget.ID, pickedLabel, t.ID, now); ok {
			next.attachActivatedApprovalToTriggerLocked(t, tok)
		}
	}
	t.Channel, t.SourceLabel, t.SourceContext = trigChannel, srcMeta.Label, srcContext
	if isExternalStructuredQuote(re) {
		setTriggerExternalQuote(t, re)
	}
	if origin != nil {
		origin.EntryID = entryID
		next.humanWrite.origin = origin
	}
	next.st.readAnswered(reTarget)
	afterPending := next.allOpenPendingLocked(now)
	_, err := sp.commitHumanWriteLocked(writeCtx, next, humanKey{})
	if err != nil {
		unlock()
		log.Printf("super say: save human message failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not save human message"})
		return
	}
	sp.freshMessageForAuthLocked()
	if sp.routerErr != nil && sp.routerErr.Code == "network" {
		sp.routerNeedsNetRebuild = true
	}
	if trigChannel == "" {
		sp.webTypingUntil = time.Time{}
	}
	if !wakeImmediate {
		wait := routerDebounceWebHuman
		if routerTriggerTrack(t) == routerTrackExternalHuman {
			wait = routerDebounceExternalHuman
		}
		sp.scheduleRouterDebounceWakeLocked(wait, t.At)
	}
	sp.recordSayDedupLocked(cid, entryID, t.ID, now)
	if rec, ok := sp.sayDedup[cid]; ok {
		rec.picked = isSilentPick
		rec.inPlace = isInPlace
		sp.sayDedup[cid] = rec
	}
	mgr := sp.integrations
	feishu := sp.feishu
	unlock()
	if wakeImmediate {
		sp.wakeRouterLoop()
	}
	if hasFeishuOrigin && feishu != nil && entryID != "" {
		feishu.rememberEntryOrigin(entryID, feishuOrigin, false)
	}
	syncResolvedPendingCards(mgr, beforePending, afterPending, recededID, re, isSilentPick, body.Text, sweptPeerIDs)
	resp := map[string]any{"entry": entryID, "trigger": t.ID}
	if isSilentPick {
		resp["picked"] = true
	}
	if isInPlace {
		resp["in_place"] = true
	}
	writeJSON(w, 200, resp)
}

func (s *Server) validateReplyCallerPane(ctx context.Context, callerPane string) (int, string, string) {
	callerPane = strings.TrimSpace(callerPane)
	if callerPane == "" || s == nil || s.sup == nil {
		return 0, "", ""
	}
	sp := s.sup
	localCaller := isHubLocalPane(callerPane)

	sp.mu.Lock()
	var canonPane string
	moved := false // the router's own, from before its pane was moved
	if c := sp.routerCanonicalLocked(); c != nil {
		canonPane = strings.TrimSpace(c.PaneID)
		moved = slices.Contains(c.FormerPanes, callerPane)
	}
	turnPane := strings.TrimSpace(sp.routerTurnPane)
	workingPane := strings.TrimSpace(sp.routerWorkingPane)
	var handoverPane string
	if sp.handover != nil {
		handoverPane = strings.TrimSpace(sp.handover.pane)
	}
	dreaming := sp.dream != nil
	var activeWorkerName, endedWorkerName string
	if sp.st != nil {
		for _, w := range sp.st.Workers {
			if w == nil || strings.TrimSpace(w.PaneID) != callerPane {
				continue
			}
			if !w.Ended {
				activeWorkerName = w.Name
				break
			}
			if endedWorkerName == "" {
				endedWorkerName = w.Name
			}
		}
	}
	sp.mu.Unlock()

	var herdrName string
	if s.herdr != nil {
		herdrName = strings.TrimSpace(s.herdr.namedFor(callerPane))
	}

	// Any active worker pane (hub-local or paired-machine) is strictly forbidden
	// from calling `calico reply`, even before canonical router state is known.
	if activeWorkerName != "" {
		return http.StatusForbidden, "reply_pane_forbidden",
			fmt.Sprintf("worker %q (pane %s) cannot call `calico reply`; use `calico report` instead", activeWorkerName, callerPane)
	}

	// Hub-local panes matching the canonical router, active router turn/handover
	// tracking, or the uniquely remembered managed router name (including
	// temporary `calico-next-<n>` during overlapped restart) are allowed.
	if localCaller {
		if moved || (canonPane != "" && callerPane == canonPane) ||
			(turnPane != "" && callerPane == turnPane) ||
			(workingPane != "" && callerPane == workingPane) ||
			(handoverPane != "" && callerPane == handoverPane) ||
			isManagedRouterName(herdrName) {
			return 0, "", ""
		}
		// Defer to the dedicated 409 dream guard when the dream pane calls reply
		// during an active dream session.
		if herdrName == dreamName && dreaming {
			return 0, "", ""
		}
	}

	// Remembered non-router agent pane in Herdr (e.g. worker or stale dream pane).
	if herdrName != "" && !isManagedRouterName(herdrName) {
		return http.StatusForbidden, "reply_pane_forbidden",
			fmt.Sprintf("pane %s (%s) cannot call `calico reply`; workers must use `calico report` instead", callerPane, herdrName)
	}

	// Ended worker pane that has not been reclaimed as the active router above.
	if endedWorkerName != "" {
		return http.StatusForbidden, "reply_pane_forbidden",
			fmt.Sprintf("worker %q (pane %s) cannot call `calico reply`; use `calico report` instead", endedWorkerName, callerPane)
	}

	// Empty canonical pane boundary (e.g. cold Hub startup before the first
	// router tick populates canonical state): allow non-worker panes so the
	// main router is never falsely rejected on startup.
	if canonPane == "" {
		return 0, "", ""
	}

	// Restart/recovery boundary: if Herdr restored the main router under a new
	// local pane ID before the background loop updates canonical state, confirm
	// via Herdr whether callerPane is a live, non-ended managed router pane.
	if localCaller && s.herdr != nil {
		probeCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		var info struct {
			Agent Agent `json:"agent"`
		}
		err := s.herdr.Call(probeCtx, "agent.get", map[string]any{"target": callerPane}, &info)
		cancel()
		if err == nil && isManagedRouterName(strings.TrimSpace(deref(info.Agent.Name))) {
			kind := deref(info.Agent.Agent)
			sess := ""
			if info.Agent.Session != nil {
				sess = strings.TrimSpace(info.Agent.Session.Value)
			}
			if !sp.isEndedRouterSession(kind, sess) {
				return 0, "", ""
			}
		}
	}

	return http.StatusForbidden, "reply_pane_forbidden",
		fmt.Sprintf("pane %s is not the active Calico router pane; workers must use `calico report` instead of `calico reply`", callerPane)
}

func (s *Server) superReply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text                  string   `json:"text"`
		Pane                  string   `json:"pane"`
		Thread                string   `json:"thread"`
		Re                    string   `json:"re"`
		Worker                string   `json:"worker"`
		Topic                 string   `json:"topic"`
		Options               []string `json:"options"`
		Files                 []string `json:"files"`
		Supersedes            []string `json:"supersedes"`
		Check                 bool     `json:"check"`
		Summary               string   `json:"summary"`
		Suggest               string   `json:"suggest"`
		Remind                string   `json:"remind"`
		SourceLabel           string   `json:"source_label"`
		SourceURL             string   `json:"source_url"`
		SourceHandoff         bool     `json:"source_handoff"`
		CopyOpen              bool     `json:"copy_open"`
		NoCopyOpen            bool     `json:"no_copy_open"`
		ApprovalAction        string   `json:"approval_action"`
		ApprovalTarget        string   `json:"approval_target"`
		ApprovalPayloadSHA256 string   `json:"approval_payload_sha256"`
		ApprovalOptions       []string `json:"approval_options"`
	}
	if !decode(w, r, &body) {
		return
	}
	callerPane := strings.TrimSpace(body.Pane)
	if callerPane != "" {
		if _, d := s.identity(r); d != nil && d.Kind == "machine" && d.ID != "" {
			if local, _ := split(callerPane); local != "" {
				callerPane = join(local, d.ID)
			}
		}
		if code, errCode, errMsg := s.validateReplyCallerPane(r.Context(), callerPane); code != 0 {
			writeJSON(w, code, map[string]any{"code": errCode, "error": errMsg})
			return
		}
	}
	if strings.TrimSpace(body.Text) == "" {
		writeJSON(w, 400, map[string]any{"error": "empty reply"})
		return
	}
	if err := validateReplyRefs(body.Text); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if err := validateReplyCheckOptExclusion(body.Check, body.Options); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	topic, err := normalizeTopicInput(body.Topic)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	opts := cleanOptions(body.Options)
	remindSpec := strings.TrimSpace(body.Remind)
	if remindSpec != "" {
		if !body.Check && len(opts) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "--remind requires --check or --opt"})
			return
		}
		if _, err := parseSpec(remindSpec, s.sup.now()); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	}
	supersedes := cleanEntryIDList(body.Supersedes)
	scope, err := normalizeApprovalScope(body.ApprovalAction, body.ApprovalTarget, body.ApprovalPayloadSHA256, body.ApprovalOptions, opts)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if s.sup.dreaming() {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "dream session is offline and silent; write findings to dreams/ instead of messaging the human"})
		return
	}
	scan := s.sup.scanRouterTurnGrounding(r.Context())
	e, explicitSuperseded, timerID, warn, err := s.sup.postReplyWithRemind(body.Thread, body.Text, body.Re, body.Worker, opts, body.Check, body.Files, SourceMeta{
		Label:   body.SourceLabel,
		URL:     body.SourceURL,
		Handoff: body.SourceHandoff,
	}, body.CopyOpen, body.NoCopyOpen, topic, supersedes, remindSpec, body.Suggest, scan, scope)
	if err != nil {
		log.Printf("super reply: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"code": "approval_binding_failed", "error": "could not save approval scope",
		})
		return
	}
	res := map[string]any{"ok": true, "entry": e.ID}
	if len(e.Options) > 0 && scope.action != "" {
		res["approval_pending"] = true
	}
	if e.Topic != "" {
		res["topic"] = e.Topic
	}
	if timerID != "" {
		res["timer_id"] = timerID
	}
	if len(explicitSuperseded) > 0 {
		res["superseded"] = explicitSuperseded
	}
	if summary := cleanTopicSummary(body.Summary); summary != "" {
		// The message is out by now: what keeps its topic from taking the line is only a warning.
		if _, err := s.sup.UpdateTopicSummary(s.sup.effectiveEntryTopicDisplay(e), summary); err != nil {
			log.Printf("reply summary: %v", err)
			warn = strings.TrimPrefix(warn+"; --summary not saved: "+err.Error(), "; ")
		}
	}
	if warn != "" {
		res["warning"] = warn
	}
	writeJSON(w, 200, res)
}

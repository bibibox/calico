package calico

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Worker lifecycle, dialog answer, inspection, and thread/trigger listing APIs.

type spawnRequest struct {
	Kind      string  `json:"kind"`
	Cwd       string  `json:"cwd"`
	Task      string  `json:"task"`
	Thread    string  `json:"thread"`
	Name      string  `json:"name"`
	Label     string  `json:"label"`
	By        string  `json:"by"`
	Machine   *string `json:"machine"`
	Model     string  `json:"model"`
	Effort    string  `json:"effort"`
	Subscribe *bool   `json:"subscribe"`
	OneShot   bool    `json:"oneshot"`
	Resume    string  `json:"resume"`  // a stopped worker to carry on from
	OrSend    bool    `json:"or_send"` // with resume: send to it if it is still online
	Origin    string  `json:"origin"`  // optional originating trigger or entry id
	Topic     string  `json:"topic"`   // optional short topic title for thread grouping
	// SessionRefs are session IDs (s456) the worker gets read commands for.
	SessionRefs []string `json:"session_refs"`
	revives     workerRef
}

func (s *Server) superSpawn(w http.ResponseWriter, r *http.Request) {
	var body spawnRequest
	if !decode(w, r, &body) {
		return
	}
	if body.OrSend {
		if strings.TrimSpace(body.Resume) == "" {
			writeJSON(w, 400, map[string]any{"error": "or_send requires resume"})
			return
		}
		var on *workerOnlineError
		if _, err := s.sup.resumeFrom(body.Resume); errors.As(err, &on) {
			s.sendToWorker(w, r, sendRequest{To: on.ref, Text: body.Task, Thread: body.Thread, SessionRefs: body.SessionRefs, orSend: true})
			return
		}
	}
	code, res := s.spawnWorker(body)
	if body.OrSend && code == 202 {
		res["action"] = "resume"
	}
	writeJSON(w, code, res)
}

// spawnWorker starts the worker asked for and returns the HTTP answer.
func (s *Server) spawnWorker(body spawnRequest) (int, map[string]any) {
	body.Label = cleanWorkerLabel(body.Label)
	topic, err := normalizeTopicInput(body.Topic)
	if err != nil {
		return 400, map[string]any{"error": err.Error()}
	}
	body.Topic = topic
	session := ""
	if body.Resume != "" {
		old, err := s.sup.resumeFrom(body.Resume)
		if err != nil {
			return 400, map[string]any{"error": err.Error()}
		}
		// Its own computer, directory and agent: that is where the conversation is.
		body.Kind, body.Cwd, session = old.Kind, old.Cwd, old.Session
		m := old.Machine
		body.Machine = &m
		if body.Name == "" {
			body.Name = old.Name
		}
		if body.Label == "" {
			body.Label = old.Label
		}
		if body.Topic == "" && strings.TrimSpace(body.Origin) == "" {
			body.Topic = cleanTopic(old.Topic)
		}
		body.Model, body.Effort = inheritRun(body.Model, body.Effort, old)
		if body.Thread == "" {
			body.Thread = old.Thread
		}
	}
	if strings.TrimSpace(body.Task) == "" {
		return 400, map[string]any{"error": "task is required"}
	}
	if err := validateWorkerBrief(body.Task); err != nil {
		return 400, map[string]any{"error": err.Error()}
	}
	if !modelNameRe.MatchString(body.Model) || !modelNameRe.MatchString(body.Effort) {
		return 400, map[string]any{"error": "invalid model or effort"}
	}
	body.By = normalizeWorkerCreatedBy(body.By)
	if body.By == "" {
		body.By = routerName
	}
	if body.Thread == "" {
		body.Thread = mainThread
	}
	// Workers subscribe to their own thread unless it is the shared main chat,
	// which always stays with the router.
	sub := body.Thread != mainThread
	if body.Subscribe != nil {
		sub = *body.Subscribe
	}
	machine := s.sup.settings().WorkerMachine
	if session != "" {
		machine = *body.Machine // an id already
	} else if body.Machine != nil {
		machine = s.machineByName(*body.Machine)
	}
	if len(body.SessionRefs) > 0 {
		s.sup.mu.Lock()
		refs, err := s.sessionRefsTaskLocked(body.SessionRefs)
		s.sup.mu.Unlock()
		if err != nil {
			return 400, map[string]any{"error": err.Error()}
		}
		body.Task += refs
	}
	wk, started, err := s.sup.spawnWithOptions(body.Kind, body.Cwd, body.Task, body.Thread, body.Name, body.Label, body.By, machine, body.Model, body.Effort, sub, session, body.Origin, body.Topic, spawnOpts{oneShot: body.OneShot, revives: body.revives})
	if errors.Is(err, errWorkerChanged) {
		return 409, map[string]any{"error": err.Error()}
	}
	if err != nil {
		return 400, map[string]any{"error": err.Error()}
	}
	// Most failures (the computer's herdr down, a bad directory) show in the
	// first seconds: say them now, so nobody hears "started" first.
	// When queued for an engine concurrency slot, return 202 immediately so the
	// caller is not stalled waiting 8s per excess spawn.
	status := "starting"
	waitingSlot := s.sup.isWorkerSlotWaiting(wk.Name)
	if !waitingSlot {
		select {
		case err := <-started:
			if err != nil {
				var he *HerdrError
				if errors.As(err, &he) && he.Code == "agent_name_taken" {
					res := map[string]any{
						"error": "worker " + wk.Name + " failed to start: " + err.Error(),
						"code":  he.Code,
					}
					if cands := parseNameTakenCandidates(he.Message, wk.Machine); len(cands) > 0 {
						res["candidates"] = cands
					}
					return 409, res
				}
				return 502, map[string]any{"error": "worker " + wk.Name + " failed to start: " + err.Error()}
			}
			status = "started"
		case <-time.After(8 * time.Second):
		}
	}
	s.sup.mu.Lock()
	wkCwd, cwdFallback, cwdCreated, wkTopic, wkOrigin := wk.Cwd, wk.cwdFallbackNote, wk.cwdCreatedEmpty, wk.Topic, wk.OriginEntry
	waitingSlot = s.sup.isWorkerSlotWaitingLocked(wk)
	s.sup.mu.Unlock()
	res := map[string]any{"id": workerShortID(wk.ID), "name": wk.Name, "kind": wk.Kind, "status": status, "thread": wk.Thread, "cwd": wkCwd}
	if waitingSlot {
		res["waiting_slot"] = true
	}
	if wk.Machine != "" || machine == machineAuto {
		res["machine"] = orStr(wk.Machine, "hub")
	}
	if cwdFallback != "" {
		res["cwd_fallback"] = cwdFallback
	}
	if cwdCreated {
		res["cwd_created_empty"] = true
	}
	if wk.Label != "" {
		res["label"] = wk.Label
	}
	if wkTopic != "" {
		res["topic"] = wkTopic
	}
	if wkOrigin != "" {
		res["origin_entry"] = wkOrigin
	}
	if wk.OneShot {
		res["oneshot"] = true
	}
	return 202, res
}

func validSendBusyPolicy(policy string) bool {
	return policy == "warn" || policy == "fail" || policy == "queue"
}

type sendRequest struct {
	To          string   `json:"to"`
	Text        string   `json:"text"`
	Thread      string   `json:"thread"`
	SessionRefs []string `json:"session_refs"`
	IfBusy      string   `json:"if_busy"` // warn (default), fail or queue
	Interrupt   bool     `json:"interrupt"`
	orSend      bool     // asked for as spawn --resume --or-send, whose answer says what it came to
}

func (s *Server) superSend(w http.ResponseWriter, r *http.Request) {
	var body sendRequest
	if decode(w, r, &body) {
		s.sendToWorker(w, r, body)
	}
}

// sendToWorker queues body's text for a worker and writes the HTTP answer.
func (s *Server) sendToWorker(w http.ResponseWriter, r *http.Request, body sendRequest) {
	body.IfBusy = firstNonEmpty(body.IfBusy, "warn")
	if !validSendBusyPolicy(body.IfBusy) {
		writeJSON(w, 400, map[string]any{"error": "if_busy must be fail, warn, or queue"})
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeJSON(w, 400, map[string]any{"error": "text is required"})
		return
	}
	if err := validateWorkerBrief(body.Text); err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	sp := s.sup
	sp.mu.Lock()
	wk := sp.lookupWorkerLocked(body.To)
	if wk != nil && wk.Ended && !wk.Hibernating && !sp.isQuarantinedWorkerLocked(wk) && sp.workerStopLocked(wk) == nil &&
		wk.Status != workerStatusFailed && wk.Status != workerStatusError && wk.Session != "" {
		// Hibernated or stopped: open its conversation again with this message.
		req := spawnRequest{Resume: orStr(workerShortID(wk.ID), wk.Name), Task: body.Text, Thread: body.Thread, By: wk.CreatedBy,
			OneShot: wk.OneShot, SessionRefs: body.SessionRefs, revives: sp.workerRefLocked(wk)}
		sp.mu.Unlock()
		code, res := s.spawnWorker(req)
		if code == 202 {
			res["resumed"] = true
			if body.orSend {
				res["action"] = "resume"
			}
		}
		writeJSON(w, code, res)
		return
	}
	if wk == nil || sp.isQuarantinedWorkerLocked(wk) ||
		((wk.Ended || wk.Stopped) && sp.workerStopLocked(wk) == nil) {
		sp.mu.Unlock()
		writeJSON(w, 404, map[string]any{"error": "no running worker named " + body.To})
		return
	}
	var live liveAgent
	probeFailed := false
	if s.herdr != nil && wk.PaneID != "" && !strings.EqualFold(wk.Kind, "shell") && !wk.Hibernating && sp.workerStopLocked(wk) == nil {
		obs := sp.observeWorkerLocked(wk)
		sp.mu.Unlock()
		ctx, cancel := context.WithTimeout(r.Context(), workerSendProbeBudget)
		var info struct{ Agent Agent }
		err := s.herdr.Call(ctx, "agent.get", map[string]any{"target": obs.paneID}, &info)
		cancel()
		sp.mu.Lock()
		wk = sp.workerForRefLocked(obs.workerRef)
		if wk == nil || wk.Ended || wk.Stopped || sp.isQuarantinedWorkerLocked(wk) {
			sp.mu.Unlock()
			writeJSON(w, 409, map[string]any{"error": "worker changed, retry send"})
			return
		}
		if sp.observedWorkerLocked(obs) != nil {
			probeFailed = err != nil || info.Agent.PaneID == ""
			if !probeFailed {
				_, panes, _ := indexLiveAgents([]Agent{info.Agent}, nil)
				live = panes[info.Agent.PaneID]
			}
			if !probeFailed && !workerMatchesLivePane(wk, live, time.Time{}) {
				sp.mu.Unlock()
				writeJSON(w, 409, map[string]any{"error": "worker binding changed, retry send"})
				return
			}
		}
	}
	now := sp.now()
	status, queued, busySec := sp.workerSendBusySnapshotLocked(wk, live, probeFailed, now)
	busy := queued > 0 || (status != workerStatusIdle && status != workerStatusDone && status != "hibernating")
	result := map[string]any{"worker_status": status, "busy": busy, "busy_for_sec": busySec, "queued": queued}
	if body.orSend {
		result["action"], result["id"], result["name"] = "send", workerShortID(wk.ID), wk.Name
	}
	if status == "stopping" {
		result["error"] = "worker is stopping, message not queued"
	} else if !body.Interrupt && busy && body.IfBusy != "queue" {
		hint := fmt.Sprintf("worker %s is %s (busy for %ds, %d queued)", body.To, status, busySec, queued)
		if body.IfBusy == "fail" {
			result["error"] = hint + ", message not queued"
		} else {
			result["busy_warning"] = hint + ", message queued"
		}
	}
	if result["error"] != nil {
		sp.mu.Unlock()
		writeJSON(w, 409, result)
		return
	}
	if len(body.SessionRefs) > 0 {
		refs, err := s.sessionRefsTaskLocked(body.SessionRefs)
		if err != nil {
			sp.mu.Unlock()
			writeJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		body.Text += refs
	}

	if body.Interrupt && !wk.Hibernating && wk.PaneID != "" && s.herdr != nil {
		sp.cancelWorkerRetryLocked(wk.Name)
		sp.cancelWorkerOneShotRetireLocked(wk.Name)
		obs := sp.observeWorkerLocked(wk)
		paneID := wk.PaneID
		kind := firstNonEmpty(live.Kind, wk.Kind)
		needInterrupt := status == workerStatusWorking || status == workerStatusWaiting || status == workerStatusRetrying ||
			live.Status == "working" || live.Status == "waiting"
		interruptMode := "soft_esc"
		if isBridgeOrACPWorkerKind(s, kind) {
			interruptMode = "acp_cancel"
		}
		pollBudget := sp.workerInterruptPollBudget
		if pollBudget <= 0 {
			pollBudget = 2500 * time.Millisecond
		}
		sp.mu.Unlock()

		interrupted := false
		var interruptErr error
		liveAfter := live
		settledIdle := !needInterrupt
		if needInterrupt {
			ictx, icancel := context.WithTimeout(r.Context(), 5*time.Second)
			// Both ACP/Pi bridges and native TUIs handle Esc safely:
			// ACP bridge translates Esc -> JSON-RPC session/cancel, Pi bridge -> abort,
			// and native TUIs perform a soft Esc turn interrupt.
			interruptErr = s.herdr.Call(ictx, "pane.send_keys", map[string]any{"pane_id": paneID, "keys": []string{"esc"}}, nil)
			icancel()
			if interruptErr == nil {
				interrupted = true
				step := 150 * time.Millisecond
				if pollBudget < 500*time.Millisecond {
					step = 20 * time.Millisecond
				}
				deadline := time.Now().Add(pollBudget)
				for {
					pctx, pcancel := context.WithTimeout(r.Context(), workerSendProbeBudget)
					var info struct{ Agent Agent }
					perr := s.herdr.Call(pctx, "agent.get", map[string]any{"target": paneID}, &info)
					pcancel()
					if perr == nil && info.Agent.PaneID != "" {
						_, panes, _ := indexLiveAgents([]Agent{info.Agent}, nil)
						if la, ok := panes[info.Agent.PaneID]; ok {
							liveAfter = la
							if la.Status == workerStatusIdle || la.Status == workerStatusDone {
								settledIdle = true
								break
							}
						}
					}
					if time.Now().After(deadline) || r.Context().Err() != nil {
						break
					}
					timer := time.NewTimer(step)
					select {
					case <-timer.C:
					case <-r.Context().Done():
						timer.Stop()
					}
				}
			}
		}

		sp.mu.Lock()
		wk = sp.workerForRefLocked(obs.workerRef)
		if wk == nil || wk.Ended || wk.Stopped || sp.isQuarantinedWorkerLocked(wk) || sp.workerStopLocked(wk) != nil {
			sp.mu.Unlock()
			writeJSON(w, 409, map[string]any{"error": "worker changed, retry send"})
			return
		}
		now = sp.now()
		sp.cancelWorkerOneShotRetireLocked(wk.Name)
		sp.transitionWorkerPromptLocked(wk, workerTransitionManualSend, now)
		t := sp.ingestLocked("router", orStr(body.Thread, wk.Thread), routerName, body.Text, "", wk.Name, "", map[string]string{triggerMetaToWorker: wk.ID})
		ref := sp.workerRefLocked(wk)
		sp.mu.Unlock()

		if interruptErr == nil && settledIdle {
			dctx, dcancel := context.WithTimeout(r.Context(), 5*time.Second)
			var livePtr *liveAgent
			if liveAfter.Pane != "" {
				cp := liveAfter
				livePtr = &cp
			}
			sp.deliverToSnapshot(dctx, ref.name, []*Trigger{t}, livePtr, false, ref)
			dcancel()
		}
		sp.mu.Lock()
		trigStatus := t.Status
		sp.mu.Unlock()

		result["trigger"] = t.ID
		result["interrupted"] = interrupted
		if interrupted {
			result["interrupt_mode"] = interruptMode
		}
		if interruptErr != nil {
			result["interrupt_error"] = interruptErr.Error()
		}
		if trigStatus == "delivered" {
			result["status"] = "delivered"
		} else {
			result["status"] = "queued"
			result["queued"] = queued + 1
		}
		writeJSON(w, 202, result)
		return
	}

	sp.cancelWorkerOneShotRetireLocked(wk.Name)
	if wk.Hibernating {
		sp.recordWorkerActivityLocked(wk.Name, now)
	} else {
		sp.transitionWorkerPromptLocked(wk, workerTransitionManualSend, now)
	}
	// Queued for this run only: a newer run under the name never receives it.
	t := sp.ingestLocked("router", orStr(body.Thread, wk.Thread), routerName, body.Text, "", wk.Name, "", map[string]string{triggerMetaToWorker: wk.ID})
	sp.mu.Unlock()
	result["trigger"], result["status"], result["queued"] = t.ID, "queued", queued+1
	writeJSON(w, 202, result)
}

func (sp *Super) workerSendBusySnapshotLocked(w *Worker, live liveAgent, probeFailed bool, now time.Time) (status string, queued int, seconds int64) {
	name, prompt := w.Name, sp.workerPromptAt[w.Name]
	inFlight := !prompt.IsZero()
	for _, t := range sp.st.Triggers {
		if t != nil && t.Status == "queued" && slices.Contains(t.Targets, name) && !sp.isQuarantinedTriggerLocked(t) &&
			(t.Meta[triggerMetaToWorker] == "" || t.Meta[triggerMetaToWorker] == w.ID) { // not one for an earlier run
			queued++
			inFlight = inFlight || sp.workerQueueDelivering[queueTarget{t, name}] > 0
		}
	}
	status = firstNonEmpty(sp.workerDisplayStatusLocked(w, live.Status, now).status, workerStatusUnknown)
	idle := status == workerStatusIdle || status == workerStatusDone
	var since time.Time
	switch {
	case sp.workerStopLocked(w) != nil:
		return "stopping", queued, 0
	case w.Hibernating:
		return "hibernating", queued, 0
	case live.LaunchPending || status == workerStatusStarting:
		status, since = workerStatusStarting, w.CreatedAt
	case status == workerStatusWorking || (idle && inFlight):
		status, since = workerStatusWorking, prompt
		if w.Status == workerStatusWorking {
			since = sp.workerTurnAt[name]
		}
	case status == workerStatusBlocked:
		since = sp.workerBlockedAt[name]
	case idle && probeFailed:
		status = workerStatusUnknown
	}
	if !since.IsZero() {
		seconds = max(0, int64(now.Sub(since)/time.Second))
	}
	return status, queued, seconds
}

func (s *Server) superQueueCancel(w http.ResponseWriter, r *http.Request) {
	var body struct{ ID string }
	if !decode(w, r, &body) {
		return
	}
	id := strings.TrimPrefix(strings.TrimSpace(body.ID), "#")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "trigger ID is required"})
		return
	}
	sp := s.sup
	sp.mu.Lock()
	t := sp.st.trigger(id)
	code, result := http.StatusOK, map[string]any{"ok": true, "trigger": id}
	switch {
	case t == nil || sp.isQuarantinedTriggerLocked(t):
		code, result = http.StatusNotFound, map[string]any{"error": "trigger not found"}
	case t.Status != "queued" || t.Source == "chat" || len(t.Targets) == 0 ||
		slices.ContainsFunc(t.Targets, func(name string) bool {
			return name == routerName || sp.workerQueueDelivering[queueTarget{t, name}] != 0
		}):
		code, result = http.StatusConflict, map[string]any{"error": "only undelivered worker messages can be canceled"}
	default:
		for _, target := range t.Targets {
			delete(sp.queueTimedOut, queueTarget{t, target})
		}
		t.Targets = nil
		sp.ignoreWorkerTriggerLocked(t, timerRunStatusSkipped, "queued message canceled", sp.now())
	}
	sp.mu.Unlock()
	writeJSON(w, code, result)
}

func (s *Server) superReport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Worker string `json:"worker"`
		Pane   string `json:"pane"`
		Text   string `json:"text"`
		Done   bool   `json:"done"`
	}
	if !decode(w, r, &body) {
		return
	}
	name := body.Worker
	if name == "" && body.Pane != "" {
		// A worker on another computer reports through that computer's token.
		if _, d := s.identity(r); d != nil && d.Kind == "machine" {
			body.Pane = join(body.Pane, d.ID)
		}
	}
	if err := s.sup.reportWorkerWithOpts(name, body.Pane, strings.TrimSpace(body.Text), body.Done); err != nil {
		code := http.StatusNotFound
		if err == errWorkerReportUnknownPane {
			code = http.StatusBadRequest
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) superSubscribe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Worker string `json:"worker"`
		Thread string `json:"thread"`
		Off    bool   `json:"off"`
	}
	if !decode(w, r, &body) {
		return
	}
	sp := s.sup
	sp.mu.Lock()
	defer sp.mu.Unlock()
	wk := sp.lookupWorkerLocked(body.Worker)
	if wk == nil || body.Thread == "" {
		writeJSON(w, 400, map[string]any{"error": "worker and thread are required"})
		return
	}
	if body.Thread == mainThread && !body.Off {
		writeJSON(w, 400, map[string]any{"error": "chat:main always routes to the router"})
		return
	}
	th := sp.threadLocked(body.Thread)
	if body.Off {
		th.Subscribers = remove(th.Subscribers, wk.Name)
	} else if !contains(th.Subscribers, wk.Name) {
		th.Subscribers = append(th.Subscribers, wk.Name)
	}
	sp.changedLocked()
	writeJSON(w, 200, map[string]any{"thread": th.ID, "subscribers": th.Subscribers})
}

func uniqueNonEmptyStrings(list []string) []string {
	out := make([]string, 0, len(list))
	seen := make(map[string]bool, len(list))
	for _, raw := range list {
		s := strings.TrimSpace(raw)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func (s *Server) superStop(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Worker  string   `json:"worker"`
		Workers []string `json:"workers,omitempty"`
		Force   bool     `json:"force,omitempty"`
	}
	if !decode(w, r, &body) {
		return
	}
	var rawTargets []string
	if strings.TrimSpace(body.Worker) != "" {
		rawTargets = append(rawTargets, body.Worker)
	}
	rawTargets = append(rawTargets, body.Workers...)
	targets := uniqueNonEmptyStrings(rawTargets)
	if len(targets) <= 1 {
		target := ""
		if len(targets) == 1 {
			target = targets[0]
		}
		code, res := s.stopWorker(r.Context(), target, body.Force)
		writeJSON(w, code, res)
		return
	}

	type batchItem struct {
		Worker string         `json:"worker"`
		OK     bool           `json:"ok"`
		Status int            `json:"status"`
		Result map[string]any `json:"result,omitempty"`
		Error  string         `json:"error,omitempty"`
	}
	results := make([]batchItem, len(targets))
	sem := make(chan struct{}, min(len(targets), 8))
	var wg sync.WaitGroup
	for i, name := range targets {
		wg.Add(1)
		go func(idx int, workerName string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			code, res := s.stopWorker(r.Context(), workerName, body.Force)
			item := batchItem{
				Worker: workerName,
				OK:     code >= 200 && code < 300,
				Status: code,
			}
			if item.OK {
				item.Result = res
			} else if errMsg, _ := res["error"].(string); errMsg != "" {
				item.Error = errMsg
			} else {
				item.Error = fmt.Sprintf("HTTP %d", code)
			}
			results[idx] = item
		}(i, name)
	}
	wg.Wait()

	var stopped, failed []string
	firstErrCode := 0
	for _, item := range results {
		if item.OK {
			stopped = append(stopped, item.Worker)
		} else {
			failed = append(failed, item.Worker)
			if firstErrCode == 0 {
				firstErrCode = item.Status
			}
		}
	}
	respCode := http.StatusOK
	if len(failed) == len(results) && firstErrCode >= 400 {
		respCode = firstErrCode
	} else if len(failed) > 0 {
		respCode = http.StatusMultiStatus
	}
	writeJSON(w, respCode, map[string]any{
		"ok":      len(failed) == 0,
		"stopped": stopped,
		"failed":  failed,
		"results": results,
	})
}

// superAnswer: the router answers a dialog a worker is stuck on, by choice
// number, label words or "esc", as a page does (answerDialog): only once, and
// never one a page or the terminal already answered. It names the dialog by its
// showing (ask), as its notice gave it; one that names none, or one gone, gets
// the dialog up now to answer instead. The human sees what it picked.
func (s *Server) superAnswer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Worker string `json:"worker"`
		Choice string `json:"choice"`
		Ask    string `json:"ask"` // the showing it was told of (routerAsk)
	}
	if !decode(w, r, &body) {
		return
	}
	sp := s.sup
	sp.mu.Lock()
	wk := sp.lookupWorkerLocked(body.Worker)
	var ref workerRef
	valid := wk != nil && !wk.Ended && !wk.Stopped && !wk.Hibernating && wk.PaneID != ""
	if valid {
		ref = sp.workerRefLocked(wk)
	}
	sp.mu.Unlock()
	if !valid {
		writeJSON(w, 404, map[string]any{"error": "no running worker " + body.Worker})
		return
	}
	pick := askPick{named: body.Choice}
	if strings.EqualFold(strings.TrimSpace(body.Choice), "esc") {
		pick = askPick{key: "esc"}
	}
	current := func() bool { return sp.activeWorkerRefCurrent(ref) }
	other := func(up routerAsk, state string) {
		writeJSON(w, 409, map[string]any{"code": "ask_changed", "state": state, "error": fmt.Sprintf("nothing was answered: %s shows this dialog now. To answer it: `%s`\n%s%s",
			body.Worker, up.answerCmd(sp.cliBin(), body.Worker), up.request, up.choices)})
	}
	var c Choice
	var err error
	if body.Ask != "" {
		c, err = s.answerDialog(r.Context(), ref.paneID, body.Ask, "", pick, current)
		var ae *askError
		if errors.As(err, &ae) && ae.status == http.StatusConflict && ae.state != "" && ae.state != askSending {
			if up, e := sp.askText(r.Context(), ref.paneID); e == nil && up.id != "" && up.id != body.Ask {
				other(up, ae.state)
				return
			}
		}
	} else { // for no dialog: Esc alone, and only with none up
		up, e := sp.askText(r.Context(), ref.paneID)
		local, _ := split(ref.paneID)
		switch {
		case e != nil:
			err = e
		case up.id != "":
			other(up, askChanged)
			return
		case pick.key != "esc" || s.desk.redrawing(local):
			writeJSON(w, 409, map[string]any{"error": body.Worker + " isn't showing a dialog now"})
			return
		case !current():
			err = &askError{status: 409, msg: "worker state changed before answer"}
		default:
			// Always allow escaping non-standard submenus/banners (e.g. Codex hooks
			// detail tables or startup overlays) even when no dialog shows.
			c, err = Choice{Label: "Esc"}, s.herdr.Call(r.Context(), "pane.send_keys", map[string]any{"pane_id": ref.paneID, "keys": []string{"esc"}}, nil)
		}
	}
	if err != nil { // a bridge's answer it hasn't confirmed (202) included: not taken yet
		answerFailed(w, err, map[string]string{askSending: "ask_sending"}, "ask_changed")
		return
	}
	label := cmp.Or(strings.Join(strings.Fields(c.Label), " "), "Esc")
	sp.mu.Lock()
	if cur := sp.activeWorkerForRefLocked(ref); cur != nil {
		sp.noteAnsweredLocked(cur)
		sp.addEntryLocked("event", cur.Thread, "替 "+cur.Name+" 选了："+clip(label, 80), cur.Name, "info")
	}
	sp.mu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true, "picked": label})
}

// superAskAnswer answers a dialog from the to-do queue, a pane's live card or
// the Worker drawer: a choice by its index, Enter/Esc, or text typed as the
// answer to a question that takes it, through answerDialog, so it lands only
// on the showing the human saw (interaction; else id, the dialog's content
// fingerprint, for a page or app that names no showing) and only once; the
// Hub turns the choice into keys, or a bridge's own answer.
func (s *Server) superAskAnswer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Pane        string  `json:"pane"`
		ID          string  `json:"id"`
		Interaction string  `json:"interaction"`
		Choice      *int    `json:"choice"`
		Key         string  `json:"key"`  // "enter" | "esc"
		Text        *string `json:"text"` // one line, never a terminal's control sequence
	}
	if !decode(w, r, &body) {
		return
	}
	pick, ok := askPick{choice: body.Choice, key: body.Key}, false
	switch {
	case body.Pane == "" || body.ID == "":
	case body.Text != nil:
		pick.text = strings.TrimSpace(*body.Text)
		ok = body.Choice == nil && body.Key == "" && pick.text != "" && !strings.ContainsFunc(pick.text, unicode.IsControl)
	default:
		ok = (body.Choice == nil) != (body.Key == "") && (body.Key == "" || body.Key == "enter" || body.Key == "esc")
	}
	if !ok {
		writeJSON(w, 400, map[string]any{"error": "pane, id and one of choice, key (enter|esc) or text (one line, not blank) are required"})
		return
	}
	_, err := s.answerDialog(r.Context(), body.Pane, body.Interaction, body.ID, pick, nil)
	var ae *askError
	if took := err == nil || errors.As(err, &ae) && ae.status == http.StatusAccepted; took {
		s.sup.touchPaneActivity(body.Pane)
	}
	if err != nil {
		answerFailed(w, err, map[string]string{askSending: "ask_sending"}, "ask_changed")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

const (
	defaultShowScreenLines     = 80
	defaultShowWithScreenLines = 40
	maxShowScreenLines         = 2000
)

func normalizeShowScreenSource(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "-", "_")
	switch s {
	case "", "visible", "recent_unwrapped", "recent", "detection", "transcript":
		return s, true
	case "full":
		return "recent_unwrapped", true
	default:
		return "", false
	}
}

func parseShowScreenQuery(q url.Values) (src string, lines int, errMsg string) {
	src, ok := normalizeShowScreenSource(q.Get("source"))
	if !ok {
		return "", 0, "invalid screen source (supported: visible | recent-unwrapped | full | recent | detection | transcript)"
	}
	lines = -1
	if rawLines := strings.TrimSpace(q.Get("lines")); rawLines != "" {
		n, err := strconv.Atoi(rawLines)
		if err != nil || n <= 0 || n > maxShowScreenLines {
			return "", 0, fmt.Sprintf("lines must be an integer between 1 and %d", maxShowScreenLines)
		}
		lines = n
	}
	return src, lines, ""
}

func queryBoolTrue(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func (s *Server) readWorkerTranscriptFallback(wk *Worker, lines, defaultLines int) (string, int) {
	return s.readWorkerTranscriptTail(wk, lines, defaultLines, true)
}

func (s *Server) readWorkerTranscriptTail(wk *Worker, lines, defaultLines int, fallback bool) (string, int) {
	if s == nil || wk == nil || workerMachineID(wk) != "" || wk.Kind == "" {
		return "", 0
	}
	sess := strings.TrimSpace(wk.Session)
	if sess == "" {
		if ended := s.findEndedForWorker(wk); ended != nil && ended.Session != "" {
			sess = strings.TrimSpace(ended.Session)
		}
	}
	localPane, _ := split(wk.PaneID)
	txKind := s.resolveTranscriptKind(wk.Kind)
	isNative := txKind == "claude" || txKind == "codex" || txKind == "agy" || txKind == windowsCodexKind
	var txPath, txFormat string
	if sess != "" {
		// Avoid claiming a dead pane on native CLIs when reading an ended worker.
		lookupPane := localPane
		if isNative && fallback {
			lookupPane = ""
		}
		txPath, txFormat = s.findTranscript(txKind, "id", sess, lookupPane, wk.Cwd)
	} else if localPane != "" && !isNative {
		// Bridge/ACP kinds resolve by exact per-pane meta without heuristic cwd
		// guessing; never guess across cwd for ended native CLIs without a session.
		txPath, txFormat = s.findTranscript(txKind, "", "", localPane, wk.Cwd)
	} else if localPane != "" && !fallback {
		if claimedPath := claimedTranscriptForPane(localPane); claimedPath != "" {
			txPath, txFormat = claimedPath, txKind
		}
	}
	if txPath == "" {
		return "", 0
	}
	tr := newTranscript(txPath, txFormat)
	tr.openTail()
	msgs := tr.view()
	if len(msgs) == 0 {
		return "", 0
	}
	maxLines := lines
	if maxLines <= 0 {
		maxLines = defaultLines
	}
	if maxLines <= 0 {
		maxLines = defaultShowScreenLines
	}
	text := formatWorkerTranscriptTail(wk, sess, msgs, maxLines, fallback)
	if text == "" {
		return "", 0
	}
	return text, maxLines
}

func formatWorkerTranscriptFallback(wk *Worker, sess string, msgs []*Message, maxLines int) string {
	return formatWorkerTranscriptTail(wk, sess, msgs, maxLines, true)
}

func formatWorkerTranscriptTail(wk *Worker, sess string, msgs []*Message, maxLines int, fallback bool) string {
	if wk == nil || len(msgs) == 0 {
		return ""
	}
	if maxLines <= 0 {
		maxLines = defaultShowScreenLines
	}
	var bodyLines []string
	appendEntry := func(prefix, text string) {
		text = strings.TrimSpace(strings.ToValidUTF8(text, "\ufffd"))
		if text == "" {
			return
		}
		parts := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		for i, l := range parts {
			if i == 0 {
				bodyLines = append(bodyLines, prefix+l)
			} else {
				bodyLines = append(bodyLines, "  "+l)
			}
		}
	}
	for _, m := range msgs {
		if m == nil {
			continue
		}
		switch m.Kind {
		case "user":
			appendEntry("[user] ", clip(oneLine(m.Text), 240))
		case "assistant":
			tag := "[assistant] "
			if m.Error {
				tag = "[assistant error] "
			} else if m.Phase == "interim" {
				tag = "[assistant interim] "
			}
			appendEntry(tag, m.Text)
		case "tool":
			name := firstNonEmpty(strings.TrimSpace(m.Name), "tool")
			detail := firstNonEmpty(strings.TrimSpace(m.Summary), clip(oneLine(m.Input), 160))
			status := ""
			if m.Error {
				status = " [error]"
			}
			line := name + status
			if detail != "" {
				line += ": " + detail
			}
			appendEntry("[tool] ", line)
		case "ask":
			appendEntry("[ask] ", firstNonEmpty(m.Text, m.Input))
		}
	}
	if len(bodyLines) == 0 {
		return ""
	}
	if len(bodyLines) > maxLines {
		bodyLines = bodyLines[len(bodyLines)-maxLines:]
	}
	body := strings.Join(bodyLines, "\n")
	const maxWorkerTranscriptFallbackBytes = 128 << 10
	if len(body) > maxWorkerTranscriptFallbackBytes {
		cut := len(body) - maxWorkerTranscriptFallbackBytes
		for cut < len(body) && (body[cut]&0xC0) == 0x80 {
			cut++
		}
		body = "... (truncated)\n" + body[cut:]
	}
	var header string
	if fallback {
		header = fmt.Sprintf("[transcript fallback] worker %s has no live terminal pane (status=%s, session=%s)\n",
			wk.Name, workerDisplayStatusText(wk), orStr(sess, "-"))
	} else {
		header = fmt.Sprintf("[transcript] worker %s (status=%s, session=%s)\n",
			wk.Name, workerDisplayStatusText(wk), orStr(sess, "-"))
	}
	return header + body + "\n"
}

func (s *Server) readWorkerScreen(ctx context.Context, name, src string, lines, defaultLines int) (text, usedSrc string, usedLines, errStatus int, errMsg string, readErr error) {
	sp := s.sup
	sp.mu.Lock()
	wk := sp.lookupWorkerLocked(name) // a name, or a run's w12
	if wk == nil {
		sp.mu.Unlock()
		return "", "", 0, http.StatusNotFound, "unknown worker " + name, nil
	}
	wkCopy := *cloneWorker(wk)
	ended := wk.Ended || wk.Stopped || wk.Hibernating
	paneID := wk.PaneID
	status := wk.Status
	sp.mu.Unlock()

	if src == "transcript" {
		if workerMachineID(&wkCopy) != "" {
			return "", "transcript", 0, http.StatusConflict, fmt.Sprintf("transcript source is only available for local workers (%s runs on %s)", name, wkCopy.Machine), nil
		}
		if txText, txLines := s.readWorkerTranscriptTail(&wkCopy, lines, defaultLines, ended || paneID == ""); txText != "" {
			return txText, "transcript", txLines, 0, "", nil
		}
		return "", "transcript", 0, http.StatusConflict, fmt.Sprintf("worker %s has no local transcript available (status=%s)", name, status), nil
	}
	if ended || paneID == "" {
		if status == workerStatusDone || status == workerStatusGone || wkCopy.Ended && status == workerStatusIdle {
			if txText, txLines := s.readWorkerTranscriptFallback(&wkCopy, lines, defaultLines); txText != "" {
				return txText, "transcript", txLines, 0, "", nil
			}
		}
		return "", "", 0, http.StatusConflict, fmt.Sprintf("worker %s has no live terminal pane (status=%s)", name, status), nil
	}
	if s.herdr == nil {
		return "", "", 0, http.StatusServiceUnavailable, "herdr unavailable", nil
	}
	usedSrc = src
	if usedSrc == "" {
		if status == workerStatusWorking || status == workerStatusStarting {
			usedSrc = "visible"
		} else {
			usedSrc = "recent_unwrapped"
		}
	}
	usedLines = lines
	if usedLines < 0 {
		if usedSrc == "detection" {
			usedLines = 0
		} else {
			usedLines = defaultLines
		}
	}
	res, err := s.herdr.Read(ctx, paneID, usedSrc, "text", usedLines)
	if err != nil {
		return "", usedSrc, usedLines, http.StatusBadGateway, err.Error(), err
	}
	return res.Text, usedSrc, usedLines, 0, "", nil
}

func (s *Server) superShow(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	q := r.URL.Query()
	owner := s.isOwnerInteraction(r)
	if strings.HasPrefix(strings.TrimPrefix(strings.TrimSpace(id), "#"), approvalTokenPrefix) && !owner {
		writeOwnerInteractionRequired(w)
		return
	}
	screenOnly := queryBoolTrue(q.Get("screen"))
	withScreen := queryBoolTrue(q.Get("with_screen"))

	ctxTurns := 0
	if rawCtx := strings.TrimSpace(q.Get("context")); rawCtx != "" {
		n, err := strconv.Atoi(rawCtx)
		if err != nil || n < 0 || n > maxShowContextTurns {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("context must be an integer between 0 and %d", maxShowContextTurns)})
			return
		}
		ctxTurns = n
	}
	sameTopic := queryBoolTrue(q.Get("same_topic"))
	if sameTopic && ctxTurns == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "same_topic requires context > 0"})
		return
	}
	if ctxTurns > 0 && (screenOnly || withScreen) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "context cannot be combined with screen or with_screen"})
		return
	}
	if ctxTurns > 0 {
		out, badReq, ok := s.sup.showEntryWithContext(id, ctxTurns, sameTopic, owner)
		if badReq != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": badReq})
			return
		}
		if !ok {
			http.Error(w, "nothing found for "+id+" (ids look like t12, e12, m12, a thread like chat:main, or a worker name)", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		io.WriteString(w, out)
		return
	}

	if screenOnly {
		if !owner {
			writeOwnerInteractionRequired(w)
			return
		}
		s.superShowWorkerScreen(w, r, id)
		return
	}
	var screenSrc string
	screenLines := -1
	if withScreen {
		if !owner {
			writeOwnerInteractionRequired(w)
			return
		}
		var errMsg string
		screenSrc, screenLines, errMsg = parseShowScreenQuery(q)
		if errMsg != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": errMsg})
			return
		}
	}
	foldTask := queryBoolTrue(q.Get("fold")) && !queryBoolTrue(q.Get("full"))
	if out, ok := s.sup.showWithOptions(id, owner, foldTask); ok {
		if strings.HasPrefix(out, "thread ") {
			if older := threadHistory(s.sup.readDB(), id, 1<<62, 40); len(older) > 15 {
				out += fmt.Sprintf("  … %d older triggers in history (SQLite)\n", len(older)-15)
			}
		}
		if withScreen && strings.HasPrefix(out, "worker ") {
			text, usedSrc, usedLines, errStatus, errMsg, _ := s.readWorkerScreen(r.Context(), id, screenSrc, screenLines, defaultShowWithScreenLines)
			if errStatus == 0 {
				header := fmt.Sprintf("\nscreen (%s):\n", usedSrc)
				if usedLines > 0 {
					header = fmt.Sprintf("\nscreen (%s, %d lines):\n", usedSrc, usedLines)
				}
				out += header + text
				if text != "" && !strings.HasSuffix(text, "\n") {
					out += "\n"
				}
			} else if errStatus == http.StatusConflict {
				out += fmt.Sprintf("\nscreen: unavailable (%s)\n", errMsg)
			} else {
				out += fmt.Sprintf("\nscreen: error (%s)\n", errMsg)
			}
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		io.WriteString(w, out)
		return
	}
	http.Error(w, "nothing found for "+id+" (ids look like t12, e12, m12, apv_<token>, w12 for a current worker run, a thread like chat:main, or a worker name)", 404)
}

func (s *Server) superShowWorkerScreen(w http.ResponseWriter, r *http.Request, name string) {
	src, lines, errMsg := parseShowScreenQuery(r.URL.Query())
	if errMsg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": errMsg})
		return
	}
	text, _, _, errStatus, errMsg, readErr := s.readWorkerScreen(r.Context(), name, src, lines, defaultShowScreenLines)
	if readErr != nil {
		fail(w, readErr)
		return
	}
	if errStatus != 0 {
		writeJSON(w, errStatus, map[string]any{"error": errMsg})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.WriteString(w, text)
	if text != "" && !strings.HasSuffix(text, "\n") {
		io.WriteString(w, "\n")
	}
}

// superWorker returns the full, unslimmed detail for one worker (including full
// last_report, last_error, task, and session) plus its archived history entry
// when present. /api/super stays slimmed to 240-rune summaries for list views.
func (s *Server) superWorker(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing worker name"})
		return
	}
	sp := s.sup
	sp.mu.Lock()
	wk := sp.st.Workers[name]
	if wk == nil {
		sp.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "unknown worker"})
		return
	}
	cp := cloneWorkerForDisplay(wk, sp.workerDisplayStatusLocked(wk, "", sp.now()), sp.workerRunLocked(wk))
	cp.TaskClipped = false
	cp.LastReportClipped = false
	cp.LastErrorClipped = false
	cp.NoteClipped = false
	sp.mu.Unlock()

	ended := s.findEndedForWorker(cp)
	if cp.Session == "" && ended != nil && ended.Session != "" {
		cp.Session = ended.Session
	}
	s.withWorkerSIDs([]*Worker{cp})
	s.withWorkerActions([]*Worker{cp})
	resp := map[string]any{"worker": cp}
	if ended != nil {
		resp["history"] = s.endedViews([]*Ended{ended})[0]
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) superList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	activeOnly := queryBoolTrue(q.Get("active"))
	includeAll := queryBoolTrue(q.Get("all"))
	if activeOnly && includeAll {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "active and all are mutually exclusive"})
		return
	}
	limit := 0
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "limit must be a positive integer"})
			return
		}
		limit = n
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.WriteString(w, s.sup.listWithOptions(listOpts{activeOnly: activeOnly, includeAll: includeAll, limit: limit}))
}

func (s *Server) superTriggers(w http.ResponseWriter, r *http.Request) {
	const recentLimit = 120
	const pageLimit = 2 * recentLimit
	queuedOnly := queryBoolTrue(r.URL.Query().Get("queued"))
	var before int64
	if cursor := r.URL.Query().Get("before"); cursor != "" {
		before = idNum(cursor)
		if before <= 0 || cursor != "t"+strconv.FormatInt(before, 10) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid trigger cursor"})
			return
		}
	}
	owner := s.isOwnerInteraction(r)
	sp := s.sup
	sp.mu.Lock()
	ts := sp.st.Triggers
	cutoff := max(0, len(ts)-recentLimit)
	end := len(ts)
	if before != 0 {
		// Ingestion and restart recovery keep trigger IDs in ascending order.
		end = sort.Search(len(ts), func(i int) bool { return idNum(ts[i].ID) >= before })
	}
	out := make([]*Trigger, 0, min(end, pageLimit))
	var nextBefore string
	for i := end - 1; i >= 0; i-- {
		t := ts[i]
		if t == nil || (queuedOnly && (t.Status != "queued" || sp.isQuarantinedTriggerLocked(t))) {
			continue
		}
		// Keep recent history plus every queued trigger. Only the feed page is capped.
		if i < cutoff && t.Status != "queued" {
			continue
		}
		if len(out) == pageLimit {
			nextBefore = out[len(out)-1].ID
			break
		}
		cp := *t
		if !owner {
			cp.ApprovalToken = ""
		}
		cp.Targets = slices.Clone(t.Targets)
		cp.Text = clip(cp.Text, 600)
		// Keep summaries internal so the inbox's text preview stays bounded.
		if _, hasSummary := cp.Meta[triggerMetaSummary]; hasSummary {
			cp.Meta = cloneStringMap(cp.Meta)
			delete(cp.Meta, triggerMetaSummary)
		}
		out = append(out, &cp)
	}
	includeThreads := before == 0 && !queuedOnly
	ths := []*Thread{}
	if includeThreads {
		for _, th := range sp.st.Threads {
			cp := *th
			cp.Subscribers = slices.Clone(th.Subscribers)
			cp.Triggers = slices.Clone(th.Triggers)
			ths = append(ths, &cp)
		}
	}
	resp := map[string]any{"triggers": out}
	if queuedOnly {
		resp["queue_timeouts"] = sp.queueTimeoutsLocked(false)
	}
	sp.mu.Unlock()
	if nextBefore != "" {
		resp["next_before"] = nextBefore
	}
	if includeThreads {
		sort.Slice(ths, func(i, j int) bool { return ths[i].LastAt.After(ths[j].LastAt) })
		resp["threads"] = ths[:min(len(ths), 40)]
	}
	w.Header().Add("Vary", "Authorization")
	w.Header().Add("Vary", "Cookie")
	writeJSONETag(w, r, resp)
}

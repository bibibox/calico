package calico

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

// routerEngineWebKinds are the web-facing RouterKind values that can run as
// the Calico router: the three native Router-capable agents plus built-in
// bridge engines (Cursor, Pi, Oh My Pi). Doubao and Windows Codex remain
// worker-only and are rejected as RouterKind.
var routerEngineWebKinds = []string{"claude", "codex", "antigravity", "cursor", "pi", "omp"}

// isRouterKind reports whether a canonical herdr kind is allowed to run as
// the Calico router.
func isRouterKind(canon string) bool {
	for _, webKind := range routerEngineWebKinds {
		if kinds[webKind] == canon {
			return true
		}
	}
	return false
}

// RouterEngineView is one installed, Router-capable engine offered by the
// Plan B header switcher. Kind is the web Settings.RouterKind value
// ("antigravity" maps to the herdr canonical kind "agy").
type RouterEngineView struct {
	Kind            string `json:"kind"`
	Label           string `json:"label"`
	Bin             string `json:"bin,omitempty"`
	Installed       bool   `json:"installed"`
	OverrideCommand string `json:"override_command,omitempty"`
	Custom          bool   `json:"custom,omitempty"`
	Plugin          bool   `json:"plugin,omitempty"`
	Protocol        string `json:"protocol,omitempty"`
}

// routerEngineViews detects the Router-capable engines through `lookup`
// (binary name -> resolved path, "" when missing). Production binds lookup to
// findBin against the server home; tests inject a deterministic map.
func routerEngineViews(lookup func(binName string) string) []RouterEngineView {
	views := make([]RouterEngineView, 0, len(routerEngineWebKinds))
	for _, webKind := range routerEngineWebKinds {
		canon := kinds[webKind]
		bin := ""
		if lookup != nil {
			bin = strings.TrimSpace(lookup(binForKind(canon)))
		}
		views = append(views, RouterEngineView{
			Kind:      webKind,
			Label:     agentNames[canon],
			Bin:       bin,
			Installed: bin != "",
		})
	}
	return views
}

// engineBinLookup returns the configured/test-injected binary lookup.
func (s *Server) engineBinLookup() func(string) string {
	if s.engineLookup != nil {
		return s.engineLookup
	}
	return func(name string) string { return findBin(name, s.home) }
}

// engineCmdLookup resolves a configured override or plugin command using the
// test-injected engineLookup when present, otherwise resolvePluginCommand.
func (s *Server) engineCmdLookup(cmd string) string {
	if s.engineLookup != nil {
		return strings.TrimSpace(s.engineLookup(cmd))
	}
	return resolvePluginCommand(cmd, s.home)
}

// installedRouterEngines returns all Router-capable engines installed on this
// machine (built-in router engines plus installed local standalone plugins),
// in fixed UI order.
func (s *Server) installedRouterEngines() []RouterEngineView {
	views := routerEngineViews(s.engineBinLookup())
	for i := range views {
		canon := kinds[views[i].Kind]
		if isBridgeKind(canon) {
			continue
		}
		if ov, _, ok := s.effectiveEngineOverride(canon); ok && strings.TrimSpace(ov.Command) != "" {
			bin := s.engineCmdLookup(ov.Command)
			views[i].OverrideCommand = ov.Command
			views[i].Custom = true
			views[i].Bin = bin
			views[i].Installed = bin != ""
		}
	}
	for _, p := range s.localAgentPlugins().Plugins {
		if p.BuiltinOverride {
			continue
		}
		bin := s.engineCmdLookup(p.Command)
		if bin == "" {
			continue
		}
		views = append(views, RouterEngineView{
			Kind:      p.ID,
			Label:     p.Label,
			Bin:       bin,
			Installed: true,
			Plugin:    true,
			Protocol:  p.Protocol,
		})
	}
	return slices.DeleteFunc(views, func(v RouterEngineView) bool { return !v.Installed })
}

// isRouterEngineInstalled validates that webKind is a Router-capable engine
// (built-in or local standalone plugin) and is currently installed on this
// machine, returning its canonical kind and normalized web kind.
func (s *Server) isRouterEngineInstalled(webKind string) (canon, resolvedWebKind string, installed bool) {
	wk := normalizeRouterWebKind(webKind)
	c, ok := kinds[wk]
	var plugin *AgentPluginSpec
	if !ok || !slices.Contains(routerEngineWebKinds, wk) {
		plugin = s.localStandalonePlugin(wk)
		if plugin == nil {
			return "", "", false
		}
		wk = plugin.ID
		c = plugin.ID
	}
	var resolvedBin string
	switch {
	case plugin != nil:
		resolvedBin = s.engineCmdLookup(plugin.Command)
	case !isBridgeKind(c):
		if ov, _, hasOv := s.effectiveEngineOverride(c); hasOv && strings.TrimSpace(ov.Command) != "" {
			resolvedBin = s.engineCmdLookup(ov.Command)
		} else {
			resolvedBin = s.engineBinLookup()(binForKind(c))
		}
	default:
		resolvedBin = s.engineBinLookup()(binForKind(c))
	}
	if resolvedBin == "" {
		return c, wk, false
	}
	return c, wk, true
}

// superRouterEngines reports the Router-capable engines actually installed on
// this machine (built-in router engines plus installed local standalone plugins),
// in fixed UI order, plus the currently persisted RouterKind.
func (s *Server) superRouterEngines(w http.ResponseWriter, r *http.Request) {
	current := s.sup.effectiveRouterKind()
	installed := s.installedRouterEngines()
	writeJSON(w, http.StatusOK, map[string]any{
		"engines": installed,
		"current": current,
	})
}

type switchRouterEngineRequest struct {
	Kind           string `json:"kind"`
	Model          string `json:"model"`
	Effort         string `json:"effort"`
	EffortExplicit bool   `json:"effort_explicit,omitempty"`
	Confirm        bool   `json:"confirm"`
	Force          bool   `json:"force,omitempty"`
	Cancel         bool   `json:"cancel,omitempty"`
}

// PendingEngineSwitchView is the JSON summary of a queued cross-engine switch
// waiting for the active router turn to finish, surfaced via /api/super SSE
// snapshots and POST /api/super/router/engine responses.
type PendingEngineSwitchView struct {
	Kind           string    `json:"kind"`
	Label          string    `json:"label,omitempty"`
	Model          string    `json:"model,omitempty"`
	Effort         string    `json:"effort,omitempty"`
	EffortExplicit bool      `json:"effort_explicit,omitempty"`
	QueuedAt       time.Time `json:"queued_at,omitempty"`
}

type pendingEngineSwitch struct {
	Kind           string    `json:"kind"`
	Label          string    `json:"label,omitempty"`
	Model          string    `json:"model,omitempty"`
	Effort         string    `json:"effort,omitempty"`
	EffortExplicit bool      `json:"effort_explicit,omitempty"`
	QueuedAt       time.Time `json:"queued_at"`
	Seq            uint64    `json:"seq"`
}

func (p *pendingEngineSwitch) view() *PendingEngineSwitchView {
	if p == nil || p.Kind == "" {
		return nil
	}
	return &PendingEngineSwitchView{
		Kind:           p.Kind,
		Label:          p.Label,
		Model:          p.Model,
		Effort:         p.Effort,
		EffortExplicit: p.EffortExplicit,
		QueuedAt:       p.QueuedAt,
	}
}

func targetEngineLabel(webKind string, plugin *AgentPluginSpec) string {
	if plugin != nil && strings.TrimSpace(plugin.Label) != "" {
		return strings.TrimSpace(plugin.Label)
	}
	if canon, ok := kinds[webKind]; ok && agentNames[canon] != "" {
		return agentNames[canon]
	}
	return webKind
}

func normalizeRouterSwitchTarget(webKind, rawModel, rawEffort string, effortExplicit bool, plugin *AgentPluginSpec) (model, effort string, explicit bool) {
	model = strings.TrimSpace(rawModel)
	if !modelNameRe.MatchString(model) {
		model = ""
	}
	rawEffortTrim := strings.TrimSpace(rawEffort)
	explicitDefault := strings.EqualFold(rawEffortTrim, "default")
	effort = rawEffortTrim
	if explicitDefault || !modelNameRe.MatchString(effort) {
		effort = ""
	}
	if plugin != nil && !plugin.supportsEffort() {
		return model, "", false
	}
	if effort != "" {
		effort = effectiveEffort(webKind, model, effort)
		if effort == "" {
			return model, "", false
		}
		return model, effort, false
	}
	return model, "", effortExplicit || explicitDefault
}

func (sp *Super) hasPendingEngineSwitch() bool {
	if sp == nil {
		return false
	}
	sp.mu.Lock()
	has := sp.pendingEngineSwitch != nil
	sp.mu.Unlock()
	return has
}

func (sp *Super) cancelPendingEngineSwitch() (bool, string, Settings) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	had := sp.pendingEngineSwitch != nil
	sp.pendingEngineSwitch = nil
	if had {
		sp.changedLocked()
	}
	cur := sp.effectiveRouterSettingsLocked().RouterKind
	return had, cur, sp.settingsSnapshotLocked()
}

func (sp *Super) queuePendingEngineSwitch(webKind, rawModel, rawEffort string, effortExplicit bool, plugin *AgentPluginSpec, now time.Time) (view *PendingEngineSwitchView, curKind string, canceled bool, settings Settings, guardErr error) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	switch {
	case sp.handoverBusyLocked(), sp.dream != nil:
		return nil, "", false, Settings{}, ErrHandoverInProgress
	case sp.isHubUpdatingLocked():
		return nil, "", false, Settings{}, ErrHandoverHubUpdating
	}
	effPrev := sp.effectiveRouterSettingsLocked()
	curKind = effPrev.RouterKind
	wasFallback := sp.routerFallbackLocked() != nil && sp.routerFallbackLocked().Active
	// Switching back to the already-running engine while busy cancels any queued switch.
	if curKind == webKind && !wasFallback {
		had := sp.pendingEngineSwitch != nil
		sp.pendingEngineSwitch = nil
		if had {
			sp.broadcastSSELocked()
		}
		return nil, curKind, had, sp.settingsSnapshotLocked(), nil
	}
	model, effort, explicit := normalizeRouterSwitchTarget(webKind, rawModel, rawEffort, effortExplicit, plugin)
	sp.pendingEngineSwitchSeq++
	ps := &pendingEngineSwitch{
		Kind:           webKind,
		Label:          targetEngineLabel(webKind, plugin),
		Model:          model,
		Effort:         effort,
		EffortExplicit: explicit,
		QueuedAt:       now,
		Seq:            sp.pendingEngineSwitchSeq,
	}
	sp.pendingEngineSwitch = ps
	sp.broadcastSSELocked()
	return ps.view(), curKind, false, sp.settingsSnapshotLocked(), nil
}

// superCancelSwitchRouterEngine cancels any queued cross-engine switch waiting
// behind an active router turn.
func (s *Server) superCancelSwitchRouterEngine(w http.ResponseWriter, r *http.Request) {
	canceled, curKind, settings := s.sup.cancelPendingEngineSwitch()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"canceled": canceled,
		"queued":   false,
		"current":  curKind,
		"settings": settings,
	})
}

func (sp *Super) syncResolvedEngineSwitchCards(res routerEngineSwitchResult, webKind string) {
	if res.integrations != nil && len(res.resolvedSwitchIDs) > 0 {
		sum := "已切至 " + sp.formatRouterTargetLabel(webKind, res.model)
		for _, rid := range res.resolvedSwitchIDs {
			rid := rid
			go res.integrations.SyncResolved(context.Background(), rid, sum, "")
		}
	}
}

// superSwitchRouterEngine persists a cross-engine router choice and then
// hands memory over to the old session (RequestHandover -> finishHandover ->
// RestartRouter boots the new engine) or restarts directly when no router is
// live (or when force:true explicitly bypasses ErrHandoverRouterBusy). When
// the router is currently busy and force is false, the request is queued as
// pendingEngineSwitch (last-write-wins) and automatically handed over once the
// active turn settles; switching back to the running engine cancels any queue.
// ErrHandoverInProgress and ErrHandoverHubUpdating are always enforced even
// when force:true.
func (s *Server) superSwitchRouterEngine(w http.ResponseWriter, r *http.Request) {
	var body switchRouterEngineRequest
	if !decode(w, r, &body) {
		return
	}
	if body.Cancel {
		s.superCancelSwitchRouterEngine(w, r)
		return
	}
	webKind := strings.TrimSpace(body.Kind)
	if webKind == "oh-my-pi" {
		webKind = "omp"
	}
	canon, ok := kinds[webKind]
	var plugin *AgentPluginSpec
	if !ok || !slices.Contains(routerEngineWebKinds, webKind) {
		plugin = s.localStandalonePlugin(webKind)
		if plugin == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": "unsupported router engine", "code": "invalid_engine",
			})
			return
		}
		webKind = plugin.ID
		canon = plugin.ID
	}
	if !body.Confirm {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "engine switch requires explicit confirmation", "code": "confirm_required",
		})
		return
	}
	var resolvedBin string
	switch {
	case plugin != nil:
		resolvedBin = s.engineCmdLookup(plugin.Command)
	case !isBridgeKind(canon):
		if ov, _, hasOv := s.effectiveEngineOverride(canon); hasOv && strings.TrimSpace(ov.Command) != "" {
			resolvedBin = s.engineCmdLookup(ov.Command)
		} else {
			resolvedBin = s.engineBinLookup()(binForKind(canon))
		}
	default:
		resolvedBin = s.engineBinLookup()(binForKind(canon))
	}
	if resolvedBin == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": "that engine is not installed on this machine", "code": "engine_not_installed",
		})
		return
	}

	sp := s.sup
	ctx := r.Context()
	now := sp.now()
	preflightErr := sp.handoverPreflight(ctx)
	writeQueued := func() {
		view, curKind, canceled, settingsSnap, guardErr := sp.queuePendingEngineSwitch(webKind, body.Model, body.Effort, body.EffortExplicit, plugin, now)
		if guardErr != nil {
			writeHandoverError(w, guardErr)
			return
		}
		if view == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":       true,
				"switched": false,
				"queued":   false,
				"canceled": canceled,
				"mode":     "canceled",
				"kind":     webKind,
				"current":  curKind,
				"settings": settingsSnap,
			})
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"ok":             true,
			"queued":         true,
			"switched":       false,
			"mode":           "queued",
			"kind":           webKind,
			"current":        curKind,
			"pending_switch": view,
			"settings":       settingsSnap,
		})
	}
	switch {
	case errors.Is(preflightErr, ErrHandoverInProgress), errors.Is(preflightErr, ErrHandoverHubUpdating):
		writeHandoverError(w, preflightErr)
		return
	case errors.Is(preflightErr, ErrHandoverRouterBusy):
		if !body.Force {
			writeQueued()
			return
		}
		// ErrHandoverRouterDown, nil, and (ErrHandoverRouterBusy with Force)
		// are all switchable: down or forced-busy -> direct restart with the
		// new engine; idle/done -> memory handover first.
	}

	sp.mu.Lock()
	effPrev := sp.effectiveRouterSettingsLocked()
	curKind := effPrev.RouterKind
	wasFallback := sp.routerFallbackLocked() != nil && sp.routerFallbackLocked().Active
	wasFatalRouterErr := sp.routerEngineFailedLocked()
	sp.mu.Unlock()

	forceBusy := body.Force && errors.Is(preflightErr, ErrHandoverRouterBusy)
	sameKind := curKind == webKind
	needDirectRestart := errors.Is(preflightErr, ErrHandoverRouterDown) || forceBusy || wasFatalRouterErr

	// For a normal idle cross-engine handover, trigger RequestHandover before
	// mutating Settings so a race with a newly started turn queues cleanly
	// without leaving persisted settings diverged from the running router.
	if !sameKind || wasFallback {
		if !needDirectRestart {
			pct, err := sp.RequestHandover(ctx)
			if err != nil {
				switch {
				case !body.Force && errors.Is(err, ErrHandoverRouterBusy):
					writeQueued()
					return
				case errors.Is(err, ErrHandoverRouterDown), body.Force && errors.Is(err, ErrHandoverRouterBusy):
					needDirectRestart = true
				default:
					writeHandoverError(w, err)
					return
				}
			} else {
				res := sp.applyRouterEngineSwitchWithOptions(webKind, body.Model, body.Effort, body.EffortExplicit, plugin, now)
				sp.syncResolvedEngineSwitchCards(res, webKind)
				if err := sp.writeRouterFiles(); err != nil {
					log.Printf("router files: %v", err)
				}
				writeJSON(w, http.StatusAccepted, map[string]any{
					"ok":       true,
					"settings": res.settings,
					"kind":     webKind,
					"current":  webKind,
					"switched": true,
					"mode":     "handover",
					"pct":      pct,
				})
				return
			}
		}
	}

	res := sp.applyRouterEngineSwitchWithOptions(webKind, body.Model, body.Effort, body.EffortExplicit, plugin, now)
	sp.syncResolvedEngineSwitchCards(res, webKind)
	if err := sp.writeRouterFiles(); err != nil {
		log.Printf("router files: %v", err)
	}

	resp := map[string]any{
		"ok":       true,
		"settings": res.settings,
		"kind":     webKind,
		"current":  webKind,
	}
	if res.prevKind == webKind && !res.wasFallback && !forceBusy && !res.tookOver {
		resp["switched"] = false
		resp["mode"] = "model"
		writeJSON(w, http.StatusOK, resp)
		return
	}
	resp["switched"] = true
	if wasFatalRouterErr {
		sp.archiveRouterSessionBeforeSwitch(ctx, "Calico · 切换模型前的会话（"+now.Format("01-02 15:04")+"）")
	}
	if err := sp.RestartRouter(ctx); err != nil {
		log.Printf("engine switch restart: %v", err)
	}
	resp["mode"] = "restart"
	writeJSON(w, http.StatusAccepted, resp)
}

// maybeExecutePendingEngineSwitch drains a queued cross-engine switch on the
// first safe idle/down window after the active router turn finishes. Returns
// true when a queued switch was executed (or cleared on fatal error) so the
// caller skips redundant handover checks on the same tick.
func (sp *Super) maybeExecutePendingEngineSwitch(ctx context.Context, live map[string]liveAgent, now time.Time) bool {
	if sp == nil || sp.s == nil {
		return false
	}
	a, alive := live[routerName]
	sp.mu.Lock()
	ps := sp.pendingEngineSwitch
	if ps == nil || sp.hubUpdating || sp.hasReadyPendingUpdateLocked() || sp.routerHandoverBlockedLocked() {
		sp.mu.Unlock()
		return false
	}
	routerDown := !alive || isRouterDeadStatus(a.Status)
	routerIdle := routerAtIdleBoundary(a.Status, sp.routerStaleForPaneLocked(a))
	if !routerDown && (!routerIdle || !sp.routerAskedAt.IsZero()) {
		sp.mu.Unlock()
		return false
	}
	snap := *ps
	sp.pendingEngineSwitch = nil
	sp.hubDeliveries++
	defer sp.finishHubDelivery()
	effPrev := sp.effectiveRouterSettingsLocked()
	curKind := effPrev.RouterKind
	wasFallback := sp.routerFallbackLocked() != nil && sp.routerFallbackLocked().Active
	wasFatalRouterErr := sp.routerEngineFailedLocked()
	sp.broadcastSSELocked()
	sp.mu.Unlock()

	_, webKind, installed := sp.s.isRouterEngineInstalled(snap.Kind)
	if !installed {
		log.Printf("queued engine switch aborted: engine %q is not installed", snap.Kind)
		sp.mu.Lock()
		sp.addSilentEntryLocked("event", mainThread, "排队的引擎切换已取消："+orStr(snap.Label, snap.Kind)+" 当前未安装", "", "info")
		sp.changedLocked()
		sp.mu.Unlock()
		return true
	}
	var plugin *AgentPluginSpec
	if _, ok := kinds[webKind]; !ok || !slices.Contains(routerEngineWebKinds, webKind) {
		plugin = sp.s.localStandalonePlugin(webKind)
	}

	// Already on the target engine (e.g. switched elsewhere while queued).
	if curKind == webKind && !wasFallback {
		res := sp.applyRouterEngineSwitchWithOptions(webKind, snap.Model, snap.Effort, snap.EffortExplicit, plugin, now)
		sp.syncResolvedEngineSwitchCards(res, webKind)
		if err := sp.writeRouterFiles(); err != nil {
			log.Printf("router files: %v", err)
		}
		return true
	}

	needDirectRestart := routerDown || wasFatalRouterErr
	if !needDirectRestart {
		if _, err := sp.RequestHandover(ctx); err != nil {
			switch {
			case errors.Is(err, ErrHandoverRouterBusy), errors.Is(err, ErrHandoverHubUpdating):
				// A new turn or cutover raced with RequestHandover.
				sp.mu.Lock()
				if sp.pendingEngineSwitch == nil {
					cp := snap
					sp.pendingEngineSwitch = &cp
					sp.broadcastSSELocked()
				}
				sp.mu.Unlock()
				return true
			case errors.Is(err, ErrHandoverRouterDown):
				needDirectRestart = true
			default:
				log.Printf("queued engine switch handover failed (%s): %v", webKind, err)
				sp.mu.Lock()
				sp.addSilentEntryLocked("event", mainThread, "排队的引擎切换失败（"+orStr(snap.Label, webKind)+"），已恢复原状态："+err.Error(), "", "info")
				sp.changedLocked()
				sp.mu.Unlock()
				return true
			}
		} else {
			res := sp.applyRouterEngineSwitchWithOptions(webKind, snap.Model, snap.Effort, snap.EffortExplicit, plugin, now)
			sp.syncResolvedEngineSwitchCards(res, webKind)
			if err := sp.writeRouterFiles(); err != nil {
				log.Printf("router files: %v", err)
			}
			return true
		}
	}

	res := sp.applyRouterEngineSwitchWithOptions(webKind, snap.Model, snap.Effort, snap.EffortExplicit, plugin, now)
	sp.syncResolvedEngineSwitchCards(res, webKind)
	if err := sp.writeRouterFiles(); err != nil {
		log.Printf("router files: %v", err)
	}
	if wasFatalRouterErr {
		sp.archiveRouterSessionBeforeSwitch(ctx, "Calico · 切换模型前的会话（"+now.Format("01-02 15:04")+"）")
	}
	if err := sp.RestartRouter(ctx); err != nil {
		log.Printf("queued engine switch restart (%s): %v", webKind, err)
	}
	return true
}

type routerEngineSwitchResult struct {
	tookOver          bool // messages of a turn that waited to be tried again
	prevKind          string
	model             string
	wasFallback       bool
	resolvedSwitchIDs []string
	integrations      *IntegrationManager
	settings          Settings
}

func (sp *Super) applyRouterEngineSwitch(webKind, rawModel, rawEffort string, now time.Time) routerEngineSwitchResult {
	return sp.applyRouterEngineSwitchWithOptions(webKind, rawModel, rawEffort, false, nil, now)
}

func (sp *Super) applyRouterEngineSwitchWithOptions(webKind, rawModel, rawEffort string, effortExplicit bool, plugin *AgentPluginSpec, now time.Time) routerEngineSwitchResult {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	prev := sp.st.Settings
	effPrev := sp.effectiveRouterSettingsLocked()
	curKind := effPrev.RouterKind
	wasFallback := sp.clearRouterFallbackLocked()
	sp.pendingEngineSwitch = nil
	ns := prev // scalar-only mutation below; slices/maps are never touched
	ns.RouterKind = webKind
	model := strings.TrimSpace(rawModel)
	if !modelNameRe.MatchString(model) {
		model = ""
	}
	rawEffortTrim := strings.TrimSpace(rawEffort)
	explicitDefault := strings.EqualFold(rawEffortTrim, "default")
	effort := rawEffortTrim
	if explicitDefault || !modelNameRe.MatchString(effort) {
		effort = ""
	}
	ns.RouterModel = model
	switch {
	case plugin != nil && !plugin.supportsEffort():
		ns.RouterEffort = ""
	case effortExplicit && effort == "", explicitDefault:
		ns.RouterEffort = ""
	case effort == "":
		if plugin != nil && len(plugin.Efforts) > 0 {
			ns.RouterEffort = alignEffortToChoices(plugin.Efforts, prev.RouterEffort)
		} else {
			ns.RouterEffort = fallbackRouterEffort(webKind, model, prev.RouterEffort)
		}
	default:
		ns.RouterEffort = effectiveEffort(webKind, model, effort)
	}
	// Keep the launch-snapshot bookkeeping in sync with superSaveSettings so
	// router.pending is accurate for a pre-upgrade running router.
	if sp.routerLaunchLocked() == nil && !routerLaunchEqual(sp.routerLaunchConfigFor(effPrev), sp.routerLaunchConfigFor(ns)) {
		prevLaunch := sp.routerLaunchConfigFor(effPrev)
		if run := sp.routerRunLocked(); run != nil {
			prevLaunch.Model, prevLaunch.Effort = run[0], run[1]
		}
		sp.setRouterLaunch(prevLaunch)
	}
	sp.st.Settings = ns
	// A confirmed engine choice is a recovery action: clear the Style A fail
	// state immediately so the next SSE snapshot carries router.error:null
	// while the new engine launches, resolve any open quota-switch cards, and
	// re-queue any triggers stalled on the exhausted model, or in the turn of a
	// router held at a sign-in page.
	retrying := sp.routerRetrying
	if curKind != webKind || !sp.routerHeldLocked() { // one held stays so on the same engine, till new settings start it again (routerHeld)
		sp.clearRouterErrLocked()
	}
	sp.routerNeedsNetRebuild = false
	sp.routerRetries = 0
	sp.cancelRouterRetryLocked()
	resolvedSwitchIDs := sp.resolveOpenSwitchCardsLocked("已切至 "+sp.formatRouterTargetLabel(webKind, model), now)
	blocked := slices.Clone(sp.routerBlockedTriggersLocked())
	tookOver := retrying && len(blocked) > 0 // the restart that follows queues them, not ahead of it for the old router
	if len(blocked) > 0 && !tookOver {
		sp.requeueTriggersForRouterLocked(blocked)
		sp.clearBlockedTriggersLocked()
	}
	respSettings := sp.st.Settings
	respSettings.RouterArgs = slices.Clone(respSettings.RouterArgs)
	respSettings.EngineOverrides = cloneEngineOverrides(respSettings.EngineOverrides)
	respSettings.MorningBrief, respSettings.WeeklyReview, respSettings.StaleFollow, respSettings.ProactiveCheckin = respSettings.effectiveRoutines()
	sp.changedLocked()
	return routerEngineSwitchResult{
		tookOver:          tookOver,
		prevKind:          curKind,
		model:             model,
		wasFallback:       wasFallback,
		resolvedSwitchIDs: resolvedSwitchIDs,
		integrations:      sp.integrations,
		settings:          respSettings,
	}
}

// handoverPreflight runs the same state guards as RequestHandover without
// delivering the memory-flush prompt, so a caller can decide whether a
// handover can start before mutating persisted settings.
func (sp *Super) handoverPreflight(ctx context.Context) error {
	live, _, _ := sp.routerTickSnapshot(ctx)
	a, alive := live[routerName]
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.handoverGuardLocked(a, alive)
}

// writeHandoverError maps RequestHandover sentinel errors to the shared
// 409/503/502 contract used by /api/super/handover and the engine switch.
func writeHandoverError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrHandoverInProgress), errors.Is(err, ErrHandoverRouterBusy):
		code := "handover_in_progress"
		if errors.Is(err, ErrHandoverRouterBusy) {
			code = "router_busy"
		}
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "code": code})
	case errors.Is(err, ErrHandoverHubUpdating), errors.Is(err, ErrHandoverRouterDown):
		code := "hub_updating"
		if errors.Is(err, ErrHandoverRouterDown) {
			code = "router_down"
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": err.Error(), "code": code})
	default:
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "code": "handover_failed"})
	}
}

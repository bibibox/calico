package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------- Discovery & legacy projection

func readLocalPluginMeta(dir string) LocalPluginMeta {
	raw, err := os.ReadFile(filepath.Join(dir, ".meta.json"))
	if err != nil {
		return LocalPluginMeta{}
	}
	var meta LocalPluginMeta
	_ = json.Unmarshal(raw, &meta)
	return meta
}

func writeLocalPluginMeta(dir string, meta LocalPluginMeta) error {
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic0600(filepath.Join(dir, ".meta.json"), b)
}

func writeFileAtomic0600(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func loadLocalPluginManifestFile(path, expectedID string) (LocalPluginManifest, string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return LocalPluginManifest{}, "", err
	}
	if !fi.Mode().IsRegular() {
		return LocalPluginManifest{}, "", errors.New("plugin.json is not a regular file")
	}
	if fi.Size() > localPluginMaxManifestBytes {
		return LocalPluginManifest{}, "", fmt.Errorf("plugin.json too large (%d bytes; max %d)", fi.Size(), localPluginMaxManifestBytes)
	}
	permErr := ""
	if fi.Mode().Perm()&0o022 != 0 {
		permErr = fmt.Sprintf("plugin.json has insecure permissions (%#o); run chmod go-w %s", fi.Mode().Perm(), path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return LocalPluginManifest{}, permErr, err
	}
	var mf LocalPluginManifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		return LocalPluginManifest{}, permErr, fmt.Errorf("parse plugin.json: %w", err)
	}
	if err := validateLocalPluginManifest(&mf, expectedID); err != nil {
		return LocalPluginManifest{}, permErr, err
	}
	return mf, permErr, nil
}

func (m *LocalPluginManager) managesProviderFile(it *discoveredLocalPlugin, candidatePath string) bool {
	if it == nil || it.readOnly || it.manifest.Kind != "provider" || it.manifest.Provider != nil {
		return false
	}
	if strings.TrimSpace(it.manifest.ProviderFile) == "" {
		return false
	}
	resolved, err := m.resolveSubSpecPath(it.manifest.ProviderFile, it.resolvedDir)
	if err != nil || resolved == "" {
		return false
	}
	return sameLocalPluginFile(resolved, candidatePath)
}

func (m *LocalPluginManager) managesAgentFile(it *discoveredLocalPlugin, candidatePath string) bool {
	if it == nil || it.readOnly || it.manifest.Kind != "bridge" || it.manifest.Agent != nil {
		return false
	}
	if strings.TrimSpace(it.manifest.AgentFile) == "" {
		return false
	}
	resolved, err := m.resolveSubSpecPath(it.manifest.AgentFile, it.resolvedDir)
	if err != nil || resolved == "" {
		return false
	}
	return sameLocalPluginFile(resolved, candidatePath)
}

func (m *LocalPluginManager) discover() ([]*discoveredLocalPlugin, []LocalPluginLoadError) {
	var out []*discoveredLocalPlugin
	var errs []LocalPluginLoadError
	byID := map[string]*discoveredLocalPlugin{}

	// 1. Primary registry: ~/.calico/plugins/<id>/plugin.json
	root := m.pluginsRoot()
	if entries, err := os.ReadDir(root); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, ent := range entries {
			name := ent.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			entryPath := filepath.Join(root, name)
			lfi, err := os.Lstat(entryPath)
			if err != nil {
				continue
			}
			isSym := lfi.Mode()&os.ModeSymlink != 0
			resolved := entryPath
			if isSym {
				r, err := filepath.EvalSymlinks(entryPath)
				if err != nil {
					errs = append(errs, LocalPluginLoadError{ID: name, Path: m.displayPath(entryPath), Error: "broken symlink: " + err.Error()})
					continue
				}
				resolved = r
			}
			fi, err := os.Stat(resolved)
			if err != nil || !fi.IsDir() {
				continue
			}
			if err := validateLocalPluginID(name); err != nil {
				errs = append(errs, LocalPluginLoadError{ID: name, Path: m.displayPath(entryPath), Error: err.Error()})
				continue
			}
			mfPath := filepath.Join(resolved, "plugin.json")
			mf, permErr, err := loadLocalPluginManifestFile(mfPath, name)
			if err != nil {
				errs = append(errs, LocalPluginLoadError{ID: name, Path: m.displayPath(mfPath), Error: err.Error()})
				continue
			}
			meta := readLocalPluginMeta(resolved)
			it := &discoveredLocalPlugin{
				id:           mf.ID,
				dir:          entryPath,
				resolvedDir:  resolved,
				manifestPath: mfPath,
				manifest:     mf,
				meta:         meta,
				isSymlink:    isSym,
				permError:    permErr,
			}
			byID[it.id] = it
			out = append(out, it)
		}
	}

	// 2. Legacy read-only projection: ~/.calico/providers/*.json
	for _, cp := range discoverLegacyCLIProviders(m.calicoDir) {
		id := cp.Name()
		legacyDisp := m.displayPath(cp.Source())
		if existing := byID[id]; existing != nil {
			if !m.managesProviderFile(existing, cp.Source()) {
				existing.duplicateWarning = fmt.Sprintf("检测到旧目录存在同名配置 %s，当前以 ~/.calico/plugins/%s/ 为权威视图。", legacyDisp, id)
			}
			continue
		}
		meta := cp.Meta()
		it := &discoveredLocalPlugin{
			id:             id,
			dir:            filepath.Dir(cp.Source()),
			resolvedDir:    filepath.Dir(cp.Source()),
			manifestPath:   cp.Source(),
			readOnly:       true,
			legacySource:   legacyDisp,
			legacyProvider: cp,
			manifest: LocalPluginManifest{
				ID:          id,
				Name:        meta.Name,
				Subtitle:    meta.Subtitle,
				Description: meta.Description,
				Kind:        "provider",
				Version:     "legacy",
				Icon:        "git",
				Manager:     "CLIProvider (" + filepath.Base(cp.Source()) + ")",
			},
		}
		byID[id] = it
		out = append(out, it)
	}

	// 3. Legacy read-only projection: ~/.calico/agents/*.json
	legacyAgents := discoverLegacyAgentPlugins(m.calicoDir)
	for _, spec := range legacyAgents.Plugins {
		if spec.BuiltinOverride {
			continue
		}
		id := spec.ID
		legacyPath := filepath.Join(m.calicoDir, "agents", spec.SourceFile)
		legacyDisp := m.displayPath(legacyPath)
		if existing := byID[id]; existing != nil {
			if !m.managesAgentFile(existing, legacyPath) {
				authDisp := fmt.Sprintf("~/.calico/plugins/%s/", id)
				if existing.readOnly && existing.legacySource != "" {
					authDisp = existing.legacySource
				}
				existing.duplicateWarning = fmt.Sprintf("检测到旧目录存在同名引擎 %s，当前以 %s 为权威视图。", legacyDisp, authDisp)
			}
			continue
		}
		desc := strings.TrimSpace(spec.Description)
		if desc == "" {
			desc = fmt.Sprintf("本机 %s 引擎配置（%s）。", strings.ToUpper(spec.Protocol), spec.Command)
		}
		sub := strings.TrimSpace(spec.Subtitle)
		if sub == "" {
			sub = strings.ToUpper(spec.Protocol) + " · " + spec.Command
		}
		it := &discoveredLocalPlugin{
			id:           id,
			dir:          filepath.Join(m.calicoDir, "agents"),
			resolvedDir:  filepath.Join(m.calicoDir, "agents"),
			manifestPath: legacyPath,
			readOnly:     true,
			legacySource: legacyDisp,
			legacyAgent:  spec,
			manifest: LocalPluginManifest{
				ID:          id,
				Name:        spec.Label,
				Subtitle:    sub,
				Description: desc,
				Kind:        "bridge",
				Version:     "legacy",
				Icon:        orStr(spec.Icon, "cpu"),
				Manager:     strings.ToUpper(spec.Protocol) + " bridge (" + spec.SourceFile + ")",
			},
		}
		byID[id] = it
		out = append(out, it)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].readOnly != out[j].readOnly {
			return !out[i].readOnly
		}
		return out[i].id < out[j].id
	})
	return out, errs
}

func (m *LocalPluginManager) findByID(id string) (*discoveredLocalPlugin, error) {
	norm := strings.ToLower(strings.TrimSpace(id))
	if err := validateLocalPluginID(norm); err != nil {
		return nil, err
	}
	items, _ := m.discover()
	for _, it := range items {
		if it.id == norm {
			return it, nil
		}
	}
	return nil, &localPluginNotFoundError{fmt.Sprintf("unknown plugin %q", norm)}
}

// ---------------------------------------------------------------- Status probing & views

// PluginQuotaWindow is one quota window optionally returned inside a local
// plugin's `status_cmd` JSON `quota` block.
type PluginQuotaWindow struct {
	ID           string   `json:"id"`
	Label        string   `json:"label,omitempty"`
	Model        string   `json:"model,omitempty"`
	Models       []string `json:"models,omitempty"`
	RemainingPct *float64 `json:"remaining_pct,omitempty"`
	ResetAt      string   `json:"reset_at,omitempty"`
	ResetsAt     string   `json:"resets_at,omitempty"` // accepted alias for reset_at
	Enforcing    bool     `json:"enforcing,omitempty"`
	Over         bool     `json:"over,omitempty"`
}

// PluginQuotaPool groups related rolling/fixed windows optionally returned by a
// local plugin's `status_cmd` JSON `quota` block.
type PluginQuotaPool struct {
	Group       string              `json:"group,omitempty"`
	Models      []string            `json:"models,omitempty"`
	CompactFull bool                `json:"compact_full,omitempty"`
	Windows     []PluginQuotaWindow `json:"windows,omitempty"`
}

// PluginQuotaPayload is the optional generic `quota` object a local plugin's
// `status_cmd` may include in its stdout JSON so Calico can surface subscription
// or gateway quota limits uniformly in `/api/quota`.
type PluginQuotaPayload struct {
	Kind       string              `json:"kind,omitempty"`
	Name       string              `json:"name,omitempty"`
	Status     string              `json:"status,omitempty"` // "ok" | "degraded" | "optin" | "external" | "error"
	Plan       string              `json:"plan,omitempty"`
	Note       string              `json:"note,omitempty"`
	LinkText   string              `json:"link_text,omitempty"`
	LinkURL    string              `json:"link_url,omitempty"`
	UpdatedAt  string              `json:"updated_at,omitempty"`
	AgentKinds []string            `json:"agent_kinds,omitempty"`
	Pools      []PluginQuotaPool   `json:"pools,omitempty"`
	Windows    []PluginQuotaWindow `json:"windows,omitempty"` // shorthand default pool
}

type statusCmdLaunchJSON struct {
	ContextWindow          int               `json:"context_window,omitempty"`
	ContextWindowCamel     int               `json:"contextWindow,omitempty"`
	AutoCompactWindow      int               `json:"auto_compact_window,omitempty"`
	AutoCompactWindowCamel int               `json:"autoCompactWindow,omitempty"`
	Env                    map[string]string `json:"env,omitempty"`
}

type statusCmdJSON struct {
	State                  string               `json:"state"`
	Summary                string               `json:"summary"`
	PID                    int                  `json:"pid"`
	UptimeSec              int64                `json:"uptime_sec"`
	Version                string               `json:"version"`
	WebURL                 string               `json:"web_url,omitempty"`
	Sidebar                *LocalPluginSidebar  `json:"sidebar,omitempty"`
	MessageActions         json.RawMessage      `json:"message_actions,omitempty"`
	Error                  string               `json:"error"`
	Quota                  *PluginQuotaPayload  `json:"quota,omitempty"`
	ContextWindow          int                  `json:"context_window,omitempty"`
	ContextWindowCamel     int                  `json:"contextWindow,omitempty"`
	AutoCompactWindow      int                  `json:"auto_compact_window,omitempty"`
	AutoCompactWindowCamel int                  `json:"autoCompactWindow,omitempty"`
	Env                    map[string]string    `json:"env,omitempty"`
	Launch                 *statusCmdLaunchJSON `json:"launch,omitempty"`
}

func (s *statusCmdJSON) resolvedContextWindow() contextWindowSpec {
	if s == nil {
		return contextWindowSpec{}
	}
	win := sanitizeContextWindowSpec(
		firstPositive(s.ContextWindow, s.ContextWindowCamel),
		firstPositive(s.AutoCompactWindow, s.AutoCompactWindowCamel),
	)
	if s.Launch != nil {
		lwin := sanitizeContextWindowSpec(
			firstPositive(s.Launch.ContextWindow, s.Launch.ContextWindowCamel),
			firstPositive(s.Launch.AutoCompactWindow, s.Launch.AutoCompactWindowCamel),
		)
		lwin = lwin.mergeFallback(contextWindowFromEnvMap(s.Launch.Env))
		win = win.mergeFallback(lwin)
	}
	win = win.mergeFallback(contextWindowFromEnvMap(s.Env))
	return win
}

func firstRedactedLine(secrets *SecretStore, raw []byte, maxRunes int) string {
	s := redactPluginText(secrets, string(raw))
	for _, ln := range strings.Split(s, "\n") {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			return clipWorkerSummaryRunes(ln, maxRunes)
		}
	}
	return ""
}

func mapRawStatusState(raw string, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "running", "ready", "ok", "connected", "active":
		return "connected"
	case "stopped", "disabled", "inactive", "off":
		return "disabled"
	case "starting", "stopping", "connecting", "pending":
		return "connecting"
	case "error", "failed", "degraded":
		return "error"
	case "unconfigured":
		return "unconfigured"
	default:
		return fallback
	}
}

func formatDurationBrief(sec int64) string {
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	if sec < 3600 {
		return fmt.Sprintf("%dm", sec/60)
	}
	if sec < 86400 {
		return fmt.Sprintf("%dh", sec/3600)
	}
	return fmt.Sprintf("%dd", sec/86400)
}

func (m *LocalPluginManager) canceledProbe(ctx context.Context, it *discoveredLocalPlugin) cachedPluginProbe {
	err := ctx.Err()
	msg := ""
	if err != nil {
		msg = redactPluginText(m.secrets, err.Error())
	}
	return cachedPluginProbe{
		state:    "error",
		rawState: "error",
		enabled:  !it.meta.Disabled,
		summary:  "状态检测已取消",
		errMsg:   msg,
		timedOut: errors.Is(err, context.DeadlineExceeded),
	}
}

func (m *LocalPluginManager) waitProbeFlight(ctx context.Context, it *discoveredLocalPlugin, fl *pluginProbeFlight) cachedPluginProbe {
	select {
	case <-fl.done:
		return fl.res
	case <-ctx.Done():
		return m.canceledProbe(ctx, it)
	}
}

func isTransientTimeoutProbe(res cachedPluginProbe) bool {
	return res.timedOut && res.state == "error" && !res.hasExplicitErrJSON
}

func (m *LocalPluginManager) finishProbeFlight(id string, fl *pluginProbeFlight, startGen uint64, res cachedPluginProbe, storeInCache bool) bool {
	stateChanged := false
	m.mu.Lock()
	m.ensureProbeStateLocked()
	if m.probeFlights[id] == fl {
		delete(m.probeFlights, id)
	}
	finalRes := res
	if storeInCache && m.currentProbeGenLocked(id) == startGen {
		prev, hadPrev := m.probeCache[id]
		if isTransientTimeoutProbe(res) {
			if fl.swr && hadPrev && prev.state == "connected" {
				nextCount := prev.consecutiveTimeouts + 1
				if nextCount < localPluginSWRTimeoutThreshold {
					// Preserve previous healthy connected cache on isolated SWR timeout
					// so a single transient timeout does not flash the card red.
					preserved := prev
					preserved.at = res.at
					preserved.consecutiveTimeouts = nextCount
					finalRes = preserved
					log.Printf("plugin probe transient timeout id=%s streak=%d/%d (keeping healthy cache)",
						id, nextCount, localPluginSWRTimeoutThreshold)
				} else {
					finalRes.consecutiveTimeouts = nextCount
				}
			} else if hadPrev {
				finalRes.consecutiveTimeouts = prev.consecutiveTimeouts + 1
			} else {
				finalRes.consecutiveTimeouts = 1
			}
		} else {
			finalRes.consecutiveTimeouts = 0
		}
		if !hadPrev || prev.state != finalRes.state {
			stateChanged = true
		}
		m.probeCache[id] = finalRes
		if finalRes.state == "error" && isTransientTimeoutProbe(finalRes) {
			m.scheduleSelfHealLocked(id)
		} else {
			m.cancelSelfHealLocked(id)
		}
	}
	fl.res = finalRes
	close(fl.done)
	m.mu.Unlock()
	return stateChanged
}

func (m *LocalPluginManager) effectiveSelfHealMaxAttempts() int {
	m.mu.Lock()
	n := m.selfHealMaxAttempts
	m.mu.Unlock()
	if n > 0 {
		return n
	}
	return localPluginSelfHealMaxAttempts
}

func (m *LocalPluginManager) nextSelfHealDelay(id string, attempt int) time.Duration {
	m.mu.Lock()
	sched := m.selfHealSchedule
	jitter := m.selfHealJitter
	m.mu.Unlock()
	if len(sched) == 0 {
		sched = defaultLocalPluginSelfHealSchedule
	}
	idx := attempt
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sched) {
		idx = len(sched) - 1
	}
	base := sched[idx]
	if base <= 0 {
		base = time.Millisecond
	}
	if jitter <= 0 {
		return base
	}
	// Deterministic per-plugin stagger in [0, base*jitter] using FNV-1a so
	// sibling plugins that timed out together wake up spread out.
	h := uint32(2166136261)
	for i := 0; i < len(id); i++ {
		h ^= uint32(id[i])
		h *= 16777619
	}
	h ^= uint32(attempt + 1)
	h *= 16777619
	extra := time.Duration((float64(h%1000) / 1000.0) * float64(base) * jitter)
	return base + extra
}

func (m *LocalPluginManager) cancelSelfHealLocked(id string) {
	if sh := m.selfHeals[id]; sh != nil {
		if sh.cancel != nil {
			sh.cancel()
		}
		delete(m.selfHeals, id)
	}
}

func (m *LocalPluginManager) cancelAllSelfHealsLocked() {
	for id, sh := range m.selfHeals {
		if sh != nil && sh.cancel != nil {
			sh.cancel()
		}
		delete(m.selfHeals, id)
	}
}

// scheduleSelfHealLocked ensures at most one staggered background backoff
// self-heal goroutine is active for a plugin that entered error via transient
// timeout. Only runs when bound to a Hub lifecycle context via StartWarmup.
func (m *LocalPluginManager) scheduleSelfHealLocked(id string) {
	if id == "" || m.bgCtx == nil || m.bgCtx.Err() != nil {
		return
	}
	m.ensureProbeStateLocked()
	if m.selfHeals[id] != nil {
		return
	}
	healCtx, cancel := context.WithCancel(m.bgCtx)
	heal := &pluginSelfHeal{cancel: cancel}
	m.selfHeals[id] = heal
	m.bgWG.Add(1)
	go m.runSelfHeal(id, heal, healCtx)
}

func (m *LocalPluginManager) runSelfHeal(id string, heal *pluginSelfHeal, healCtx context.Context) {
	defer m.bgWG.Done()
	defer func() {
		heal.cancel()
		m.mu.Lock()
		if m.selfHeals[id] == heal {
			delete(m.selfHeals, id)
		}
		m.mu.Unlock()
	}()

	maxAttempts := m.effectiveSelfHealMaxAttempts()
	for attempt := 0; attempt < maxAttempts; attempt++ {
		wait := m.nextSelfHealDelay(id, attempt)
		timer := time.NewTimer(wait)
		select {
		case <-healCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if healCtx.Err() != nil {
			return
		}

		it, err := m.findByID(id)
		if err != nil || it == nil || it.meta.Disabled || it.permError != "" {
			return
		}

		m.mu.Lock()
		m.ensureProbeStateLocked()
		if m.selfHeals[id] != heal || healCtx.Err() != nil {
			m.mu.Unlock()
			return
		}
		if cached, ok := m.probeCache[id]; ok && (!isTransientTimeoutProbe(cached) || cached.state != "error") {
			m.mu.Unlock()
			return
		}
		if fl := m.probeFlights[id]; fl != nil {
			m.mu.Unlock()
			select {
			case <-fl.done:
			case <-healCtx.Done():
				return
			}
			if !isTransientTimeoutProbe(fl.res) || fl.res.state != "error" {
				return
			}
			continue
		}
		fl := &pluginProbeFlight{done: make(chan struct{}), forced: false, swr: false, selfHeal: true}
		m.probeFlights[id] = fl
		startGen := m.currentProbeGenLocked(id)
		m.bgWG.Add(1)
		go m.executeProbeFlight(it, fl, startGen, true)
		m.mu.Unlock()

		select {
		case <-fl.done:
		case <-healCtx.Done():
			return
		}
		if !isTransientTimeoutProbe(fl.res) || fl.res.state != "error" {
			if fl.res.state == "connected" {
				log.Printf("plugin self-heal recovered id=%s state=%s attempt=%d", id, fl.res.state, attempt+1)
			}
			return
		}
	}
	log.Printf("plugin self-heal stopped after max attempts id=%s attempts=%d", id, maxAttempts)
}

func (m *LocalPluginManager) executeProbeFlight(it *discoveredLocalPlugin, fl *pluginProbeFlight, startGen uint64, notifyOnChange bool) {
	defer m.bgWG.Done()
	m.mu.Lock()
	m.ensureProbeStateLocked()
	baseCtx := m.backgroundCtxLocked()
	sem := m.probeSem
	swrSem := m.swrProbeSem
	runFn := m.runProbeFn
	m.mu.Unlock()
	if runFn == nil {
		runFn = m.runProbe
	}

	// Throttle background SWR and self-heal probes to avoid cold-start CPU
	// thundering herds while keeping deadlines strictly post-acquisition.
	if (fl.swr || fl.selfHeal) && swrSem != nil {
		select {
		case swrSem <- struct{}{}:
			defer func() { <-swrSem }()
		case <-baseCtx.Done():
			res := m.canceledProbe(baseCtx, it)
			res.at = time.Now()
			m.finishProbeFlight(it.id, fl, startGen, res, false)
			return
		}
	}

	// Acquire probeSem before creating the per-probe deadline context so queued
	// plugins never lose timeout budget while waiting on slower sibling probes.
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-baseCtx.Done():
		res := m.canceledProbe(baseCtx, it)
		res.at = time.Now()
		m.finishProbeFlight(it.id, fl, startGen, res, false)
		return
	}

	statusTimeout := effectiveStatusTimeout(&it.manifest)
	runAttempt := func() cachedPluginProbe {
		probeCtx, cancel := context.WithTimeout(baseCtx, statusTimeout+2*time.Second)
		defer cancel()
		return runFn(probeCtx, it)
	}

	res := runAttempt()
	if fl.forced && isTransientTimeoutProbe(res) && baseCtx.Err() == nil {
		log.Printf("plugin probe retry id=%s timeout=%s attempt=1", it.id, statusTimeout)
		if delay := m.effectiveForceRetryBackoff(); delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-baseCtx.Done():
				timer.Stop()
			}
		}
		if baseCtx.Err() == nil {
			res = runAttempt()
		}
	}

	// Record cache timestamp AFTER runProbe finishes so probe latency never consumes TTL.
	res.at = time.Now()
	m.annotateProbeQuotaMeta(it, &res)

	storeInCache := baseCtx.Err() == nil
	stateChanged := m.finishProbeFlight(it.id, fl, startGen, res, storeInCache)
	if notifyOnChange && stateChanged && baseCtx.Err() == nil {
		m.refreshSummaryIfChanged()
	}
}

func (m *LocalPluginManager) probeOne(ctx context.Context, it *discoveredLocalPlugin, refresh bool) cachedPluginProbe {
	ttl := m.effectiveProbeTTL()
	now := time.Now()

	m.mu.Lock()
	m.ensureProbeStateLocked()
	if !refresh {
		if c, ok := m.probeCache[it.id]; ok {
			if now.Sub(c.at) < ttl {
				m.mu.Unlock()
				return c
			}
			// Stale-While-Revalidate: return cached value immediately and deduplicate
			// background refresh per plugin ID so concurrent callers never stampede probes.
			if m.probeFlights[it.id] == nil && m.backgroundCtxLocked().Err() == nil {
				fl := &pluginProbeFlight{done: make(chan struct{}), forced: false, swr: true}
				m.probeFlights[it.id] = fl
				startGen := m.currentProbeGenLocked(it.id)
				m.bgWG.Add(1)
				go m.executeProbeFlight(it, fl, startGen, true)
			}
			m.mu.Unlock()
			return c
		}
		if fl := m.probeFlights[it.id]; fl != nil {
			m.mu.Unlock()
			return m.waitProbeFlight(ctx, it, fl)
		}
		if ctx.Err() != nil {
			m.mu.Unlock()
			return m.canceledProbe(ctx, it)
		}
		fl := &pluginProbeFlight{done: make(chan struct{}), forced: false}
		m.probeFlights[it.id] = fl
		startGen := m.currentProbeGenLocked(it.id)
		m.bgWG.Add(1)
		go m.executeProbeFlight(it, fl, startGen, false)
		m.mu.Unlock()
		return m.waitProbeFlight(ctx, it, fl)
	}

	// Explicit refresh=1: never return stale cache; coalesce concurrent forced refreshes
	// and supersede any older non-forced background SWR flight.
	if fl := m.probeFlights[it.id]; fl != nil && fl.forced {
		m.mu.Unlock()
		return m.waitProbeFlight(ctx, it, fl)
	}
	if ctx.Err() != nil {
		m.mu.Unlock()
		return m.canceledProbe(ctx, it)
	}
	m.cancelSelfHealLocked(it.id)
	if m.probeFlights[it.id] != nil {
		m.probeGen[it.id]++
	}
	fl := &pluginProbeFlight{done: make(chan struct{}), forced: true}
	m.probeFlights[it.id] = fl
	startGen := m.currentProbeGenLocked(it.id)
	m.bgWG.Add(1)
	go m.executeProbeFlight(it, fl, startGen, false)
	m.mu.Unlock()
	return m.waitProbeFlight(ctx, it, fl)
}

func (m *LocalPluginManager) runProbe(ctx context.Context, it *discoveredLocalPlugin) cachedPluginProbe {
	if it.permError != "" {
		return cachedPluginProbe{
			state:    "error",
			rawState: "error",
			enabled:  !it.meta.Disabled,
			summary:  "文件权限不安全，需 chmod go-w",
			errMsg:   redactPluginText(m.secrets, it.permError),
		}
	}

	// Legacy read-only provider projection
	if it.readOnly && it.legacyProvider != nil {
		if m.integrations != nil {
			if iv, ok := m.integrations.View(it.id); ok {
				st := string(iv.Health.State)
				if st == "" {
					st = "unconfigured"
				}
				sum := iv.Health.Detail
				if st == "error" && iv.Health.LastError != "" {
					sum = iv.Health.LastError
				}
				if sum == "" {
					sum = it.legacySource
				}
				return cachedPluginProbe{
					state:    st,
					rawState: st,
					enabled:  iv.Enabled,
					summary:  clipWorkerSummaryRunes(redactPluginText(m.secrets, sum), 80),
					errMsg:   redactPluginText(m.secrets, iv.Health.LastError),
				}
			}
		}
		if len(it.legacyProvider.Spec().Probe.Cmd) > 0 {
			if bin := resolvePluginCommand(it.legacyProvider.Spec().Probe.Cmd[0], m.home); bin != "" {
				return cachedPluginProbe{state: "connected", rawState: "ready", enabled: true, summary: it.legacySource}
			}
		}
		return cachedPluginProbe{state: "error", rawState: "error", enabled: false, summary: "未找到 CLI 可执行文件", errMsg: "无法在 PATH 中定位 " + it.legacyProvider.Spec().Probe.Cmd[0]}
	}

	// Legacy read-only agent bridge projection
	if it.readOnly && it.legacyAgent != nil {
		bin := resolvePluginCommand(it.legacyAgent.Command, m.home)
		if bin != "" {
			return cachedPluginProbe{
				state:    "connected",
				rawState: "ready",
				enabled:  true,
				summary:  fmt.Sprintf("%s · %s", strings.ToUpper(it.legacyAgent.Protocol), it.legacyAgent.Command),
			}
		}
		return cachedPluginProbe{
			state:    "error",
			rawState: "error",
			enabled:  true,
			summary:  "未找到可执行文件 " + it.legacyAgent.Command,
			errMsg:   fmt.Sprintf("无法在 PATH 或指定路径定位可执行文件 %q", it.legacyAgent.Command),
		}
	}

	statusCmd, startCmd, stopCmd, _, _ := m.effectiveCommands(&it.manifest)

	// Disabled non-service plugin (or service without status_cmd explicitly disabled)
	if it.meta.Disabled && len(startCmd) == 0 && len(stopCmd) == 0 {
		return cachedPluginProbe{
			state:    "disabled",
			rawState: "stopped",
			enabled:  false,
			summary:  "已停用",
		}
	}

	// Execute status_cmd when declared.
	if len(statusCmd) > 0 {
		statusTimeout := effectiveStatusTimeout(&it.manifest)
		stdout, stderr, exitCode, err := m.runPluginCmd(ctx, it, statusCmd, statusTimeout, nil)
		trimmed := bytes.TrimSpace(stdout)
		var parsed statusCmdJSON
		hasJSON := false
		if len(trimmed) > 0 && trimmed[0] == '{' {
			if json.Unmarshal(trimmed, &parsed) == nil {
				hasJSON = true
			}
		}
		var state, rawState string
		switch {
		case err == nil && exitCode == 0:
			state, rawState = "connected", "running"
		case exitCode == 3:
			state, rawState = "disabled", "stopped"
		default:
			state, rawState = "error", "error"
		}
		if hasJSON && strings.TrimSpace(parsed.State) != "" {
			rawState = strings.TrimSpace(parsed.State)
			state = mapRawStatusState(rawState, state)
		}
		summary := ""
		errMsg := ""
		if hasJSON {
			summary = redactPluginText(m.secrets, strings.TrimSpace(parsed.Summary))
			errMsg = redactPluginText(m.secrets, strings.TrimSpace(parsed.Error))
		}
		if summary == "" && state != "error" {
			summary = firstRedactedLine(m.secrets, stdout, 80)
		}
		if state == "error" && errMsg == "" {
			errMsg = firstRedactedLine(m.secrets, stderr, 180)
			if errMsg == "" {
				errMsg = firstRedactedLine(m.secrets, stdout, 180)
			}
			if errMsg == "" && err != nil {
				errMsg = redactPluginText(m.secrets, err.Error())
			}
		}
		if summary == "" {
			switch state {
			case "connected":
				if parsed.PID > 0 && parsed.UptimeSec > 0 {
					summary = fmt.Sprintf("PID %d · 运行 %s", parsed.PID, formatDurationBrief(parsed.UptimeSec))
				} else if parsed.PID > 0 {
					summary = fmt.Sprintf("PID %d", parsed.PID)
				} else {
					summary = "运行正常"
				}
			case "disabled":
				summary = "已停止"
			case "error":
				summary = clipWorkerSummaryRunes(orStr(errMsg, fmt.Sprintf("status_cmd 退出码 %d", exitCode)), 80)
			default:
				summary = state
			}
		}
		webURL := ""
		var dynamicSidebar *LocalPluginSidebar
		var dynamicMessageActions []LocalPluginMessageAction
		if hasJSON && strings.TrimSpace(parsed.WebURL) != "" {
			if clean, uerr := validatePluginWebURL(parsed.WebURL); uerr == nil {
				webURL = clean
			}
		}
		if hasJSON && parsed.Sidebar != nil {
			dynamicSidebar = sanitizeDynamicPluginSidebar(parsed.Sidebar)
		}
		if hasJSON && len(parsed.MessageActions) != 0 {
			dynamicMessageActions = sanitizeDynamicPluginMessageActions(parsed.MessageActions)
		}
		hasExplicitErrJSON := hasJSON && (strings.TrimSpace(parsed.Error) != "" || mapRawStatusState(parsed.State, "") == "error")
		timedOut := err != nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timed out"))
		var statusWin contextWindowSpec
		if hasJSON {
			statusWin = parsed.resolvedContextWindow()
		}
		return cachedPluginProbe{
			state:              state,
			rawState:           rawState,
			enabled:            state == "connected" || (state == "error" && !it.meta.Disabled),
			summary:            clipWorkerSummaryRunes(summary, 80),
			errMsg:             errMsg,
			pid:                parsed.PID,
			uptimeSec:          parsed.UptimeSec,
			version:            strings.TrimSpace(parsed.Version),
			webURL:             webURL,
			sidebar:            dynamicSidebar,
			messageActions:     dynamicMessageActions,
			timedOut:           timedOut,
			hasExplicitErrJSON: hasExplicitErrJSON,
			quota:              parsed.Quota,
			contextWindow:      statusWin.ContextWindow,
			autoCompactWindow:  statusWin.AutoCompactWindow,
		}
	}

	// Fallbacks when status_cmd is omitted.
	if it.meta.Disabled {
		sum := "已停用"
		if it.manifest.Kind == "service" {
			sum = "已停止"
		}
		return cachedPluginProbe{state: "disabled", rawState: "stopped", enabled: false, summary: sum}
	}
	switch it.manifest.Kind {
	case "provider":
		if m.integrations != nil {
			if iv, ok := m.integrations.View(it.id); ok {
				st := string(iv.Health.State)
				if st == "" {
					st = "unconfigured"
				}
				return cachedPluginProbe{
					state:    st,
					rawState: st,
					enabled:  iv.Enabled,
					summary:  orStr(redactPluginText(m.secrets, iv.Health.Detail), "CLI 代码源插件"),
					errMsg:   redactPluginText(m.secrets, iv.Health.LastError),
				}
			}
		}
		if cp, err := m.loadProviderSpec(it); err == nil && cp != nil && len(cp.Spec().Probe.Cmd) > 0 {
			if resolvePluginCommand(cp.Spec().Probe.Cmd[0], m.home) != "" {
				return cachedPluginProbe{state: "connected", rawState: "ready", enabled: true, summary: "CLI 就绪 · " + cp.Spec().Probe.Cmd[0]}
			}
			return cachedPluginProbe{state: "error", rawState: "error", enabled: true, summary: "未找到 " + cp.Spec().Probe.Cmd[0], errMsg: "未找到 CLI 可执行文件 " + cp.Spec().Probe.Cmd[0]}
		}
		return cachedPluginProbe{state: "connected", rawState: "ready", enabled: true, summary: "已就绪"}

	case "bridge":
		if spec, err := m.loadAgentSpec(it); err == nil && spec != nil {
			if resolvePluginCommand(spec.Command, m.home) != "" {
				return cachedPluginProbe{state: "connected", rawState: "ready", enabled: true, summary: fmt.Sprintf("%s · %s", strings.ToUpper(spec.Protocol), spec.Command)}
			}
			return cachedPluginProbe{state: "error", rawState: "error", enabled: true, summary: "未找到 " + spec.Command, errMsg: "无法定位可执行文件 " + spec.Command}
		}
		return cachedPluginProbe{state: "connected", rawState: "ready", enabled: true, summary: "桥接已就绪"}

	default:
		return cachedPluginProbe{state: "unconfigured", rawState: "stopped", enabled: false, summary: "已安装 · 未声明 status_cmd"}
	}
}

func inferPluginManager(it *discoveredLocalPlugin, startCmd []string) string {
	if s := strings.TrimSpace(it.manifest.Manager); s != "" {
		return s
	}
	if len(startCmd) > 0 {
		base := filepath.Base(startCmd[0])
		switch base {
		case "systemctl":
			unit := startCmd[len(startCmd)-1]
			return "systemd --user (" + unit + ")"
		case "launchctl":
			return "launchd (" + startCmd[len(startCmd)-1] + ")"
		default:
			return base
		}
	}
	switch it.manifest.Kind {
	case "provider":
		if it.manifest.ProviderFile != "" {
			return "CLIProvider (" + filepath.Base(it.manifest.ProviderFile) + ")"
		}
		return "CLIProvider"
	case "bridge":
		if it.manifest.AgentFile != "" {
			return "ACP/TUI bridge (" + filepath.Base(it.manifest.AgentFile) + ")"
		}
		return "ACP/TUI bridge"
	default:
		return "local command"
	}
}

func (m *LocalPluginManager) buildView(it *discoveredLocalPlugin, probe cachedPluginProbe) LocalPluginView {
	_, startCmd, stopCmd, restartCmd, logsSpec := m.effectiveCommands(&it.manifest)
	hasStart := !it.readOnly && len(startCmd) > 0
	hasStop := !it.readOnly && len(stopCmd) > 0
	hasRestart := !it.readOnly && (len(restartCmd) > 0 || (hasStart && hasStop))
	hasToggle := !it.readOnly && (hasStart && hasStop || it.manifest.Kind != "service")
	hasLogs := !it.readOnly && logsSpec != nil
	resolvedSrc, _, _, hasUpdate := m.resolvePluginUpdateSource(it)
	hasConfig := !it.readOnly && len(it.manifest.ConfigSchema) > 0

	cfgPath := ""
	if !it.readOnly {
		if p, err := m.resolveConfigPath(it); err == nil {
			cfgPath = m.displayPath(p)
		}
	} else {
		cfgPath = it.legacySource
	}

	logSrc := ""
	if logsSpec != nil {
		if logsSpec.Type == "file" {
			logSrc = m.displayPath(m.resolvePlaceholderPath(logsSpec.Path, it.resolvedDir, ""))
		} else if len(logsSpec.Cmd) > 0 {
			logSrc = strings.Join(logsSpec.Cmd, " ")
		}
	}

	sourceDisp := ""
	srcType := strings.TrimSpace(it.meta.SourceType)
	if it.readOnly {
		sourceDisp = it.legacySource
	} else if hasUpdate && strings.TrimSpace(resolvedSrc) != "" {
		effectiveSrc := strings.TrimSpace(resolvedSrc)
		if effectiveSrc != strings.TrimSpace(it.meta.Source) {
			srcType = inferPluginSourceType(effectiveSrc)
		} else if srcType == "" {
			srcType = inferPluginSourceType(effectiveSrc)
		}
		dispSrc := m.displaySource(effectiveSrc, srcType)
		sourceDisp = dispSrc
		if it.meta.Ref != "" && it.meta.Commit != "" {
			sourceDisp = fmt.Sprintf("%s (%s@%s)", dispSrc, it.meta.Ref, it.meta.Commit)
		} else if it.meta.Commit != "" {
			sourceDisp = fmt.Sprintf("%s (%s)", dispSrc, it.meta.Commit)
		} else if it.meta.Ref != "" {
			sourceDisp = fmt.Sprintf("%s (%s)", dispSrc, it.meta.Ref)
		}
	} else if strings.TrimSpace(it.meta.Source) != "" {
		if srcType == "" {
			srcType = inferPluginSourceType(it.meta.Source)
		}
		dispSrc := m.displaySource(it.meta.Source, srcType)
		sourceDisp = dispSrc
		if it.meta.Ref != "" && it.meta.Commit != "" {
			sourceDisp = fmt.Sprintf("%s (%s@%s)", dispSrc, it.meta.Ref, it.meta.Commit)
		} else if it.meta.Commit != "" {
			sourceDisp = fmt.Sprintf("%s (%s)", dispSrc, it.meta.Commit)
		} else if it.meta.Ref != "" {
			sourceDisp = fmt.Sprintf("%s (%s)", dispSrc, it.meta.Ref)
		}
	} else if it.isSymlink {
		sourceDisp = m.displayPath(it.resolvedDir) + " (symlink)"
	} else {
		sourceDisp = m.displayPath(it.dir)
	}

	ver := it.manifest.Version
	if probe.version != "" && ver != "legacy" {
		ver = probe.version
	}

	registeredForge := false
	if it.manifest.Kind == "provider" && m.integrations != nil {
		registeredForge = m.integrations.Adapter(it.id) != nil
	}

	cmds := m.collectPreviewCommands(&it.manifest)
	if len(cmds) == 0 {
		cmds = nil
	}

	webURL := m.effectiveWebURL(it, probe)
	webProxyURL := pluginWebProxyURL(it.id, webURL)
	sidebarView := m.effectiveSidebarView(it, probe, webURL, webProxyURL)

	var latestVer, updateCheckErr string
	var updateAvail bool
	if upd, ok := m.cachedUpdateFor(it); ok {
		latestVer = upd.latestVersion
		updateAvail = upd.updateAvailable
		updateCheckErr = upd.errMsg
	}

	icon := orStr(it.manifest.Icon, defaultIconForKind(it.manifest.Kind))
	detectAs := ""
	if it.manifest.Kind == "bridge" {
		if it.legacyAgent != nil {
			detectAs = strings.TrimSpace(it.legacyAgent.DetectAs)
			if strings.TrimSpace(it.legacyAgent.Icon) != "" {
				icon = strings.ToLower(strings.TrimSpace(it.legacyAgent.Icon))
			}
		} else if spec, err := m.loadAgentSpec(it); err == nil && spec != nil {
			detectAs = strings.TrimSpace(spec.DetectAs)
			if strings.TrimSpace(spec.Icon) != "" {
				icon = strings.ToLower(strings.TrimSpace(spec.Icon))
			}
		}
	}

	return LocalPluginView{
		SchemaVersion:    it.manifest.SchemaVersion,
		ID:               it.id,
		Name:             it.manifest.Name,
		Subtitle:         it.manifest.Subtitle,
		Description:      it.manifest.Description,
		Kind:             it.manifest.Kind,
		Version:          ver,
		MinCalicoVersion: it.manifest.MinCalicoVersion,
		Icon:             icon,
		DetectAs:         detectAs,
		Author:           it.manifest.Author,
		License:          it.manifest.License,
		Repository:       it.manifest.Repository,
		WebURL:           webURL,
		WebProxyURL:      webProxyURL,
		Sidebar:          sidebarView,
		MessageActions:   m.effectiveMessageActions(it, probe, webProxyURL),
		Keywords:         slices.Clone(it.manifest.Keywords),
		Requires:         it.manifest.Requires,
		Permissions:      it.manifest.Permissions,
		Commands:         cmds,
		Enabled:          probe.enabled,
		AutoStart:        it.meta.AutoStart,
		State:            orStr(probe.state, "unconfigured"),
		RawState:         probe.rawState,
		Summary:          probe.summary,
		Error:            probe.errMsg,
		PID:              probe.pid,
		UptimeSec:        probe.uptimeSec,
		InstallDir:       m.displayPath(it.dir),
		Source:           sourceDisp,
		SourceType:       srcType,
		SourceRef:        it.meta.Ref,
		SourceCommit:     it.meta.Commit,
		SourceSubpath:    it.meta.Subpath,
		SourceRepoURL:    it.meta.RepoURL,
		Manager:          inferPluginManager(it, startCmd),
		ConfigPath:       cfgPath,
		LogSource:        logSrc,
		ReadOnly:         it.readOnly,
		LegacySource:     it.legacySource,
		DuplicateWarning: it.duplicateWarning,
		RegisteredForge:  registeredForge,
		Capabilities: LocalPluginCapabilities{
			Start:     hasStart,
			Stop:      hasStop,
			Restart:   hasRestart,
			Check:     true,
			Logs:      hasLogs,
			Config:    hasConfig,
			Update:    hasUpdate,
			Uninstall: !it.readOnly,
			Toggle:    hasToggle,
		},
		ConfigSchema:     it.manifest.ConfigSchema,
		UpdatedAt:        it.meta.UpdatedAt,
		LatestVersion:    latestVer,
		UpdateAvailable:  updateAvail,
		UpdateCheckError: updateCheckErr,
	}
}

// List scans all local plugins + legacy projections and probes their status concurrently.
func (m *LocalPluginManager) List(ctx context.Context, refresh bool) LocalPluginsListResponse {
	items, errs := m.discover()
	if errs == nil {
		errs = []LocalPluginLoadError{}
	}
	views := make([]LocalPluginView, len(items))
	sem := make(chan struct{}, localPluginProbeConcurrency)
	var wg sync.WaitGroup
	for i, it := range items {
		wg.Add(1)
		go func(idx int, item *discoveredLocalPlugin) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			probe := m.probeOne(ctx, item, refresh)
			views[idx] = m.buildView(item, probe)
		}(i, it)
	}
	wg.Wait()

	var sum LocalPluginsSummary
	sum.Total = len(views)
	sum.SafeAutoUpdate = m.safeAutoUpdateEnabled()
	for _, v := range views {
		switch v.State {
		case "connected":
			sum.Running++
		case "error":
			sum.Error++
		default:
			sum.Stopped++
		}
		if v.UpdateAvailable {
			sum.UpdateAvailable++
		}
	}
	sum.Error += len(errs)

	if ctx.Err() == nil {
		m.mu.Lock()
		prev := m.lastSummary
		had := m.hasSummary
		m.lastSummary = sum
		m.hasSummary = true
		m.mu.Unlock()
		if !had || prev != sum {
			m.notifyChanged()
		}
	}

	return LocalPluginsListResponse{
		Plugins:        views,
		Errors:         errs,
		Summary:        sum,
		SafeAutoUpdate: sum.SafeAutoUpdate,
	}
}

package calico

import (
	"context"
	"fmt"
	"log"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bibibox/calico/internal/gitforge"
)

// ---------------------------------------------------------------- Zero-breaking provider & agent bridge integration

func (m *LocalPluginManager) loadProviderSpec(it *discoveredLocalPlugin) (*gitforge.CLIProvider, error) {
	if it.manifest.Provider != nil {
		spec := *it.manifest.Provider
		if spec.Kind == "" {
			spec.Kind = it.id
		}
		if spec.Name == "" {
			spec.Name = it.manifest.Name
		}
		return gitforge.NewCLIProvider(spec, it.manifestPath, thisComputer)
	}
	if it.manifest.ProviderFile != "" {
		p, err := m.resolveSubSpecPath(it.manifest.ProviderFile, it.resolvedDir)
		if err != nil {
			return nil, err
		}
		return gitforge.LoadCLIProvider(p, thisComputer)
	}
	return nil, nil
}

func (m *LocalPluginManager) loadAgentSpec(it *discoveredLocalPlugin) (*AgentPluginSpec, error) {
	if it.manifest.Agent != nil {
		spec := *it.manifest.Agent
		if spec.ID == "" && spec.Kind == "" {
			spec.ID = it.id
		}
		if spec.Label == "" && spec.Name == "" {
			spec.Label = it.manifest.Name
		}
		if strings.TrimSpace(spec.Icon) == "" && strings.TrimSpace(it.manifest.Icon) != "" {
			spec.Icon = strings.ToLower(strings.TrimSpace(it.manifest.Icon))
		}
		if strings.TrimSpace(spec.QuotaKind) == "" && it.manifest.QuotaKind != "" {
			spec.QuotaKind = it.manifest.QuotaKind
		}
		if spec.ContextWindow == 0 && it.manifest.ContextWindow > 0 {
			spec.ContextWindow = it.manifest.ContextWindow
		}
		if spec.AutoCompactWindow == 0 && it.manifest.AutoCompactWindow > 0 {
			spec.AutoCompactWindow = it.manifest.AutoCompactWindow
		}
		if err := normalizeAndValidatePluginSpec(&spec); err != nil {
			return nil, err
		}
		spec.SourceFile = filepath.Join("plugins", it.id, "plugin.json")
		return &spec, nil
	}
	if it.manifest.AgentFile != "" {
		p, err := m.resolveSubSpecPath(it.manifest.AgentFile, it.resolvedDir)
		if err != nil {
			return nil, err
		}
		spec, err := loadAgentPluginFile(p)
		if err != nil {
			return nil, err
		}
		if spec.QuotaKind == "" && it.manifest.QuotaKind != "" {
			spec.QuotaKind = it.manifest.QuotaKind
		}
		if strings.TrimSpace(spec.Icon) == "" && strings.TrimSpace(it.manifest.Icon) != "" {
			spec.Icon = strings.ToLower(strings.TrimSpace(it.manifest.Icon))
		}
		if spec.ContextWindow == 0 && it.manifest.ContextWindow > 0 {
			spec.ContextWindow = it.manifest.ContextWindow
		}
		if spec.AutoCompactWindow == 0 && it.manifest.AutoCompactWindow > 0 {
			spec.AutoCompactWindow = it.manifest.AutoCompactWindow
		}
		if err := validateOptionalContextWindows(spec.ContextWindow, spec.AutoCompactWindow); err != nil {
			return nil, err
		}
		if rel, rerr := filepath.Rel(canonicalPluginPath(m.calicoDir), canonicalPluginPath(p)); rerr == nil && rel != "" && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			spec.SourceFile = filepath.ToSlash(rel)
		} else {
			spec.SourceFile = filepath.Join("plugins", it.id, filepath.Base(p))
		}
		return spec, nil
	}
	return nil, nil
}

func (m *LocalPluginManager) syncProviderRegistration(it *discoveredLocalPlugin) {
	if m.integrations == nil || it.manifest.Kind != "provider" {
		return
	}
	if it.meta.Disabled {
		m.integrations.Unregister(it.id)
		return
	}
	cp, err := m.loadProviderSpec(it)
	if err != nil || cp == nil {
		return
	}
	m.integrations.Register(newForgeIntegration(m.integrations, cp))
	m.integrations.Reload(it.id)
}

// discoverPluginCLIProviders scans <calicoDir>/plugins/<id>/plugin.json for
// kind=="provider" plugins so DiscoverCLIProviders stays 100% compatible with both layouts.
func discoverPluginCLIProviders(calicoDir string) ([]*gitforge.CLIProvider, map[string]bool) {
	if strings.TrimSpace(calicoDir) == "" {
		return nil, nil
	}
	mgr := newLocalPluginManager(calicoDir, inferHomeForCalicoDir(calicoDir), nil, nil, nil)
	root := mgr.pluginsRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var out []*gitforge.CLIProvider
	disabled := map[string]bool{}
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
		resolved := entryPath
		if lfi.Mode()&os.ModeSymlink != 0 {
			r, err := filepath.EvalSymlinks(entryPath)
			if err != nil {
				continue
			}
			resolved = r
		}
		fi, err := os.Stat(resolved)
		if err != nil || !fi.IsDir() {
			continue
		}
		mf, permErr, err := loadLocalPluginManifestFile(filepath.Join(resolved, "plugin.json"), name)
		if err != nil || permErr != "" || mf.Kind != "provider" {
			continue
		}
		meta := readLocalPluginMeta(resolved)
		if meta.Disabled {
			disabled[mf.ID] = true
			continue
		}
		it := &discoveredLocalPlugin{
			id:           mf.ID,
			dir:          entryPath,
			resolvedDir:  resolved,
			manifestPath: filepath.Join(resolved, "plugin.json"),
			manifest:     mf,
			meta:         meta,
		}
		cp, err := mgr.loadProviderSpec(it)
		if err != nil {
			log.Printf("skip plugin provider %s: %v", name, err)
			continue
		}
		if cp != nil {
			out = append(out, cp)
		}
	}
	return out, disabled
}

// discoverPluginAgentSpecs scans <calicoDir>/plugins/<id>/plugin.json for
// kind=="bridge" plugins so DiscoverAgentPlugins supports both agents/*.json and plugins/<id>/.
func discoverPluginAgentSpecs(calicoDir string) ([]*AgentPluginSpec, map[string]bool, []AgentPluginError) {
	if strings.TrimSpace(calicoDir) == "" {
		return nil, nil, nil
	}
	mgr := newLocalPluginManager(calicoDir, inferHomeForCalicoDir(calicoDir), nil, nil, nil)
	root := mgr.pluginsRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, nil, nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var out []*AgentPluginSpec
	disabled := map[string]bool{}
	var errs []AgentPluginError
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
		resolved := entryPath
		if lfi.Mode()&os.ModeSymlink != 0 {
			r, err := filepath.EvalSymlinks(entryPath)
			if err != nil {
				continue
			}
			resolved = r
		}
		fi, err := os.Stat(resolved)
		if err != nil || !fi.IsDir() {
			continue
		}
		mfPath := filepath.Join(resolved, "plugin.json")
		mf, permErr, err := loadLocalPluginManifestFile(mfPath, name)
		if err != nil || permErr != "" || mf.Kind != "bridge" {
			continue
		}
		meta := readLocalPluginMeta(resolved)
		if meta.Disabled {
			disabled[mf.ID] = true
			continue
		}
		it := &discoveredLocalPlugin{
			id:           mf.ID,
			dir:          entryPath,
			resolvedDir:  resolved,
			manifestPath: mfPath,
			manifest:     mf,
			meta:         meta,
		}
		spec, err := mgr.loadAgentSpec(it)
		if err != nil {
			errs = append(errs, AgentPluginError{File: filepath.Join("plugins", name, "plugin.json"), Error: err.Error()})
			continue
		}
		if spec != nil {
			out = append(out, spec)
		}
	}
	return out, disabled, errs
}

// pluginSecretEnvLookup returns secret env vars declared for a bridge plugin in secrets.json.
func pluginSecretEnvLookup(calicoDir, pluginID string) map[string]string {
	if calicoDir == "" || pluginID == "" {
		return nil
	}
	ss, err := openSecretStore(calicoDir)
	if err != nil || ss == nil {
		return nil
	}
	mgr := newLocalPluginManager(calicoDir, inferHomeForCalicoDir(calicoDir), ss, nil, nil)
	it, err := mgr.findByID(pluginID)
	if err != nil || it.readOnly {
		return nil
	}
	return mgr.secretEnvForPlugin(pluginID, it.manifest.ConfigSchema)
}

type pluginQuotaProbeResult struct {
	PluginID    string
	Kind        string
	Name        string
	HasQuota    bool
	Quota       AgentQuota
	ProbeFailed bool
	TimedOut    bool
	ErrNote     string
	Duration    time.Duration
}

func (m *LocalPluginManager) pluginQuotaIdentity(it *discoveredLocalPlugin) (agentKind, defaultQuotaKind, name string) {
	pluginID := strings.ToLower(strings.TrimSpace(it.id))
	name = strings.TrimSpace(it.manifest.Name)
	defaultQuotaKind = normalizeOptionalQuotaKind(it.manifest.QuotaKind)
	if it.manifest.Kind == "bridge" {
		if spec, err := m.loadAgentSpec(it); err == nil && spec != nil {
			if spec.ID != "" {
				agentKind = spec.ID
			}
			if spec.QuotaKind != "" {
				defaultQuotaKind = spec.QuotaKind
			}
			if strings.TrimSpace(spec.Label) != "" {
				name = strings.TrimSpace(spec.Label)
			}
		}
		if agentKind == "" {
			agentKind = pluginID
		}
	}
	if defaultQuotaKind == "" {
		defaultQuotaKind = firstNonEmpty(agentKind, pluginID)
	}
	if name == "" {
		name = defaultQuotaKind
	}
	return agentKind, defaultQuotaKind, name
}

func (m *LocalPluginManager) pluginDefaultQuotaIdentity(it *discoveredLocalPlugin) (kind, name string) {
	_, defQuotaKind, defName := m.pluginQuotaIdentity(it)
	return defQuotaKind, defName
}

func (m *LocalPluginManager) annotateProbeQuotaMeta(it *discoveredLocalPlugin, res *cachedPluginProbe) {
	if m == nil || it == nil || res == nil {
		return
	}
	agentKind, defQuotaKind, defName := m.pluginQuotaIdentity(it)
	res.agentKind = agentKind
	if res.quota == nil {
		return
	}
	if ag, ok := normalizePluginQuotaPayload(defQuotaKind, defName, res.quota, m.secrets, time.Now()); ok {
		res.quotaKind = ag.Kind
		var assoc []string
		if agentKind != "" {
			assoc = []string{agentKind}
		}
		res.quotaAgentKinds = mergeQuotaAgentKinds(ag.Kind, ag.AgentKinds, assoc)
	}
}

// CachedQuotaKindForAgent resolves the /api/quota kind last reported by an
// enabled plugin for agentKind from in-memory probeCache without running any
// subprocesses or touching disk.
func (m *LocalPluginManager) CachedQuotaKindForAgent(agentKind string) string {
	if m == nil {
		return ""
	}
	target := normalizeQuotaKind(agentKind)
	if target == "" {
		return ""
	}
	_, isBuiltin := kinds[target]

	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.probeCache) == 0 {
		return ""
	}
	ids := make([]string, 0, len(m.probeCache))
	for id := range m.probeCache {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	// Pass 1: direct match on the bridge agent itself (or non-builtin plugin ID).
	for _, id := range ids {
		c := m.probeCache[id]
		if (!c.enabled && c.state == "disabled") || c.quotaKind == "" {
			continue
		}
		if c.agentKind == target || (!isBuiltin && c.agentKind == "" && strings.ToLower(strings.TrimSpace(id)) == target) {
			return c.quotaKind
		}
	}
	// Pass 2: shared provider/gateway plugin declaring or associated with agent_kinds.
	for _, id := range ids {
		c := m.probeCache[id]
		if (!c.enabled && c.state == "disabled") || c.quotaKind == "" || len(c.quotaAgentKinds) == 0 {
			continue
		}
		if slices.Contains(c.quotaAgentKinds, target) {
			return c.quotaKind
		}
	}
	return ""
}

// CachedContextWindowForAgent returns the context window last reported by an
// enabled plugin's status_cmd for agentKind from in-memory probeCache without
// running subprocesses or touching disk.
func (m *LocalPluginManager) CachedContextWindowForAgent(agentKind string) contextWindowSpec {
	if m == nil {
		return contextWindowSpec{}
	}
	target := normalizeKindToken(agentKind)
	if target == "" {
		return contextWindowSpec{}
	}
	_, isBuiltin := kinds[target]

	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.probeCache) == 0 {
		return contextWindowSpec{}
	}
	ids := make([]string, 0, len(m.probeCache))
	for id := range m.probeCache {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		c := m.probeCache[id]
		if !c.enabled && c.state == "disabled" {
			continue
		}
		win := sanitizeContextWindowSpec(c.contextWindow, c.autoCompactWindow)
		if win.effectiveWindow() <= 0 {
			continue
		}
		if c.agentKind == target || (!isBuiltin && c.agentKind == "" && strings.ToLower(strings.TrimSpace(id)) == target) {
			return win
		}
	}
	return contextWindowSpec{}
}

func isSafePluginQuotaURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && u.Scheme == "https" && u.Host != ""
}

func normalizePluginQuotaWindows(raw []PluginQuotaWindow, secrets *SecretStore) []QuotaWindow {
	if len(raw) == 0 {
		return nil
	}
	out := make([]QuotaWindow, 0, len(raw))
	for i, w := range raw {
		if w.RemainingPct == nil && !w.Over {
			continue
		}
		pct := 0
		if w.RemainingPct != nil {
			if math.IsNaN(*w.RemainingPct) || math.IsInf(*w.RemainingPct, 0) {
				if !w.Over {
					continue
				}
			} else {
				pct = clampPct(int(math.Round(*w.RemainingPct)))
			}
		}
		model := strings.TrimSpace(w.Model)
		models := cleanQuotaModels(w.Models)
		id := strings.TrimSpace(w.ID)
		label := strings.TrimSpace(redactPluginText(secrets, w.Label))
		if id == "" {
			id = orStr(model, orStr(label, fmt.Sprintf("window-%d", i+1)))
		}
		if label == "" {
			label = id
		}
		label = clipWorkerSummaryRunes(label, 64)
		resetRaw := strings.TrimSpace(w.ResetAt)
		if resetRaw == "" {
			resetRaw = strings.TrimSpace(w.ResetsAt)
		}
		out = append(out, QuotaWindow{
			ID:           id,
			Label:        label,
			Model:        model,
			Models:       models,
			RemainingPct: pct,
			ResetsAt:     normalizeResetISO(resetRaw),
			Enforcing:    w.Enforcing,
			Over:         w.Over,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// normalizePluginQuotaPayload converts an optional `quota` block from a local
// plugin's `status_cmd` JSON output into a normalized, PII-redacted AgentQuota.
func normalizePluginQuotaPayload(defaultKind, defaultName string, raw *PluginQuotaPayload, secrets *SecretStore, now time.Time) (AgentQuota, bool) {
	if raw == nil {
		return AgentQuota{}, false
	}
	kind := strings.ToLower(strings.TrimSpace(raw.Kind))
	if kind != "" {
		if canon, ok := kinds[kind]; ok {
			kind = canon
		} else if !pluginIDRe.MatchString(kind) || pluginReservedID[kind] {
			kind = ""
		}
	}
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(defaultKind))
	}
	if kind == "" {
		return AgentQuota{}, false
	}

	name := strings.TrimSpace(redactPluginText(secrets, raw.Name))
	if name == "" {
		name = strings.TrimSpace(redactPluginText(secrets, defaultName))
	}
	if name == "" {
		name = kind
	}
	name = clipWorkerSummaryRunes(name, 48)

	plan := clipWorkerSummaryRunes(strings.TrimSpace(redactPluginText(secrets, raw.Plan)), 48)
	note := clipWorkerSummaryRunes(strings.TrimSpace(redactPluginText(secrets, raw.Note)), 160)
	linkText := clipWorkerSummaryRunes(strings.TrimSpace(redactPluginText(secrets, raw.LinkText)), 32)
	linkURL := strings.TrimSpace(raw.LinkURL)
	if linkURL != "" && !isSafePluginQuotaURL(linkURL) {
		linkURL = ""
		linkText = ""
	}

	updatedAt := now.UTC().Format(time.RFC3339)
	if parsed := normalizeResetISO(raw.UpdatedAt); parsed != nil {
		updatedAt = *parsed
	}

	var pools []QuotaPool
	if topWins := normalizePluginQuotaWindows(raw.Windows, secrets); len(topWins) > 0 {
		pools = append(pools, QuotaPool{
			Group:   "",
			Windows: topWins,
		})
	}
	for _, p := range raw.Pools {
		wins := normalizePluginQuotaWindows(p.Windows, secrets)
		if len(wins) == 0 {
			continue
		}
		group := clipWorkerSummaryRunes(strings.TrimSpace(redactPluginText(secrets, p.Group)), 64)
		pools = append(pools, QuotaPool{
			Group:       group,
			Models:      cleanQuotaModels(p.Models),
			CompactFull: p.CompactFull,
			Windows:     wins,
		})
	}

	status := strings.ToLower(strings.TrimSpace(raw.Status))
	switch status {
	case "ok", "degraded", "optin", "external", "error":
	case "unavailable", "failed", "timeout", "unreachable":
		if len(pools) > 0 {
			status = "ok"
		} else {
			status = "error"
		}
	case "over", "exhausted", "limited", "rate_limited":
		if len(pools) > 0 {
			status = "ok"
		} else {
			status = "degraded"
		}
	case "":
		switch {
		case len(pools) > 0:
			status = "ok"
		case linkURL != "":
			status = "external"
		case note != "" || plan != "":
			status = "degraded"
		default:
			return AgentQuota{}, false
		}
	default:
		if len(pools) > 0 {
			status = "ok"
		} else {
			status = "degraded"
		}
	}

	return AgentQuota{
		Kind:       kind,
		Name:       name,
		Plan:       plan,
		Status:     status,
		Source:     "plugin",
		UpdatedAt:  updatedAt,
		Note:       note,
		LinkText:   linkText,
		LinkURL:    linkURL,
		AgentKinds: mergeQuotaAgentKinds(kind, raw.AgentKinds),
		Pools:      pools,
	}, true
}

// CollectPluginQuotas probes all enabled local plugins that declare `status_cmd`
// and extracts any normalized `quota` payloads they report.
func (m *LocalPluginManager) CollectPluginQuotas(ctx context.Context, forceRefresh bool, now time.Time) []pluginQuotaProbeResult {
	if m == nil || strings.TrimSpace(m.calicoDir) == "" {
		return nil
	}
	items, _ := m.discover()
	eligible := make([]*discoveredLocalPlugin, 0, len(items))
	for _, it := range items {
		if it.readOnly || it.meta.Disabled || it.permError != "" {
			continue
		}
		statusCmd, _, _, _, _ := m.effectiveCommands(&it.manifest)
		if len(statusCmd) == 0 {
			continue
		}
		eligible = append(eligible, it)
	}
	if len(eligible) == 0 {
		return nil
	}

	out := make([]pluginQuotaProbeResult, len(eligible))
	sem := make(chan struct{}, localPluginProbeConcurrency)
	var wg sync.WaitGroup
	for i, it := range eligible {
		wg.Add(1)
		go func(idx int, item *discoveredLocalPlugin) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			start := time.Now()
			agentKind, defKind, defName := m.pluginQuotaIdentity(item)
			probe := m.probeOne(ctx, item, forceRefresh)
			res := pluginQuotaProbeResult{
				PluginID: item.id,
				Kind:     defKind,
				Name:     defName,
				TimedOut: probe.timedOut,
				Duration: time.Since(start),
			}
			if probe.quota != nil {
				if ag, ok := normalizePluginQuotaPayload(defKind, defName, probe.quota, m.secrets, now); ok {
					if agentKind != "" {
						ag.AgentKinds = mergeQuotaAgentKinds(ag.Kind, ag.AgentKinds, []string{agentKind})
					}
					res.HasQuota = true
					res.Kind = ag.Kind
					res.Name = ag.Name
					res.Quota = ag
					out[idx] = res
					return
				}
			}
			if probe.state == "error" {
				res.ProbeFailed = true
				res.ErrNote = probe.errMsg
			}
			out[idx] = res
		}(i, it)
	}
	wg.Wait()
	return out
}

// CollectPluginQuotaByKind probes a specific enabled plugin matching `kind`
// (either its plugin ID, bridge agent ID, or declared quota_kind) and returns
// its normalized quota.
func (m *LocalPluginManager) CollectPluginQuotaByKind(ctx context.Context, kind string, forceRefresh bool, now time.Time) (pluginQuotaProbeResult, bool) {
	if m == nil || strings.TrimSpace(m.calicoDir) == "" {
		return pluginQuotaProbeResult{}, false
	}
	target := strings.ToLower(strings.TrimSpace(kind))
	if target == "" {
		return pluginQuotaProbeResult{}, false
	}
	items, _ := m.discover()

	probeItem := func(it *discoveredLocalPlugin, extraAgentKind string) (pluginQuotaProbeResult, bool) {
		agentKind, defKind, defName := m.pluginQuotaIdentity(it)
		start := time.Now()
		probe := m.probeOne(ctx, it, forceRefresh)
		res := pluginQuotaProbeResult{
			PluginID: it.id,
			Kind:     defKind,
			Name:     defName,
			TimedOut: probe.timedOut,
			Duration: time.Since(start),
		}
		if probe.quota != nil {
			if ag, ok := normalizePluginQuotaPayload(defKind, defName, probe.quota, m.secrets, now); ok {
				var assoc []string
				if agentKind != "" {
					assoc = append(assoc, agentKind)
				}
				if extraAgentKind != "" {
					assoc = append(assoc, extraAgentKind)
				}
				if len(assoc) > 0 {
					ag.AgentKinds = mergeQuotaAgentKinds(ag.Kind, ag.AgentKinds, assoc)
				}
				res.HasQuota = true
				res.Kind = ag.Kind
				res.Name = ag.Name
				res.Quota = ag
				return res, true
			}
		}
		if probe.state == "error" {
			res.ProbeFailed = true
			res.ErrNote = probe.errMsg
			return res, true
		}
		return res, false
	}

	var redirectedQuotaKind string
	for _, it := range items {
		if it.readOnly || it.meta.Disabled || it.permError != "" {
			continue
		}
		agentKind, defKind, _ := m.pluginQuotaIdentity(it)
		matchesTarget := defKind == target || agentKind == target || strings.ToLower(strings.TrimSpace(it.id)) == target
		statusCmd, _, _, _, _ := m.effectiveCommands(&it.manifest)
		if len(statusCmd) == 0 {
			if matchesTarget && defKind != "" && defKind != target && redirectedQuotaKind == "" {
				redirectedQuotaKind = defKind
			}
			continue
		}
		if !matchesTarget {
			continue
		}
		return probeItem(it, "")
	}
	if redirectedQuotaKind != "" {
		for _, it := range items {
			if it.readOnly || it.meta.Disabled || it.permError != "" {
				continue
			}
			statusCmd, _, _, _, _ := m.effectiveCommands(&it.manifest)
			if len(statusCmd) == 0 {
				continue
			}
			agentKind, defKind, _ := m.pluginQuotaIdentity(it)
			if defKind == redirectedQuotaKind || agentKind == redirectedQuotaKind || strings.ToLower(strings.TrimSpace(it.id)) == redirectedQuotaKind {
				return probeItem(it, target)
			}
		}
	}
	return pluginQuotaProbeResult{}, false
}

package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	minContextWindowTokens         = 8000
	maxContextWindowTokens         = 100000000
	maxProcessSettingsFileBytes    = 256 << 10
	routerWindowProbeRetryInterval = 30 * time.Second
)

// contextWindowSpec holds resolved context window sizing for a router session.
// ContextWindow is the model's total context window (used for usage percentage
// and UI display); AutoCompactWindow is an optional lower auto-compaction
// threshold (such as CLAUDE_CODE_AUTO_COMPACT_WINDOW or materialized from
// CLAUDE_AUTOCOMPACT_PCT_OVERRIDE); AutoCompactPct carries an unmaterialized
// percentage override (1..100) across config/env/default-window layers.
type contextWindowSpec struct {
	ContextWindow     int
	AutoCompactWindow int
	AutoCompactPct    int
}

type routerWindowProbeCache struct {
	paneID  string
	session string
	at      time.Time
	found   bool
	spec    contextWindowSpec
}

// readProcessEnvFn reads whitelisted context-window environment variables for a
// local PID. Overridden in unit tests for deterministic cross-platform coverage.
var readProcessEnvFn = readLinuxProcessEnv

func validContextWindowTokens(n int) bool {
	return n >= minContextWindowTokens && n <= maxContextWindowTokens
}

func validateOptionalContextWindows(ctxWin, compactWin int) error {
	if ctxWin != 0 && !validContextWindowTokens(ctxWin) {
		return fmt.Errorf("context_window must be between %d and %d tokens", minContextWindowTokens, maxContextWindowTokens)
	}
	if compactWin != 0 && !validContextWindowTokens(compactWin) {
		return fmt.Errorf("auto_compact_window must be between %d and %d tokens", minContextWindowTokens, maxContextWindowTokens)
	}
	if ctxWin > 0 && compactWin > 0 && compactWin > ctxWin {
		return fmt.Errorf("auto_compact_window (%d) cannot exceed context_window (%d)", compactWin, ctxWin)
	}
	return nil
}

func sanitizeContextWindowSpec(ctxWin, compactWin int) contextWindowSpec {
	var out contextWindowSpec
	if validContextWindowTokens(ctxWin) {
		out.ContextWindow = ctxWin
	}
	if validContextWindowTokens(compactWin) {
		out.AutoCompactWindow = compactWin
	}
	if out.ContextWindow > 0 && out.AutoCompactWindow > out.ContextWindow {
		out.AutoCompactWindow = 0
	}
	return out
}

func parseContextWindowInt(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || !validContextWindowTokens(n) {
		return 0
	}
	return n
}

func sanitizeAutoCompactPct(pct int) int {
	if pct > 0 && pct <= 100 {
		return pct
	}
	return 0
}

func applyAutoCompactPct(spec contextWindowSpec) contextWindowSpec {
	spec.AutoCompactPct = sanitizeAutoCompactPct(spec.AutoCompactPct)
	if spec.ContextWindow > 0 && spec.AutoCompactPct > 0 {
		pctCompact := int(int64(spec.ContextWindow) * int64(spec.AutoCompactPct) / 100)
		if validContextWindowTokens(pctCompact) && pctCompact < spec.ContextWindow {
			if spec.AutoCompactWindow <= 0 || pctCompact < spec.AutoCompactWindow {
				spec.AutoCompactWindow = pctCompact
			}
		}
	}
	return spec
}

func contextWindowFromEnvLookup(get func(string) string) contextWindowSpec {
	if get == nil {
		return contextWindowSpec{}
	}
	var ctxWin, compactWin, compactPct int
	for _, k := range []string{"CLAUDE_CODE_MAX_CONTEXT_TOKENS", "CALICO_CONTEXT_WINDOW"} {
		if n := parseContextWindowInt(get(k)); n > 0 {
			ctxWin = n
			break
		}
	}
	for _, k := range []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW", "CALICO_AUTO_COMPACT_WINDOW"} {
		if n := parseContextWindowInt(get(k)); n > 0 {
			compactWin = n
			break
		}
	}
	if pctRaw := strings.TrimSpace(get("CLAUDE_AUTOCOMPACT_PCT_OVERRIDE")); pctRaw != "" {
		if pct, err := strconv.Atoi(pctRaw); err == nil {
			compactPct = sanitizeAutoCompactPct(pct)
		}
	}
	out := sanitizeContextWindowSpec(ctxWin, compactWin)
	out.AutoCompactPct = compactPct
	return applyAutoCompactPct(out)
}

func contextWindowFromEnvMap(env map[string]string) contextWindowSpec {
	if len(env) == 0 {
		return contextWindowSpec{}
	}
	return contextWindowFromEnvLookup(func(k string) string { return env[k] })
}

func (w contextWindowSpec) effectiveWindow() int {
	if validContextWindowTokens(w.ContextWindow) {
		return w.ContextWindow
	}
	if validContextWindowTokens(w.AutoCompactWindow) {
		return w.AutoCompactWindow
	}
	return 0
}

func (w contextWindowSpec) effectiveAutoCompact() int {
	if validContextWindowTokens(w.ContextWindow) &&
		validContextWindowTokens(w.AutoCompactWindow) &&
		w.AutoCompactWindow < w.ContextWindow {
		return w.AutoCompactWindow
	}
	return 0
}

// mergeFallback fills missing context-window fields from a lower-precedence
// source without letting a mismatched fallback's auto_compact_window bleed onto
// an explicitly different primary context_window, while propagating and
// materializing CLAUDE_AUTOCOMPACT_PCT_OVERRIDE cleanly across layers.
func (w contextWindowSpec) mergeFallback(fb contextWindowSpec) contextWindowSpec {
	wPct := sanitizeAutoCompactPct(w.AutoCompactPct)
	fbPct := sanitizeAutoCompactPct(fb.AutoCompactPct)
	w = sanitizeContextWindowSpec(w.ContextWindow, w.AutoCompactWindow)
	w.AutoCompactPct = wPct
	fb = sanitizeContextWindowSpec(fb.ContextWindow, fb.AutoCompactWindow)
	fb.AutoCompactPct = fbPct
	fbCompactFromPctOnly := fb.AutoCompactPct > 0 && fb.ContextWindow > 0 &&
		fb.AutoCompactWindow == int(int64(fb.ContextWindow)*int64(fb.AutoCompactPct)/100)

	if w.ContextWindow <= 0 {
		if fb.ContextWindow > 0 {
			w.ContextWindow = fb.ContextWindow
			if w.AutoCompactWindow > w.ContextWindow {
				w.AutoCompactWindow = 0
			}
			if w.AutoCompactWindow <= 0 && fb.AutoCompactWindow > 0 && fb.AutoCompactWindow < w.ContextWindow {
				if !(w.AutoCompactPct > 0 && fbCompactFromPctOnly) {
					w.AutoCompactWindow = fb.AutoCompactWindow
				}
			}
		} else if w.AutoCompactWindow <= 0 && fb.AutoCompactWindow > 0 {
			w.AutoCompactWindow = fb.AutoCompactWindow
		}
		if w.AutoCompactPct <= 0 && fb.AutoCompactPct > 0 {
			w.AutoCompactPct = fb.AutoCompactPct
		}
		return applyAutoCompactPct(w)
	}
	if w.AutoCompactWindow <= 0 && fb.AutoCompactWindow > 0 && fb.AutoCompactWindow < w.ContextWindow {
		if fb.ContextWindow == 0 || fb.ContextWindow == w.ContextWindow {
			if !(w.AutoCompactPct > 0 && fbCompactFromPctOnly) {
				w.AutoCompactWindow = fb.AutoCompactWindow
			}
		}
	}
	if w.AutoCompactPct <= 0 && fb.AutoCompactPct > 0 {
		if fb.ContextWindow == 0 || fb.ContextWindow == w.ContextWindow {
			w.AutoCompactPct = fb.AutoCompactPct
		}
	}
	return applyAutoCompactPct(w)
}

func readLinuxProcessEnv(pid int) (map[string]string, error) {
	if pid <= 0 {
		return nil, os.ErrInvalid
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	if err != nil {
		return nil, err
	}
	var out map[string]string
	for _, entry := range bytes.Split(raw, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		eq := bytes.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		k := string(entry[:eq])
		switch k {
		case "CLAUDE_CODE_MAX_CONTEXT_TOKENS",
			"CLAUDE_CODE_AUTO_COMPACT_WINDOW",
			"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE",
			"CALICO_CONTEXT_WINDOW",
			"CALICO_AUTO_COMPACT_WINDOW",
			"ANTHROPIC_MODEL",
			"CODEX_HOME":
			if out == nil {
				out = make(map[string]string, 4)
			}
			out[k] = string(entry[eq+1:])
		}
	}
	return out, nil
}

func readClaudeSettingsValue(raw, cwd, home string) claudeSettings {
	val := strings.TrimSpace(raw)
	if val == "" {
		return claudeSettings{}
	}
	var data []byte
	if strings.HasPrefix(val, "{") {
		data = []byte(val)
	} else {
		p := val
		if strings.HasPrefix(p, "~/") || p == "~" {
			if home == "" {
				return claudeSettings{}
			}
			p = expandIn(home, p)
		} else if !filepath.IsAbs(p) && strings.TrimSpace(cwd) != "" {
			p = filepath.Join(cwd, p)
		}
		f, err := os.Open(p)
		if err != nil {
			return claudeSettings{}
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, maxProcessSettingsFileBytes))
		if err != nil {
			return claudeSettings{}
		}
		data = b
	}
	var cfg claudeSettings
	if json.Unmarshal(data, &cfg) != nil {
		return claudeSettings{}
	}
	return cfg
}

// extractProcessArgvContextWindow inspects generic agent CLI arguments for
// explicit context window overrides: Claude Code `--settings <file|json>`
// (reading its `env` block) and Codex `-c/--config model_context_window=...`.
func extractProcessArgvContextWindow(argv []string, cwd, home string) contextWindowSpec {
	var ctxWin, compactWin, compactPct int
	applySettings := func(val string) {
		cfg := readClaudeSettingsValue(val, cwd, home)
		spec := contextWindowFromEnvMap(cfg.Env)
		if spec.ContextWindow > 0 {
			if ctxWin != spec.ContextWindow && spec.AutoCompactWindow <= 0 {
				compactWin = 0
			}
			ctxWin = spec.ContextWindow
		}
		if spec.AutoCompactWindow > 0 {
			compactWin = spec.AutoCompactWindow
		}
		if spec.AutoCompactPct > 0 {
			compactPct = spec.AutoCompactPct
		}
	}
	applyCodexConfig := func(kv string) {
		k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
		if !ok {
			return
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch k {
		case "model_context_window":
			if n := parseTOMLContextWindowInt(v); n > 0 {
				if ctxWin > 0 && ctxWin != n {
					compactWin = 0
				}
				ctxWin = n
			}
		case "model_auto_compact_token_limit":
			if n := parseTOMLContextWindowInt(v); n > 0 {
				compactWin = n
			}
		}
	}

	for i := 0; i < len(argv); i++ {
		a := strings.TrimSpace(argv[i])
		switch {
		case a == "--settings" && i+1 < len(argv):
			applySettings(argv[i+1])
			i++
		case strings.HasPrefix(a, "--settings="):
			applySettings(strings.TrimPrefix(a, "--settings="))
		case (a == "-c" || a == "--config") && i+1 < len(argv):
			applyCodexConfig(argv[i+1])
			i++
		case strings.HasPrefix(a, "-c="):
			applyCodexConfig(strings.TrimPrefix(a, "-c="))
		case strings.HasPrefix(a, "--config="):
			applyCodexConfig(strings.TrimPrefix(a, "--config="))
		}
	}
	out := sanitizeContextWindowSpec(ctxWin, compactWin)
	out.AutoCompactPct = compactPct
	return applyAutoCompactPct(out)
}

func parseTOMLContextWindowInt(raw string) int {
	s := strings.TrimSpace(unquoteTOMLValue(raw))
	if s == "" {
		return 0
	}
	if strings.ContainsRune(s, '_') {
		var b strings.Builder
		b.Grow(len(s))
		for i := 0; i < len(s); i++ {
			if s[i] == '_' {
				if i == 0 || i == len(s)-1 || s[i-1] < '0' || s[i-1] > '9' || s[i+1] < '0' || s[i+1] > '9' {
					return 0
				}
				continue
			}
			b.WriteByte(s[i])
		}
		s = b.String()
	}
	return parseContextWindowInt(s)
}

func extractCodexProfileArg(argv []string) string {
	var prof string
	for i := 0; i < len(argv); i++ {
		a := strings.TrimSpace(argv[i])
		switch {
		case (a == "-p" || a == "--profile") && i+1 < len(argv):
			prof = strings.TrimSpace(argv[i+1])
			i++
		case strings.HasPrefix(a, "-p="):
			prof = strings.TrimSpace(strings.TrimPrefix(a, "-p="))
		case strings.HasPrefix(a, "--profile="):
			prof = strings.TrimSpace(strings.TrimPrefix(a, "--profile="))
		case (a == "-c" || a == "--config") && i+1 < len(argv):
			if k, v, ok := strings.Cut(strings.TrimSpace(argv[i+1]), "="); ok && strings.TrimSpace(k) == "profile" {
				prof = unquoteTOMLValue(v)
			}
			i++
		case strings.HasPrefix(a, "-c="):
			if k, v, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(a, "-c=")), "="); ok && strings.TrimSpace(k) == "profile" {
				prof = unquoteTOMLValue(v)
			}
		case strings.HasPrefix(a, "--config="):
			if k, v, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(a, "--config=")), "="); ok && strings.TrimSpace(k) == "profile" {
				prof = unquoteTOMLValue(v)
			}
		}
	}
	return prof
}

// parseCodexConfigContextWindow extracts model_context_window and
// model_auto_compact_token_limit from Codex config.toml content (top-level
// plus active [profiles.<name>] override when profile is set in config or CLI).
func parseCodexConfigContextWindow(raw, cliProfile string) contextWindowSpec {
	var (
		activeProfile string
		top           contextWindowSpec
		profiles      = map[string]*contextWindowSpec{}
		section       []string
		inArrayTable  bool
	)
	apply := func(dst *contextWindowSpec, key, val string) {
		switch key {
		case "model_context_window":
			if n := parseTOMLContextWindowInt(val); n > 0 {
				dst.ContextWindow = n
			}
		case "model_auto_compact_token_limit":
			if n := parseTOMLContextWindowInt(val); n > 0 {
				dst.AutoCompactWindow = n
			}
		}
	}

	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(stripTOMLComment(rawLine))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[[") && strings.HasSuffix(line, "]]") {
			section, inArrayTable = nil, true
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section, inArrayTable = parseTOMLTablePath(line[1:len(line)-1]), false
			continue
		}
		if inArrayTable {
			continue
		}
		kRaw, vRaw, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		kParts := parseTOMLTablePath(kRaw)
		if len(kParts) == 0 {
			continue
		}
		full := append(slices.Clone(section), kParts...)
		switch {
		case len(full) == 1 && full[0] == "profile":
			activeProfile = unquoteTOMLValue(vRaw)
		case len(full) == 1:
			apply(&top, full[0], vRaw)
		case len(full) == 3 && full[0] == "profiles":
			p := profiles[full[1]]
			if p == nil {
				p = &contextWindowSpec{}
				profiles[full[1]] = p
			}
			apply(p, full[2], vRaw)
		}
	}

	prof := strings.TrimSpace(cliProfile)
	if prof == "" {
		prof = strings.TrimSpace(activeProfile)
	}
	if prof != "" {
		if p := profiles[prof]; p != nil {
			return sanitizeContextWindowSpec(p.ContextWindow, p.AutoCompactWindow).
				mergeFallback(sanitizeContextWindowSpec(top.ContextWindow, top.AutoCompactWindow))
		}
	}
	return sanitizeContextWindowSpec(top.ContextWindow, top.AutoCompactWindow)
}

func readCodexConfigContextWindow(codexHome, cliProfile string) contextWindowSpec {
	codexHome = strings.TrimSpace(codexHome)
	if codexHome == "" {
		return contextWindowSpec{}
	}
	f, err := os.Open(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		return contextWindowSpec{}
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxProcessSettingsFileBytes))
	if err != nil {
		return contextWindowSpec{}
	}
	return parseCodexConfigContextWindow(string(b), cliProfile)
}

// codexWindowSpec resolves native Codex CLI's context window and auto-compact
// threshold from explicit -c/--config argv overrides, falling back to
// $CODEX_HOME/config.toml (default ~/.codex/config.toml).
func (s *Server) codexWindowSpec(args []string) contextWindowSpec {
	var home string
	if s != nil {
		home = s.home
	}
	argsSpec := extractProcessArgvContextWindow(args, "", home)
	var codexHome string
	if s != nil && (strings.TrimSpace(os.Getenv("CODEX_HOME")) != "" || strings.TrimSpace(s.home) != "") {
		codexHome = s.codexHome()
	}
	cfgSpec := readCodexConfigContextWindow(codexHome, extractCodexProfileArg(args))
	return argsSpec.mergeFallback(cfgSpec)
}

func inspectPaneProcessContextWindow(ctx context.Context, herdr *Herdr, paneID, detectKind, home string) (contextWindowSpec, bool) {
	return inspectPaneProcessContextWindowWithCodexConfig(ctx, herdr, paneID, detectKind, home, false)
}

func inspectPaneProcessContextWindowWithCodexConfig(ctx context.Context, herdr *Herdr, paneID, detectKind, home string, allowCodexConfig bool) (contextWindowSpec, bool) {
	paneID = strings.TrimSpace(paneID)
	if herdr == nil || paneID == "" {
		return contextWindowSpec{}, false
	}
	pi, err := herdr.ProcessInfo(ctx, paneID)
	if err != nil || len(pi.ForegroundProcesses) == 0 {
		return contextWindowSpec{}, false
	}
	var ordered []PaneProcess
	seen := make([]bool, len(pi.ForegroundProcesses))
	addIdx := func(i int) {
		if !seen[i] {
			seen[i] = true
			ordered = append(ordered, pi.ForegroundProcesses[i])
		}
	}
	detectCanon := kinds[strings.ToLower(strings.TrimSpace(detectKind))]
	for i, proc := range pi.ForegroundProcesses {
		if detectCanon != "" {
			if matchesNativeAgentProcess(detectCanon, proc) {
				addIdx(i)
			}
		} else if matchesNativeAgentProcess("claude", proc) || matchesNativeAgentProcess("codex", proc) || matchesNativeAgentProcess("agy", proc) {
			addIdx(i)
		}
	}
	if pi.ForegroundGroupID > 0 {
		for i, proc := range pi.ForegroundProcesses {
			if proc.PID == pi.ForegroundGroupID {
				addIdx(i)
			}
		}
	}
	for i := range pi.ForegroundProcesses {
		addIdx(i)
	}

	for _, proc := range ordered {
		var envMap map[string]string
		var envSpec contextWindowSpec
		if proc.PID > 0 {
			if m, eerr := readProcessEnvFn(proc.PID); eerr == nil && len(m) > 0 {
				envMap = m
				envSpec = contextWindowFromEnvMap(m)
			}
		}
		argv := processArgv(proc)
		argvSpec := extractProcessArgvContextWindow(argv, proc.Cwd, home)
		combined := envSpec.mergeFallback(argvSpec)
		if allowCodexConfig && matchesNativeAgentProcess("codex", proc) {
			codexHome := strings.TrimSpace(envMap["CODEX_HOME"])
			if codexHome == "" {
				if envHome := strings.TrimSpace(os.Getenv("CODEX_HOME")); envHome != "" {
					codexHome = envHome
				} else if strings.TrimSpace(home) != "" {
					codexHome = filepath.Join(home, ".codex")
				}
			}
			if cfgSpec := readCodexConfigContextWindow(codexHome, extractCodexProfileArg(argv)); cfgSpec.effectiveWindow() > 0 {
				combined = combined.mergeFallback(cfgSpec)
			}
		}
		if combined.effectiveWindow() > 0 || combined.AutoCompactPct > 0 {
			return combined, true
		}
	}
	return contextWindowSpec{}, false
}

// claudeWindowSpec resolves Claude Code's context window (and optional
// auto-compact threshold) from explicit --settings args, ~/.claude/settings.json
// env, or process env, prioritizing CLAUDE_CODE_MAX_CONTEXT_TOKENS for the
// window denominator while preserving CLAUDE_CODE_AUTO_COMPACT_WINDOW as
// auto-compact threshold (and fallback window when MAX_CONTEXT is unset), and
// materializing CLAUDE_AUTOCOMPACT_PCT_OVERRIDE against either explicit or
// default 200K/[1m] model windows.
func (s *Server) claudeWindowSpec(args []string) contextWindowSpec {
	argsSpec := extractProcessArgvContextWindow(args, "", s.home)
	cfg := s.readClaudeSettings()
	cfgSpec := contextWindowFromEnvLookup(cfg.env)
	merged := argsSpec.mergeFallback(cfgSpec)
	if merged.ContextWindow > 0 {
		return merged
	}
	if merged.effectiveWindow() > 0 && merged.AutoCompactPct <= 0 {
		return merged
	}
	model := cfg.Model
	for i, a := range args {
		if a == "--model" && i+1 < len(args) {
			model = args[i+1]
		} else if strings.HasPrefix(a, "--model=") {
			model = strings.TrimPrefix(a, "--model=")
		}
	}
	if model == "" {
		model = os.Getenv("ANTHROPIC_MODEL")
	}
	defaultWin := 200000
	if strings.Contains(strings.ToLower(model), "[1m]") {
		defaultWin = 1000000
	}
	return merged.mergeFallback(contextWindowSpec{ContextWindow: defaultWin})
}

func modelContextWindowFromPluginSpec(spec *AgentPluginSpec, modelID string) contextWindowSpec {
	if spec == nil {
		return contextWindowSpec{}
	}
	want := strings.TrimSpace(modelID)
	if want == "" {
		want = strings.TrimSpace(spec.DefaultModel)
	}
	var out contextWindowSpec
	if want != "" {
		for _, m := range spec.Models {
			if strings.EqualFold(strings.TrimSpace(m.ID), want) {
				out = sanitizeContextWindowSpec(m.ContextWindow, m.AutoCompactWindow)
				break
			}
		}
	}
	if cached := cachedPluginModelWindow(spec, want); cached.effectiveWindow() > 0 {
		out = out.mergeFallback(cached)
	}
	return out
}

// resolveConfiguredRouterWindow resolves explicitly declared or plugin-cached
// context window sizing for agentKind/model without spawning subprocesses or
// acquiring sp.mu. Returns zero when no explicit override/plugin window exists.
func (s *Server) resolveConfiguredRouterWindow(agentKind, model string, overrides map[string]EngineLaunchOverride, askPermissions bool) contextWindowSpec {
	norm := normalizeKindToken(agentKind)
	if norm == "" {
		return contextWindowSpec{}
	}
	wantModel := strings.TrimSpace(model)
	hasLocalDir := s != nil && (s.dataDir != "" || s.home != "" || s.sup.dataDir() != "")

	fromSpec := func(spec *AgentPluginSpec) contextWindowSpec {
		if spec == nil {
			return contextWindowSpec{}
		}
		out := modelContextWindowFromPluginSpec(spec, wantModel)
		out = out.mergeFallback(sanitizeContextWindowSpec(spec.ContextWindow, spec.AutoCompactWindow))
		if !askPermissions && len(spec.BypassEnv) > 0 {
			out = out.mergeFallback(contextWindowFromEnvMap(spec.BypassEnv))
		}
		if len(spec.Env) > 0 {
			out = out.mergeFallback(contextWindowFromEnvMap(spec.Env))
		}
		return out
	}

	var out contextWindowSpec
	if _, isBuiltin := kinds[norm]; isBuiltin {
		if ov, ok := overrides[norm]; ok && (strings.TrimSpace(ov.Command) != "" || ov.ContextWindow > 0 || ov.AutoCompactWindow > 0) {
			out = sanitizeContextWindowSpec(ov.ContextWindow, ov.AutoCompactWindow)
			out = out.mergeFallback(contextWindowFromEnvMap(ov.Env))
		}
		if hasLocalDir {
			if p := s.localBuiltinOverridePlugin(norm); p != nil {
				out = out.mergeFallback(fromSpec(p))
			}
		}
	} else if hasLocalDir {
		if p := s.localStandalonePlugin(norm); p != nil {
			out = out.mergeFallback(fromSpec(p))
		}
	}

	if s != nil {
		supPlugins := s.sup.localPlugins()
		if supPlugins != nil {
			if pw := supPlugins.CachedContextWindowForAgent(norm); pw.effectiveWindow() > 0 {
				out = out.mergeFallback(pw)
			}
		}
		if s.quota != nil && s.quota.pluginMgr != nil && s.quota.pluginMgr != supPlugins {
			if pw := s.quota.pluginMgr.CachedContextWindowForAgent(norm); pw.effectiveWindow() > 0 {
				out = out.mergeFallback(pw)
			}
		}
	}
	return out
}

func (sp *Super) routerActiveModelLocked(alive bool, eff Settings) string {
	if alive {
		if run := sp.routerRunLocked(); run != nil && strings.TrimSpace(run[0]) != "" {
			return strings.TrimSpace(run[0])
		}
		if launch := sp.routerLaunchLocked(); launch != nil && strings.TrimSpace(launch.Model) != "" {
			return strings.TrimSpace(launch.Model)
		}
	}
	return strings.TrimSpace(eff.RouterModel)
}

// routerCanonicalForLocked is the canonical router state when it is the
// router at pane or of session, else nil.
func (sp *Super) routerCanonicalForLocked(pane, session string) *routerCanonicalState {
	canon := sp.routerCanonicalLocked()
	if canon == nil {
		return nil
	}
	pane = strings.TrimSpace(pane)
	session = strings.TrimSpace(session)
	if (canon.PaneID != "" && pane != "" && canon.PaneID == pane) ||
		(canon.Session != "" && session != "" && canon.Session == session) {
		return canon
	}
	return nil
}

func (sp *Super) routerCanonicalWindowLocked(pane, session string) contextWindowSpec {
	canon := sp.routerCanonicalForLocked(pane, session)
	if canon == nil {
		return contextWindowSpec{}
	}
	return sanitizeContextWindowSpec(canon.ContextWindow, canon.AutoCompactWindow)
}

// routerReportedWindow is the window Claude Code's status line last reported
// for the live claude router's session (see startRouterAgent), when this run
// of the router wrote it; else 0.
func (sp *Super) routerReportedWindow(a liveAgent) int {
	sess := strings.TrimSpace(a.Session)
	if sp == nil || sp.s == nil || normalizeRouterLiveKind(a.Kind) != "claude" || len(sess) != 36 || !uuidRe.MatchString(sess) {
		return 0
	}
	sp.mu.Lock()
	var since time.Time
	if canon := sp.routerCanonicalForLocked(a.Pane, sess); canon != nil {
		since = canon.LaunchedAt
	}
	sp.mu.Unlock()
	if since.IsZero() {
		return 0
	}
	sl := &statusLineCtx{path: filepath.Join(sp.s.statusLineDir(), sess+".json"), since: since}
	if sl.read(); !validContextWindowTokens(sl.snap.Capacity) {
		return 0
	}
	return sl.snap.Capacity
}

func (sp *Super) routerObservedWindowLocked(pane, session string) contextWindowSpec {
	if cw := sp.routerCanonicalWindowLocked(pane, session); cw.effectiveWindow() > 0 {
		return cw
	}
	p := sp.routerWindowProbe
	if p == nil || !p.found {
		return contextWindowSpec{}
	}
	pane = strings.TrimSpace(pane)
	session = strings.TrimSpace(session)
	if (p.paneID != "" && pane != "" && p.paneID == pane) ||
		(p.session != "" && session != "" && p.session == session) {
		return sanitizeContextWindowSpec(p.spec.ContextWindow, p.spec.AutoCompactWindow)
	}
	return contextWindowSpec{}
}

func (sp *Super) routerFallbackWindow(activeKind, activeModel string, args []string, configured contextWindowSpec) contextWindowSpec {
	if configured.effectiveWindow() > 0 {
		return configured
	}
	var base contextWindowSpec
	kind := normalizeRouterLiveKind(activeKind)
	if kind == "" || kind == "claude" {
		if sp != nil && sp.s != nil {
			base = sp.s.claudeWindowSpec(args)
		} else {
			base = contextWindowSpec{ContextWindow: 200000}
		}
	} else {
		if kind == "codex" && sp != nil && sp.s != nil {
			if spec := sp.s.codexWindowSpec(args); spec.effectiveWindow() > 0 {
				base = spec
			}
		}
		if base.effectiveWindow() <= 0 {
			model := strings.TrimSpace(activeModel)
			for i, a := range args {
				if a == "--model" && i+1 < len(args) {
					model = args[i+1]
				} else if strings.HasPrefix(a, "--model=") {
					model = strings.TrimPrefix(a, "--model=")
				}
			}
			low := strings.ToLower(model)
			if strings.Contains(low, "[1m]") || strings.Contains(low, "context=1m") {
				base = contextWindowSpec{ContextWindow: 1000000}
			} else {
				base = contextWindowSpec{ContextWindow: 200000}
			}
		}
	}
	if configured.AutoCompactPct > 0 {
		return configured.mergeFallback(base)
	}
	return base
}

// resolveRouterWindow resolves the active router session's context window
// without holding sp.mu across file I/O, process inspection or plugin lookups.
// Claude Code's own report of a claude router's window wins over the declared
// one; the declared auto-compact threshold still applies.
func (sp *Super) resolveRouterWindow(ctx context.Context, a liveAgent, now time.Time) contextWindowSpec {
	win := sp.resolveRouterDeclaredWindow(ctx, a, now)
	if rep := sanitizeContextWindowSpec(sp.routerReportedWindow(a), win.AutoCompactWindow); rep.ContextWindow > 0 {
		return rep
	}
	return win
}

// resolveRouterDeclaredWindow resolves the router's window short of Claude's
// own report. Precedence:
//  1. Session-bound persisted routerCanonicalState (survives Hub restarts).
//  2. Live foreground process inspection (herdr pane.process_info: /proc env
//     and --settings / -c argv), bound & persisted to routerCanonicalState.
//  3. Declarative/cached plugin, override, or per-model context_window config.
//  4. Native Claude settings/env (only for native claude), model [1m] tag, or 200K.
func (sp *Super) resolveRouterDeclaredWindow(ctx context.Context, a liveAgent, now time.Time) contextWindowSpec {
	if sp == nil {
		return contextWindowSpec{ContextWindow: 200000}
	}
	if now.IsZero() {
		now = sp.now()
	}
	sp.mu.Lock()
	eff := sp.effectiveRouterSettingsLocked()
	activeKind := sp.routerActiveAgentKindLocked(true, a.Kind, eff)
	activeModel := sp.routerActiveModelLocked(true, eff)
	args := sp.routerArgsLocked()
	overrides := cloneEngineOverrides(eff.EngineOverrides)
	askPerms := eff.AskPermissions
	detectKind := sp.routerExpectedLiveKindLocked(activeKind, eff)
	if detectKind == "" {
		detectKind = normalizeKindToken(a.Kind)
	}
	if cw := sp.routerCanonicalWindowLocked(a.Pane, a.Session); cw.effectiveWindow() > 0 {
		sp.mu.Unlock()
		return cw
	}
	skipProbe := false
	pane := strings.TrimSpace(a.Pane)
	sess := strings.TrimSpace(a.Session)
	if p := sp.routerWindowProbe; p != nil && pane != "" && p.paneID == pane {
		sameSess := p.session == sess || (sess == "" && p.session != "")
		if p.found && p.spec.effectiveWindow() > 0 && sameSess {
			spec := p.spec
			sp.mu.Unlock()
			return spec
		}
		if !p.found && sameSess && now.Sub(p.at) < routerWindowProbeRetryInterval {
			skipProbe = true
		}
	}
	sp.mu.Unlock()

	var configured contextWindowSpec
	if sp.s != nil {
		configured = sp.s.resolveConfiguredRouterWindow(activeKind, activeModel, overrides, askPerms)
	}
	allowCodexConfig := normalizeRouterLiveKind(activeKind) == "codex" && configured.effectiveWindow() == 0

	if !skipProbe && pane != "" && sp.s != nil && sp.s.herdr != nil && !isACPBridgeRouterKind(sp.s, normalizeRouterLiveKind(a.Kind)) {
		pctx, pcancel := context.WithTimeout(ctx, 2*time.Second)
		procWin, found := inspectPaneProcessContextWindowWithCodexConfig(pctx, sp.s.herdr, pane, detectKind, sp.s.home, allowCodexConfig)
		pcancel()
		if found && procWin.effectiveWindow() <= 0 && procWin.AutoCompactPct > 0 {
			fb := sp.routerFallbackWindow(activeKind, activeModel, args, configured)
			procWin = procWin.mergeFallback(fb)
		}
		sp.mu.Lock()
		sp.routerWindowProbe = &routerWindowProbeCache{
			paneID:  pane,
			session: sess,
			at:      now,
			found:   found,
			spec:    procWin,
		}
		if found && procWin.effectiveWindow() > 0 {
			sp.setRouterCanonicalWindowLocked(pane, a.Kind, sess, procWin, now)
			sp.mu.Unlock()
			return procWin
		}
		sp.mu.Unlock()
	}

	return sp.routerFallbackWindow(activeKind, activeModel, args, configured)
}

// resolveLaunchedRouterWindow resolves any explicit runtime or declarative
// context window right after launching a fresh router pane so it can be bound
// onto routerCanonicalState immediately. Returns zero for plain default 200K.
func (sp *Super) resolveLaunchedRouterWindow(ctx context.Context, paneID, wantKind string, eff Settings) (win contextWindowSpec, fromProcess bool) {
	if sp == nil || sp.s == nil {
		return contextWindowSpec{}, false
	}
	sp.mu.Lock()
	detectKind := sp.routerExpectedLiveKindLocked(wantKind, eff)
	if detectKind == "" {
		detectKind = normalizeKindToken(wantKind)
	}
	overrides := cloneEngineOverrides(eff.EngineOverrides)
	sp.mu.Unlock()

	cfgWin := sp.s.resolveConfiguredRouterWindow(wantKind, eff.RouterModel, overrides, eff.AskPermissions)
	allowCodexConfig := normalizeRouterLiveKind(wantKind) == "codex" && cfgWin.effectiveWindow() == 0

	if strings.TrimSpace(paneID) != "" && sp.s.herdr != nil && !isACPBridgeRouterKind(sp.s, normalizeRouterLiveKind(wantKind)) {
		pctx, pcancel := context.WithTimeout(ctx, 2*time.Second)
		procWin, found := inspectPaneProcessContextWindowWithCodexConfig(pctx, sp.s.herdr, paneID, detectKind, sp.s.home, allowCodexConfig)
		pcancel()
		if found && procWin.effectiveWindow() <= 0 && procWin.AutoCompactPct > 0 {
			procWin = procWin.mergeFallback(sp.routerFallbackWindow(wantKind, eff.RouterModel, eff.RouterArgs, cfgWin))
		}
		if found && procWin.effectiveWindow() > 0 {
			return procWin, true
		}
	}
	if cfgWin.effectiveWindow() > 0 {
		return cfgWin, false
	}
	if cfgWin.AutoCompactPct > 0 {
		return cfgWin.mergeFallback(sp.routerFallbackWindow(wantKind, eff.RouterModel, eff.RouterArgs, contextWindowSpec{})), false
	}
	if allowCodexConfig {
		if cxWin := sp.s.codexWindowSpec(eff.RouterArgs); cxWin.effectiveWindow() > 0 {
			return cxWin, false
		}
	}
	return contextWindowSpec{}, false
}

package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Unified local engine plugin registry & command-override engine.
//
// Users drop declarative JSON manifests in `~/.calico/agents/*.json`:
//   - protocol: "acp" — standalone local ACP v1 stdio agent driven by `calico _bridge <id>`.
//   - protocol: "tui" — either a launch-command override for a built-in engine
//     (when id matches a canonical built-in kind such as "codex" or "claude")
//     or a standalone custom TUI agent launched via the generic shell-command path
//     with Herdr's `HERDR_AGENT=<detect_as>` detection hint.
//
// Built-in engine command overrides may also be configured via Settings.EngineOverrides
// (persisted in SQLite settings and edited in Web Settings -> Engines).

const (
	maxAgentPluginFileBytes = 64 * 1024
	maxEngineOverrides      = 8
	maxPluginEnvEntries     = 32
	maxPluginEnvValueLen    = 4096
	maxPluginArgs           = 32
	maxPluginArgLen         = 500
	pluginModelsProbeTTL    = 10 * time.Second
)

var (
	pluginIDRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	pluginEnvKeyRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	pluginCmdTokenRe = regexp.MustCompile(`^[A-Za-z0-9._/~+@:-]{1,240}$`)
	pluginReservedID = map[string]bool{
		"shell":   true,
		"calico":  true,
		"dream":   true,
		"default": true,
		"none":    true,
		"all":     true,
	}
)

// AgentPluginModel accepts either a plain model ID string ("my-model") or a
// structured object ({id/key, label/display_name/name, note, efforts, compatible, context_window, auto_compact_window}).
type AgentPluginModel struct {
	ID                string   `json:"id"`
	Label             string   `json:"label,omitempty"`
	Note              string   `json:"note,omitempty"`
	Efforts           []string `json:"efforts,omitempty"`
	Compatible        *bool    `json:"compatible,omitempty"`
	ContextWindow     int      `json:"context_window,omitempty"`
	AutoCompactWindow int      `json:"auto_compact_window,omitempty"`
}

func (m *AgentPluginModel) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		m.ID = strings.TrimSpace(s)
		return nil
	}
	var raw struct {
		ID                     string   `json:"id"`
		Key                    string   `json:"key"`
		Label                  string   `json:"label"`
		DisplayName            string   `json:"display_name"`
		Name                   string   `json:"name"`
		Note                   string   `json:"note"`
		Efforts                []string `json:"efforts"`
		Compatible             *bool    `json:"compatible"`
		ContextWindow          int      `json:"context_window"`
		ContextWindowCamel     int      `json:"contextWindow"`
		AutoCompactWindow      int      `json:"auto_compact_window"`
		AutoCompactWindowCamel int      `json:"autoCompactWindow"`
	}
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return err
	}
	m.ID = strings.TrimSpace(orStr(raw.ID, raw.Key))
	m.Label = strings.TrimSpace(orStr(raw.Label, orStr(raw.DisplayName, raw.Name)))
	m.Note = strings.TrimSpace(raw.Note)
	m.Efforts = raw.Efforts
	m.Compatible = raw.Compatible
	m.ContextWindow = firstPositive(raw.ContextWindow, raw.ContextWindowCamel)
	m.AutoCompactWindow = firstPositive(raw.AutoCompactWindow, raw.AutoCompactWindowCamel)
	return nil
}

// AgentPluginSpec is the declarative JSON schema loaded from ~/.calico/agents/*.json.
type AgentPluginSpec struct {
	ID          string `json:"id"`
	Kind        string `json:"kind,omitempty"` // accepted alias when "id" is omitted
	Label       string `json:"label,omitempty"`
	Name        string `json:"name,omitempty"` // accepted alias when "label" is omitted
	Subtitle    string `json:"subtitle,omitempty"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`

	// Protocol is "acp" (stdio ACP v1 bridge) or "tui" (direct terminal command / built-in override).
	Protocol string `json:"protocol,omitempty"`

	Command string            `json:"command"`
	Bin     string            `json:"bin,omitempty"` // accepted alias when "command" is omitted
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`

	Models        []AgentPluginModel `json:"models,omitempty"`
	ModelsCommand []string           `json:"models_command,omitempty"`
	DefaultModel  string             `json:"default_model,omitempty"`
	Efforts       []string           `json:"efforts,omitempty"`
	DefaultEffort string             `json:"default_effort,omitempty"`

	ModelEnv           string            `json:"model_env,omitempty"`
	ModelFlag          string            `json:"model_flag,omitempty"`
	EffortEnv          string            `json:"effort_env,omitempty"`
	EffortFlag         string            `json:"effort_flag,omitempty"`
	CwdFlag            string            `json:"cwd_flag,omitempty"`
	BypassArgs         []string          `json:"bypass_args,omitempty"`
	BypassEnv          map[string]string `json:"bypass_env,omitempty"`
	PermissionModeFlag string            `json:"permission_mode_flag,omitempty"`
	DefaultPermMode    string            `json:"default_permission_mode,omitempty"`
	SupportsEffort     *bool             `json:"supports_effort,omitempty"`
	SendConfigSetModel *bool             `json:"send_config_set_model,omitempty"`

	DetectAs          string `json:"detect_as,omitempty"`
	QuotaKind         string `json:"quota_kind,omitempty"`
	ContextWindow     int    `json:"context_window,omitempty"`
	AutoCompactWindow int    `json:"auto_compact_window,omitempty"`
	CacheTTL          string `json:"cache_ttl,omitempty"`

	Source               string   `json:"source,omitempty"`
	PlaceholderToolTitle string   `json:"placeholder_tool_title,omitempty"`
	StderrIgnorePrefixes []string `json:"stderr_ignore_prefixes,omitempty"`

	// Runtime metadata (never serialized back to config files).
	SourceFile      string    `json:"-"`
	BuiltinOverride bool      `json:"-"`
	ModTime         time.Time `json:"-"`
}

func (p *AgentPluginSpec) supportsEffort() bool {
	if p == nil {
		return false
	}
	if p.SupportsEffort != nil {
		return *p.SupportsEffort
	}
	return len(p.Efforts) > 0 || p.EffortFlag != "" || p.EffortEnv != ""
}

func (p *AgentPluginSpec) sendConfigSetModel() bool {
	if p == nil {
		return false
	}
	if p.SendConfigSetModel != nil {
		return *p.SendConfigSetModel
	}
	return true
}

func (p *AgentPluginSpec) toLaunchOverride() EngineLaunchOverride {
	return EngineLaunchOverride{
		Command:           p.Command,
		Args:              slices.Clone(p.Args),
		Env:               cloneStringMap(p.Env),
		DetectAs:          p.DetectAs,
		QuotaKind:         p.QuotaKind,
		ContextWindow:     p.ContextWindow,
		AutoCompactWindow: p.AutoCompactWindow,
		CacheTTL:          p.CacheTTL,
	}
}

func (p *AgentPluginSpec) fingerprint() string {
	return fmt.Sprintf("%s|%s|%d", p.ID, p.SourceFile, p.ModTime.UnixNano())
}

// AgentPluginError captures a non-fatal load/validation failure for one file in
// ~/.calico/agents/ so Settings can surface actionable feedback without breaking startup.
type AgentPluginError struct {
	File  string `json:"file"`
	Error string `json:"error"`
}

// AgentPluginCatalog is the result of scanning <calicoDir>/agents/*.json.
type AgentPluginCatalog struct {
	Plugins []*AgentPluginSpec
	Errors  []AgentPluginError
}

// AgentPluginView is the safe, public metadata returned by GET /api/agent-plugins.
// It intentionally omits raw Env values to avoid exposing local secrets over HTTP.
type AgentPluginView struct {
	ID                string   `json:"id"`
	Label             string   `json:"label"`
	Subtitle          string   `json:"subtitle,omitempty"`
	Description       string   `json:"description,omitempty"`
	Icon              string   `json:"icon,omitempty"`
	Protocol          string   `json:"protocol"`
	Command           string   `json:"command"`
	ResolvedBin       string   `json:"resolved_bin,omitempty"`
	Installed         bool     `json:"installed"`
	BuiltinOverride   bool     `json:"builtin_override,omitempty"`
	DetectAs          string   `json:"detect_as,omitempty"`
	QuotaKind         string   `json:"quota_kind,omitempty"`
	ContextWindow     int      `json:"context_window,omitempty"`
	AutoCompactWindow int      `json:"auto_compact_window,omitempty"`
	CacheTTL          string   `json:"cache_ttl,omitempty"`
	DefaultModel      string   `json:"default_model,omitempty"`
	DefaultEffort     string   `json:"default_effort,omitempty"`
	Efforts           []string `json:"efforts,omitempty"`
	SupportsEffort    *bool    `json:"supports_effort,omitempty"`
	HasDynamicModels  bool     `json:"has_dynamic_models,omitempty"`
	ModelCount        int      `json:"model_count,omitempty"`
	EnvKeys           []string `json:"env_keys,omitempty"`
	SourceFile        string   `json:"source_file,omitempty"`
}

func (v *AgentPluginView) supportsEffort() bool {
	if v == nil {
		return false
	}
	if v.SupportsEffort != nil {
		return *v.SupportsEffort
	}
	return len(v.Efforts) > 0
}

// ---------------------------------------------------------------- validation

func validateCommandToken(cmd string) error {
	c := strings.TrimSpace(cmd)
	if c == "" {
		return errors.New("command is required")
	}
	if len(c) > 240 {
		return errors.New("command is too long (max 240 characters)")
	}
	if strings.ContainsAny(c, " \t\r\n;&|$`<>()*?[]{}!\"'\\") || !pluginCmdTokenRe.MatchString(c) {
		return fmt.Errorf("invalid command %q (use a single executable name or path; put arguments in args)", c)
	}
	return nil
}

func validateEnvMap(env map[string]string) error {
	if len(env) > maxPluginEnvEntries {
		return fmt.Errorf("too many env entries (max %d)", maxPluginEnvEntries)
	}
	for k, v := range env {
		if !pluginEnvKeyRe.MatchString(k) {
			return fmt.Errorf("invalid env variable name %q", k)
		}
		if len(v) > maxPluginEnvValueLen {
			return fmt.Errorf("env %s value too long (max %d)", k, maxPluginEnvValueLen)
		}
		if strings.ContainsAny(v, "\x00\r\n") {
			return fmt.Errorf("env %s value must be single-line without NUL bytes", k)
		}
	}
	return nil
}

func validateArgsList(args []string) error {
	if len(args) > maxPluginArgs {
		return fmt.Errorf("too many args (max %d)", maxPluginArgs)
	}
	for _, a := range args {
		if len(a) > maxPluginArgLen {
			return fmt.Errorf("argument too long (max %d)", maxPluginArgLen)
		}
		if strings.ContainsAny(a, "\x00\r\n") {
			return errors.New("arguments cannot contain newlines or NUL bytes")
		}
	}
	return nil
}

func validateDetectAs(v string) error {
	d := strings.TrimSpace(v)
	if d == "" || strings.EqualFold(d, "none") {
		return nil
	}
	if !pluginIDRe.MatchString(strings.ToLower(d)) {
		return fmt.Errorf("invalid detect_as %q", d)
	}
	return nil
}

func normalizeOptionalQuotaKind(v string) string {
	q := strings.ToLower(strings.TrimSpace(v))
	if q == "" {
		return ""
	}
	if canon, ok := kinds[q]; ok {
		return canon
	}
	return q
}

func validateOptionalQuotaKind(v string) error {
	q := normalizeOptionalQuotaKind(v)
	if q == "" {
		return nil
	}
	if !pluginIDRe.MatchString(q) || pluginReservedID[q] {
		return fmt.Errorf("invalid quota_kind %q", v)
	}
	return nil
}

func parseOptionalCacheTTL(v string) (time.Duration, error) {
	raw := strings.TrimSpace(v)
	if raw == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid cache_ttl %q: %w", v, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("invalid cache_ttl %q: must be > 0", v)
	}
	return d, nil
}

func normalizeAndValidateEngineOverrides(raw map[string]EngineLaunchOverride) (map[string]EngineLaunchOverride, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]EngineLaunchOverride, len(raw))
	for k, ov := range raw {
		normKey := strings.ToLower(strings.TrimSpace(k))
		if canon, ok := kinds[normKey]; ok {
			normKey = canon
		}
		if !slices.Contains(agentKinds, normKey) {
			return nil, fmt.Errorf("unknown built-in engine kind %q in engine_overrides", k)
		}
		cmd := strings.TrimSpace(ov.Command)
		var cleanArgs []string
		for _, a := range ov.Args {
			if t := strings.TrimSpace(a); t != "" {
				cleanArgs = append(cleanArgs, t)
			}
		}
		var cleanEnv map[string]string
		if len(ov.Env) > 0 {
			cleanEnv = make(map[string]string, len(ov.Env))
			for ek, ev := range ov.Env {
				ek = strings.TrimSpace(ek)
				if ek == "" && strings.TrimSpace(ev) == "" {
					continue
				}
				cleanEnv[ek] = ev
			}
			if len(cleanEnv) == 0 {
				cleanEnv = nil
			}
		}
		detectAs := strings.ToLower(strings.TrimSpace(ov.DetectAs))
		if canon, ok := kinds[detectAs]; ok {
			detectAs = canon
		}
		quotaKind := normalizeOptionalQuotaKind(ov.QuotaKind)
		cacheTTL := strings.TrimSpace(ov.CacheTTL)
		// Empty command with no extra fields clears the override cleanly.
		if cmd == "" && len(cleanArgs) == 0 && len(cleanEnv) == 0 && ov.ContextWindow == 0 && ov.AutoCompactWindow == 0 && cacheTTL == "" {
			continue
		}
		if err := validateCommandToken(cmd); err != nil {
			return nil, fmt.Errorf("engine_overrides.%s: %w", normKey, err)
		}
		if err := validateArgsList(cleanArgs); err != nil {
			return nil, fmt.Errorf("engine_overrides.%s: %w", normKey, err)
		}
		if err := validateEnvMap(cleanEnv); err != nil {
			return nil, fmt.Errorf("engine_overrides.%s: %w", normKey, err)
		}
		if err := validateDetectAs(detectAs); err != nil {
			return nil, fmt.Errorf("engine_overrides.%s: %w", normKey, err)
		}
		if err := validateOptionalQuotaKind(quotaKind); err != nil {
			return nil, fmt.Errorf("engine_overrides.%s: %w", normKey, err)
		}
		if err := validateOptionalContextWindows(ov.ContextWindow, ov.AutoCompactWindow); err != nil {
			return nil, fmt.Errorf("engine_overrides.%s: %w", normKey, err)
		}
		if _, err := parseOptionalCacheTTL(cacheTTL); err != nil {
			return nil, fmt.Errorf("engine_overrides.%s: %w", normKey, err)
		}
		out[normKey] = EngineLaunchOverride{
			Command:           cmd,
			Args:              cleanArgs,
			Env:               cleanEnv,
			DetectAs:          detectAs,
			QuotaKind:         quotaKind,
			ContextWindow:     ov.ContextWindow,
			AutoCompactWindow: ov.AutoCompactWindow,
			CacheTTL:          cacheTTL,
		}
	}
	if len(out) > maxEngineOverrides {
		return nil, fmt.Errorf("too many engine_overrides (max %d)", maxEngineOverrides)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	cp := make(map[string]string, len(m))
	for k, v := range m {
		cp[k] = v
	}
	return cp
}

func cloneEngineOverrides(m map[string]EngineLaunchOverride) map[string]EngineLaunchOverride {
	if len(m) == 0 {
		return nil
	}
	cp := make(map[string]EngineLaunchOverride, len(m))
	for k, v := range m {
		cp[k] = EngineLaunchOverride{
			Command:           v.Command,
			Args:              slices.Clone(v.Args),
			Env:               cloneStringMap(v.Env),
			DetectAs:          v.DetectAs,
			QuotaKind:         v.QuotaKind,
			ContextWindow:     v.ContextWindow,
			AutoCompactWindow: v.AutoCompactWindow,
			CacheTTL:          v.CacheTTL,
		}
	}
	return cp
}

// ---------------------------------------------------------------- discovery

// DiscoverAgentPlugins scans <calicoDir>/plugins/<id>/plugin.json (bridge kind,
// authoritative) and <calicoDir>/agents/*.json (legacy) and returns all valid
// plugin specs plus non-fatal per-file errors. Missing directories or malformed
// files never block Calico from starting.
func DiscoverAgentPlugins(calicoDir string) AgentPluginCatalog {
	var cat AgentPluginCatalog
	if strings.TrimSpace(calicoDir) == "" {
		return cat
	}
	seen := map[string]bool{}
	plugSpecs, disabledIDs, plugErrs := discoverPluginAgentSpecs(calicoDir)
	cat.Errors = append(cat.Errors, plugErrs...)
	for id := range disabledIDs {
		seen[id] = true
	}
	for _, spec := range plugSpecs {
		if seen[spec.ID] {
			continue
		}
		seen[spec.ID] = true
		cat.Plugins = append(cat.Plugins, spec)
	}
	legacy := discoverLegacyAgentPlugins(calicoDir)
	cat.Errors = append(cat.Errors, legacy.Errors...)
	for _, spec := range legacy.Plugins {
		if seen[spec.ID] {
			continue
		}
		seen[spec.ID] = true
		cat.Plugins = append(cat.Plugins, spec)
	}
	return cat
}

func discoverLegacyAgentPlugins(calicoDir string) AgentPluginCatalog {
	var cat AgentPluginCatalog
	if strings.TrimSpace(calicoDir) == "" {
		return cat
	}
	dir := filepath.Join(calicoDir, "agents")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return cat
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	seen := map[string]bool{}
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(strings.ToLower(name), ".json") {
			continue
		}
		full := filepath.Join(dir, name)
		spec, err := loadAgentPluginFile(full)
		if err != nil {
			log.Printf("skip agent plugin %s: %v", full, err)
			cat.Errors = append(cat.Errors, AgentPluginError{File: name, Error: err.Error()})
			continue
		}
		if seen[spec.ID] {
			msg := fmt.Sprintf("duplicate plugin id %q", spec.ID)
			log.Printf("skip agent plugin %s: %s", full, msg)
			cat.Errors = append(cat.Errors, AgentPluginError{File: name, Error: msg})
			continue
		}
		seen[spec.ID] = true
		cat.Plugins = append(cat.Plugins, spec)
	}
	return cat
}

func loadAgentPluginFile(path string) (*AgentPluginSpec, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if fi.Size() > maxAgentPluginFileBytes {
		return nil, fmt.Errorf("file too large (%d bytes; max %d)", fi.Size(), maxAgentPluginFileBytes)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var spec AgentPluginSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, fmt.Errorf("parse json: %w", err)
	}
	if err := normalizeAndValidatePluginSpec(&spec); err != nil {
		return nil, err
	}
	spec.SourceFile = filepath.Base(path)
	spec.ModTime = fi.ModTime()
	return &spec, nil
}

func normalizeAndValidatePluginSpec(spec *AgentPluginSpec) error {
	spec.ID = strings.ToLower(strings.TrimSpace(orStr(spec.ID, spec.Kind)))
	if spec.ID == "" {
		return errors.New("id is required")
	}
	if !pluginIDRe.MatchString(spec.ID) {
		return fmt.Errorf("invalid id %q (must match ^[a-z0-9][a-z0-9_-]{0,31}$)", spec.ID)
	}
	if pluginReservedID[spec.ID] {
		return fmt.Errorf("id %q is reserved", spec.ID)
	}

	// Map built-in aliases (e.g. "antigravity" -> "agy") so built-in overrides stay canonical.
	if canon, ok := kinds[spec.ID]; ok {
		spec.ID = canon
		spec.BuiltinOverride = true
	}

	spec.Protocol = strings.ToLower(strings.TrimSpace(spec.Protocol))
	if spec.Protocol == "" {
		if spec.BuiltinOverride {
			spec.Protocol = "tui"
		} else {
			spec.Protocol = "acp"
		}
	}
	if spec.Protocol != "acp" && spec.Protocol != "tui" {
		return fmt.Errorf("unsupported protocol %q (must be \"acp\" or \"tui\")", spec.Protocol)
	}
	if spec.BuiltinOverride && spec.Protocol != "tui" {
		return fmt.Errorf("built-in engine %q only supports protocol \"tui\" command override", spec.ID)
	}

	spec.Command = strings.TrimSpace(orStr(spec.Command, spec.Bin))
	if err := validateCommandToken(spec.Command); err != nil {
		return err
	}
	if err := validateArgsList(spec.Args); err != nil {
		return err
	}
	if err := validateArgsList(spec.BypassArgs); err != nil {
		return fmt.Errorf("bypass_args: %w", err)
	}
	if err := validateArgsList(spec.ModelsCommand); err != nil {
		return fmt.Errorf("models_command: %w", err)
	}
	if err := validateEnvMap(spec.Env); err != nil {
		return err
	}
	if err := validateEnvMap(spec.BypassEnv); err != nil {
		return fmt.Errorf("bypass_env: %w", err)
	}
	if spec.ModelEnv = strings.TrimSpace(spec.ModelEnv); spec.ModelEnv != "" && !pluginEnvKeyRe.MatchString(spec.ModelEnv) {
		return fmt.Errorf("invalid model_env %q", spec.ModelEnv)
	}
	if spec.EffortEnv = strings.TrimSpace(spec.EffortEnv); spec.EffortEnv != "" && !pluginEnvKeyRe.MatchString(spec.EffortEnv) {
		return fmt.Errorf("invalid effort_env %q", spec.EffortEnv)
	}
	for _, pair := range []struct {
		name string
		val  *string
	}{
		{"model_flag", &spec.ModelFlag},
		{"effort_flag", &spec.EffortFlag},
		{"cwd_flag", &spec.CwdFlag},
		{"permission_mode_flag", &spec.PermissionModeFlag},
	} {
		*pair.val = strings.TrimSpace(*pair.val)
		if *pair.val != "" && strings.ContainsAny(*pair.val, " \t\r\n\x00") {
			return fmt.Errorf("%s cannot contain whitespace", pair.name)
		}
	}

	spec.DetectAs = strings.ToLower(strings.TrimSpace(spec.DetectAs))
	if canon, ok := kinds[spec.DetectAs]; ok {
		spec.DetectAs = canon
	}
	if err := validateDetectAs(spec.DetectAs); err != nil {
		return err
	}
	spec.QuotaKind = normalizeOptionalQuotaKind(spec.QuotaKind)
	if err := validateOptionalQuotaKind(spec.QuotaKind); err != nil {
		return err
	}
	if err := validateOptionalContextWindows(spec.ContextWindow, spec.AutoCompactWindow); err != nil {
		return err
	}
	spec.CacheTTL = strings.TrimSpace(spec.CacheTTL)
	if _, err := parseOptionalCacheTTL(spec.CacheTTL); err != nil {
		return err
	}

	spec.DefaultModel = strings.TrimSpace(spec.DefaultModel)
	if spec.DefaultModel != "" && !modelNameRe.MatchString(spec.DefaultModel) {
		return fmt.Errorf("invalid default_model %q", spec.DefaultModel)
	}
	spec.DefaultEffort = strings.TrimSpace(spec.DefaultEffort)
	if spec.DefaultEffort != "" && !modelNameRe.MatchString(spec.DefaultEffort) {
		return fmt.Errorf("invalid default_effort %q", spec.DefaultEffort)
	}
	var cleanEfforts []string
	for _, e := range spec.Efforts {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if !modelNameRe.MatchString(e) {
			return fmt.Errorf("invalid effort %q", e)
		}
		if !slices.Contains(cleanEfforts, e) {
			cleanEfforts = append(cleanEfforts, e)
		}
	}
	spec.Efforts = cleanEfforts

	var cleanModels []AgentPluginModel
	seenModel := map[string]bool{}
	for _, m := range spec.Models {
		if m.Compatible != nil && !*m.Compatible {
			continue
		}
		if m.ID == "" || !modelNameRe.MatchString(m.ID) || seenModel[m.ID] {
			continue
		}
		if err := validateOptionalContextWindows(m.ContextWindow, m.AutoCompactWindow); err != nil {
			return fmt.Errorf("models.%s: %w", m.ID, err)
		}
		seenModel[m.ID] = true
		cleanModels = append(cleanModels, m)
	}
	spec.Models = cleanModels

	spec.Label = strings.TrimSpace(orStr(spec.Label, spec.Name))
	if spec.Label == "" {
		if spec.BuiltinOverride && agentNames[spec.ID] != "" {
			spec.Label = agentNames[spec.ID]
		} else {
			spec.Label = spec.ID
		}
	}
	spec.Subtitle = strings.TrimSpace(spec.Subtitle)
	spec.Description = strings.TrimSpace(spec.Description)
	spec.Icon = strings.ToLower(strings.TrimSpace(spec.Icon))
	spec.Source = strings.TrimSpace(spec.Source)
	spec.PlaceholderToolTitle = strings.TrimSpace(spec.PlaceholderToolTitle)
	return nil
}

// ---------------------------------------------------------------- executable resolution & shell lines

func isExecutableFile(p string) bool {
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	return fi.Mode().Perm()&0o111 != 0
}

// resolvePluginCommand resolves a plugin or override command to a local path.
// Absolute or ~/ paths are verified directly; bare command names reuse findBin.
func resolvePluginCommand(command, home string) string {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return ""
	}
	if strings.HasPrefix(cmd, "~/") || cmd == "~" {
		if home == "" {
			return ""
		}
		p := expandIn(home, cmd)
		if isExecutableFile(p) {
			return p
		}
		return ""
	}
	if strings.Contains(cmd, "/") {
		p := filepath.Clean(cmd)
		if isExecutableFile(p) {
			return p
		}
		return ""
	}
	return findBin(cmd, home)
}

// expandPluginCommandForShell turns ~/bin/x into <home>/bin/x so POSIX single-quoting
// preserves path resolution, while keeping bare names bare for target-shell PATH lookup.
func expandPluginCommandForShell(command, home string) string {
	cmd := strings.TrimSpace(command)
	if (strings.HasPrefix(cmd, "~/") || cmd == "~") && home != "" {
		return expandIn(home, cmd)
	}
	return cmd
}

// customCommandDetectKind resolves the Herdr detection target configured for a
// custom command launch (built-in engine override or standalone TUI plugin):
// explicit ov.DetectAs takes precedence, falling back to fallbackKind.
func customCommandDetectKind(ov EngineLaunchOverride, fallbackKind string) string {
	if detectAs := strings.TrimSpace(ov.DetectAs); detectAs != "" {
		return detectAs
	}
	return strings.TrimSpace(fallbackKind)
}

// buildCustomCommandLine builds the POSIX shell command typed into a fresh Herdr
// pane for a built-in engine override or custom TUI plugin.
//
// Argument precedence is strictly: env prefixes -> HERDR_AGENT hint -> command ->
// override static args -> Calico-synthesized args (model/effort/bypass/resume).
func buildCustomCommandLine(ov EngineLaunchOverride, defaultDetectAs string, calicoArgs []string, home string) string {
	var tokens []string
	hasHerdrAgentEnv := false
	if len(ov.Env) > 0 {
		keys := make([]string, 0, len(ov.Env))
		for k := range ov.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k == "HERDR_AGENT" {
				hasHerdrAgentEnv = true
			}
			tokens = append(tokens, k+"="+shellQuote(ov.Env[k]))
		}
	}
	detectAs := customCommandDetectKind(ov, defaultDetectAs)
	if !hasHerdrAgentEnv && detectAs != "" && !strings.EqualFold(detectAs, "none") {
		tokens = append(tokens, "HERDR_AGENT="+shellQuote(detectAs))
	}
	tokens = append(tokens, shellQuote(expandPluginCommandForShell(ov.Command, home)))
	for _, a := range ov.Args {
		tokens = append(tokens, shellQuote(a))
	}
	for _, a := range calicoArgs {
		tokens = append(tokens, shellQuote(a))
	}
	return strings.Join(tokens, " ")
}

func mergePluginEnv(base []string, layers ...map[string]string) []string {
	merged := map[string]string{}
	for _, layer := range layers {
		for k, v := range layer {
			if k != "" {
				merged[k] = v
			}
		}
	}
	if len(merged) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(merged))
	seen := make(map[string]bool, len(merged))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			out = append(out, kv)
			continue
		}
		if v, override := merged[k]; override {
			seen[k] = true
			out = append(out, k+"="+v)
			continue
		}
		out = append(out, kv)
	}
	extraKeys := make([]string, 0, len(merged))
	for k := range merged {
		if !seen[k] {
			extraKeys = append(extraKeys, k)
		}
	}
	sort.Strings(extraKeys)
	for _, k := range extraKeys {
		out = append(out, k+"="+merged[k])
	}
	return out
}

// ---------------------------------------------------------------- dynamic model discovery

func parsePluginModelsJSON(raw []byte) (models []ModelOpt, defaultModel string, efforts []string, defaultEffort string, win contextWindowSpec) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, "", nil, "", contextWindowSpec{}
	}
	extractList := func(items []AgentPluginModel) []ModelOpt {
		out := make([]ModelOpt, 0, len(items))
		seen := map[string]bool{}
		for _, item := range items {
			if item.Compatible != nil && !*item.Compatible {
				continue
			}
			id := strings.TrimSpace(item.ID)
			if id == "" || !modelNameRe.MatchString(id) || seen[id] {
				continue
			}
			seen[id] = true
			mw := sanitizeContextWindowSpec(item.ContextWindow, item.AutoCompactWindow)
			opt := ModelOpt{
				ID:                id,
				Label:             item.Label,
				Note:              item.Note,
				ContextWindow:     mw.ContextWindow,
				AutoCompactWindow: mw.AutoCompactWindow,
			}
			if item.Efforts != nil {
				opt.Efforts = slices.Clone(item.Efforts)
			}
			out = append(out, opt)
		}
		return out
	}
	if trimmed[0] == '[' {
		var items []AgentPluginModel
		if err := json.Unmarshal(trimmed, &items); err == nil {
			return extractList(items), "", nil, "", contextWindowSpec{}
		}
		return nil, "", nil, "", contextWindowSpec{}
	}
	if trimmed[0] == '{' {
		var env struct {
			Models                 []AgentPluginModel `json:"models"`
			Default                string             `json:"default"`
			DefaultModel           string             `json:"default_model"`
			Efforts                []string           `json:"efforts"`
			DefaultEffort          string             `json:"default_effort"`
			ContextWindow          int                `json:"context_window"`
			ContextWindowCamel     int                `json:"contextWindow"`
			AutoCompactWindow      int                `json:"auto_compact_window"`
			AutoCompactWindowCamel int                `json:"autoCompactWindow"`
		}
		if err := json.Unmarshal(trimmed, &env); err == nil {
			def := strings.TrimSpace(orStr(env.Default, env.DefaultModel))
			if !modelNameRe.MatchString(def) {
				def = ""
			}
			defEff := strings.TrimSpace(env.DefaultEffort)
			if !modelNameRe.MatchString(defEff) {
				defEff = ""
			}
			topWin := sanitizeContextWindowSpec(
				firstPositive(env.ContextWindow, env.ContextWindowCamel),
				firstPositive(env.AutoCompactWindow, env.AutoCompactWindowCamel),
			)
			return extractList(env.Models), def, env.Efforts, defEff, topWin
		}
	}
	return nil, "", nil, "", contextWindowSpec{}
}

func (s *Server) pluginModels(ctx context.Context, info *ModelInfo, spec *AgentPluginSpec) {
	if spec == nil {
		return
	}
	info.Kind = spec.ID
	info.Default = spec.DefaultModel
	info.ContextWindow = spec.ContextWindow
	info.AutoCompactWindow = spec.AutoCompactWindow
	if spec.supportsEffort() {
		info.DefaultEffort = spec.DefaultEffort
		if len(spec.Efforts) > 0 {
			info.Efforts = slices.Clone(spec.Efforts)
		} else {
			info.Efforts = allEfforts
		}
	} else {
		info.DefaultEffort = ""
		info.Efforts = []string{}
	}

	// Dynamic models_command query first (if configured).
	if len(spec.ModelsCommand) > 0 {
		var bin string
		var args []string
		if strings.HasPrefix(spec.ModelsCommand[0], "-") {
			bin = resolvePluginCommand(spec.Command, s.home)
			args = spec.ModelsCommand
		} else {
			bin = resolvePluginCommand(spec.ModelsCommand[0], s.home)
			args = spec.ModelsCommand[1:]
		}
		if bin != "" {
			pctx, cancel := context.WithTimeout(ctx, pluginModelsProbeTTL)
			cmd := exec.CommandContext(pctx, bin, args...)
			if d := darwinSafeSubprocessDir(""); d != "" {
				cmd.Dir = d
			}
			cmd.Env = mergePluginEnv(sanitizePluginBaseEnv(os.Environ()), spec.Env)
			out, err := cmd.Output()
			cancel()
			if err == nil {
				models, def, effs, defEff, dynWin := parsePluginModelsJSON(out)
				if len(models) > 0 {
					if !spec.supportsEffort() {
						for i := range models {
							models[i].Efforts = nil
						}
					}
					info.Models = models
				}
				if info.Default == "" && def != "" {
					info.Default = def
				}
				if spec.supportsEffort() {
					if len(spec.Efforts) == 0 && len(effs) > 0 {
						info.Efforts = effs
					}
					if info.DefaultEffort == "" && defEff != "" {
						info.DefaultEffort = defEff
					}
				} else {
					info.Efforts = []string{}
					info.DefaultEffort = ""
				}
				mergedWin := dynWin.mergeFallback(sanitizeContextWindowSpec(info.ContextWindow, info.AutoCompactWindow))
				info.ContextWindow = mergedWin.ContextWindow
				info.AutoCompactWindow = mergedWin.AutoCompactWindow
			}
		}
	}

	// Fall back to static models from the manifest when dynamic probe wasn't set or returned empty.
	if len(info.Models) == 0 && len(spec.Models) > 0 {
		info.Models = make([]ModelOpt, 0, len(spec.Models))
		for _, m := range spec.Models {
			mw := sanitizeContextWindowSpec(m.ContextWindow, m.AutoCompactWindow)
			opt := ModelOpt{
				ID:                m.ID,
				Label:             m.Label,
				Note:              m.Note,
				ContextWindow:     mw.ContextWindow,
				AutoCompactWindow: mw.AutoCompactWindow,
			}
			if spec.supportsEffort() && m.Efforts != nil {
				opt.Efforts = slices.Clone(m.Efforts)
			}
			info.Models = append(info.Models, opt)
		}
	}
}

// ---------------------------------------------------------------- ACP plugin provider

type pluginProvider struct {
	spec       *AgentPluginSpec
	home       string
	calicoHome string
}

func pluginACPProviderForKind(kind, calicoHome, home string) acpProvider {
	cat := DiscoverAgentPlugins(calicoHome)
	for _, spec := range cat.Plugins {
		if !spec.BuiltinOverride && spec.Protocol == "acp" && spec.ID == kind {
			return &pluginProvider{spec: spec, home: home, calicoHome: calicoHome}
		}
	}
	return nil
}

func (p *pluginProvider) Kind() string        { return p.spec.ID }
func (p *pluginProvider) DisplayName() string { return p.spec.Label }
func (p *pluginProvider) Source() string      { return orStr(p.spec.Source, "calico:"+p.spec.ID) }
func (p *pluginProvider) LogPrefix() string   { return "[" + p.spec.ID + "-bridge]" }
func (p *pluginProvider) BinName() string     { return expandPluginCommandForShell(p.spec.Command, p.home) }
func (p *pluginProvider) BinFlag() string     { return "--" + p.spec.ID + "-bin" }
func (p *pluginProvider) BypassFlag() string  { return "-y" }
func (p *pluginProvider) SupportsEffort() bool {
	return p.spec.supportsEffort()
}
func (p *pluginProvider) PlaceholderToolTitle() string {
	return orStr(p.spec.PlaceholderToolTitle, "Working…")
}

func (p *pluginProvider) effectiveModel(cfg acpBridgeConfig) string {
	if m := strings.TrimSpace(cfg.Model); m != "" {
		return m
	}
	if cfg.Resume == "" {
		return p.spec.DefaultModel
	}
	return ""
}

func (p *pluginProvider) effectiveEffort(cfg acpBridgeConfig) string {
	if !p.spec.supportsEffort() {
		return ""
	}
	if e := strings.TrimSpace(cfg.Effort); e != "" {
		return e
	}
	if cfg.Resume == "" {
		return p.spec.DefaultEffort
	}
	return ""
}

func (p *pluginProvider) RequestedModel(cfg acpBridgeConfig) string {
	if !p.spec.sendConfigSetModel() {
		return ""
	}
	return p.effectiveModel(cfg)
}

func (p *pluginProvider) BuildACPArgs(cfg acpBridgeConfig) []string {
	args := append([]string{}, p.spec.Args...)
	if cfg.Bypass {
		if len(p.spec.BypassArgs) > 0 {
			args = append(args, p.spec.BypassArgs...)
		}
	} else if p.spec.PermissionModeFlag != "" {
		mode := orStr(cfg.PermissionMode, p.spec.DefaultPermMode)
		if mode != "" {
			args = append(args, p.spec.PermissionModeFlag, mode)
		}
	}
	if m := p.effectiveModel(cfg); m != "" && p.spec.ModelFlag != "" {
		args = append(args, p.spec.ModelFlag, m)
	}
	if e := p.effectiveEffort(cfg); e != "" && p.spec.EffortFlag != "" {
		args = append(args, p.spec.EffortFlag, e)
	}
	if cfg.Cwd != "" && p.spec.CwdFlag != "" {
		args = append(args, p.spec.CwdFlag, cfg.Cwd)
	}
	return args
}

func (p *pluginProvider) BuildEnv(base []string, cfg acpBridgeConfig) []string {
	dyn := map[string]string{}
	if p.spec.ModelEnv != "" {
		if m := p.effectiveModel(cfg); m != "" {
			dyn[p.spec.ModelEnv] = m
		}
	}
	if p.spec.EffortEnv != "" {
		if e := p.effectiveEffort(cfg); e != "" {
			dyn[p.spec.EffortEnv] = e
		}
	}
	secEnv := pluginSecretEnvLookup(p.calicoHome, p.spec.ID)
	safeBase := stripCalicoSecretEnv(base)
	if cfg.Bypass && len(p.spec.BypassEnv) > 0 {
		return mergePluginEnv(safeBase, p.spec.Env, p.spec.BypassEnv, secEnv, dyn)
	}
	return mergePluginEnv(safeBase, p.spec.Env, secEnv, dyn)
}

func (p *pluginProvider) FilterStderrLine(line string) (string, bool) {
	for _, pref := range p.spec.StderrIgnorePrefixes {
		if pref != "" && strings.HasPrefix(line, pref) {
			return "", false
		}
	}
	return line, true
}

func (p *pluginProvider) DefaultBannerModel(cfg acpBridgeConfig) string {
	return orStr(cfg.Model, orStr(p.spec.DefaultModel, "default"))
}

func (p *pluginProvider) DefaultBannerEffort(cfg acpBridgeConfig) string {
	if !p.spec.supportsEffort() {
		return ""
	}
	return orStr(cfg.Effort, p.spec.DefaultEffort)
}

func (p *pluginProvider) FormatSessionOpenError(op string, err error) error {
	return fmt.Errorf("acp %s: %w", op, err)
}

// ---------------------------------------------------------------- Fleet & Server integration

func pluginAgentsHeader(plugins []*AgentPluginSpec, home string) string {
	var ids []string
	for _, p := range plugins {
		if p.BuiltinOverride {
			continue
		}
		if resolvePluginCommand(p.Command, home) != "" {
			ids = append(ids, p.ID)
		}
	}
	if len(ids) == 0 {
		return "-"
	}
	return strings.Join(ids, ",")
}

func parsePluginAgentsHeader(v string) []string {
	if v == "" || v == "-" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, raw := range strings.Split(v, ",") {
		id := strings.ToLower(strings.TrimSpace(raw))
		if id == "" || seen[id] || !pluginIDRe.MatchString(id) || pluginReservedID[id] {
			continue
		}
		if _, isBuiltin := kinds[id]; isBuiltin {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func localPluginDirForHome(home string) string {
	if env := strings.TrimSpace(os.Getenv("CALICO_HOME")); env != "" {
		return env
	}
	if home != "" {
		return filepath.Join(home, ".calico")
	}
	return calicoDir()
}

type pluginAgentIDsCacheEntry struct {
	ids        []string
	at         time.Time
	pluginsMod int64
	agentsMod  int64
}

var localPluginIDsCache = struct {
	mu sync.Mutex
	by map[string]pluginAgentIDsCacheEntry
}{by: map[string]pluginAgentIDsCacheEntry{}}

func dirModNano(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.ModTime().UnixNano()
}

func localPluginAgentIDs(calicoHome, home string) []string {
	key := calicoHome + "\x00" + home
	now := time.Now()
	pMod := dirModNano(filepath.Join(calicoHome, "plugins"))
	aMod := dirModNano(filepath.Join(calicoHome, "agents"))

	localPluginIDsCache.mu.Lock()
	if ent, ok := localPluginIDsCache.by[key]; ok &&
		now.Sub(ent.at) < 5*time.Second &&
		ent.pluginsMod == pMod &&
		ent.agentsMod == aMod {
		out := slices.Clone(ent.ids)
		localPluginIDsCache.mu.Unlock()
		return out
	}
	localPluginIDsCache.mu.Unlock()

	cat := DiscoverAgentPlugins(calicoHome)
	var out []string
	for _, p := range cat.Plugins {
		if p.BuiltinOverride {
			continue
		}
		if resolvePluginCommand(p.Command, home) != "" {
			out = append(out, p.ID)
		}
	}
	localPluginIDsCache.mu.Lock()
	localPluginIDsCache.by[key] = pluginAgentIDsCacheEntry{
		ids:        slices.Clone(out),
		at:         now,
		pluginsMod: pMod,
		agentsMod:  aMod,
	}
	localPluginIDsCache.mu.Unlock()
	return out
}

func (s *Server) calicoDataDir() string {
	if s != nil {
		if s.dataDir != "" {
			return s.dataDir
		}
		if dir := s.sup.dataDir(); dir != "" {
			return dir
		}
		if s.home != "" {
			if env := strings.TrimSpace(os.Getenv("CALICO_HOME")); env != "" {
				return env
			}
			return filepath.Join(s.home, ".calico")
		}
	}
	return calicoDir()
}

func (s *Server) localAgentPlugins() AgentPluginCatalog {
	return DiscoverAgentPlugins(s.calicoDataDir())
}

func (s *Server) localStandalonePlugin(id string) *AgentPluginSpec {
	norm := strings.ToLower(strings.TrimSpace(id))
	if _, builtin := kinds[norm]; builtin || norm == "" {
		return nil // a plugin under a built-in's name overrides it; nothing on disk to look for
	}
	for _, p := range s.localAgentPlugins().Plugins {
		if !p.BuiltinOverride && p.ID == norm {
			return p
		}
	}
	return nil
}

func (s *Server) localBuiltinOverridePlugin(canonKind string) *AgentPluginSpec {
	norm := strings.ToLower(strings.TrimSpace(canonKind))
	if canon, ok := kinds[norm]; ok {
		norm = canon
	}
	for _, p := range s.localAgentPlugins().Plugins {
		if p.BuiltinOverride && p.ID == norm && p.Protocol == "tui" {
			return p
		}
	}
	return nil
}

// effectiveEngineOverride returns the active launch command override for a built-in
// canonical kind, checking Settings.EngineOverrides first and falling back to any
// ~/.calico/agents/<kind>.json TUI override file.
func (s *Server) effectiveEngineOverride(canonKind string) (ov EngineLaunchOverride, source string, ok bool) {
	if canon, found := kinds[canonKind]; found {
		canonKind = canon
	}
	if s != nil {
		if ov, found := s.sup.engineOverride(canonKind); found {
			return ov, "settings", true
		}
	}
	if p := s.localBuiltinOverridePlugin(canonKind); p != nil {
		return p.toLaunchOverride(), "file", true
	}
	return EngineLaunchOverride{}, "", false
}

// canonicalAgentKind resolves raw into either a built-in canonical kind or a
// locally registered standalone plugin spec.
func (s *Server) canonicalAgentKind(raw string) (canon string, plugin *AgentPluginSpec, ok bool) {
	q := strings.ToLower(strings.TrimSpace(raw))
	if k, found := kinds[q]; found {
		return k, nil, true
	}
	if p := s.localStandalonePlugin(q); p != nil {
		return p.ID, p, true
	}
	return "", nil, false
}

// routerDeclaredCacheTTL resolves an optional prompt-cache TTL declared in an
// agent plugin manifest (`agent.cache_ttl`) or built-in engine launch override.
// Returns 0 when no valid positive duration is declared.
func (s *Server) routerDeclaredCacheTTL(routerKind string) time.Duration {
	if s == nil {
		return 0
	}
	canon, spec, ok := s.canonicalAgentKind(routerKind)
	if ok && spec != nil {
		if d, err := parseOptionalCacheTTL(spec.CacheTTL); err == nil && d > 0 {
			return d
		}
	}
	lookup := canon
	if lookup == "" {
		lookup = strings.ToLower(strings.TrimSpace(routerKind))
	}
	if lookup != "" {
		if ov, _, hasOv := s.effectiveEngineOverride(lookup); hasOv {
			if d, err := parseOptionalCacheTTL(ov.CacheTTL); err == nil && d > 0 {
				return d
			}
		}
	}
	return 0
}

func (s *Server) isLocalACPPlugin(kind string) bool {
	p := s.localStandalonePlugin(kind)
	return p != nil && p.Protocol == "acp"
}

func (s *Server) pluginView(spec *AgentPluginSpec) AgentPluginView {
	resolved := resolvePluginCommand(spec.Command, s.home)
	var envKeys []string
	if len(spec.Env) > 0 {
		envKeys = make([]string, 0, len(spec.Env))
		for k := range spec.Env {
			envKeys = append(envKeys, k)
		}
		sort.Strings(envKeys)
	}
	supportsEffort := spec.supportsEffort()
	return AgentPluginView{
		ID:                spec.ID,
		Label:             spec.Label,
		Subtitle:          spec.Subtitle,
		Description:       spec.Description,
		Icon:              spec.Icon,
		Protocol:          spec.Protocol,
		Command:           spec.Command,
		ResolvedBin:       resolved,
		Installed:         resolved != "",
		BuiltinOverride:   spec.BuiltinOverride,
		DetectAs:          spec.DetectAs,
		QuotaKind:         spec.QuotaKind,
		ContextWindow:     spec.ContextWindow,
		AutoCompactWindow: spec.AutoCompactWindow,
		CacheTTL:          spec.CacheTTL,
		DefaultModel:      spec.DefaultModel,
		DefaultEffort:     spec.DefaultEffort,
		Efforts:           slices.Clone(spec.Efforts),
		SupportsEffort:    &supportsEffort,
		HasDynamicModels:  len(spec.ModelsCommand) > 0,
		ModelCount:        len(spec.Models),
		EnvKeys:           envKeys,
		SourceFile:        spec.SourceFile,
	}
}

// listAgentPlugins serves GET /api/agent-plugins (for the local machine or, via
// routed(), forwarded over yamux to a remote node).
func (s *Server) listAgentPlugins(w http.ResponseWriter, r *http.Request) {
	cat := s.localAgentPlugins()
	views := make([]AgentPluginView, 0, len(cat.Plugins))
	for _, p := range cat.Plugins {
		views = append(views, s.pluginView(p))
	}
	errs := cat.Errors
	if errs == nil {
		errs = []AgentPluginError{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dir":     s.tilde(filepath.Join(s.calicoDataDir(), "agents")),
		"plugins": views,
		"errors":  errs,
	})
}

// remoteAgentPlugins fetches a connected remote node's live plugin catalog over
// its yamux HTTP tunnel.
func (s *Server) remoteAgentPlugins(ctx context.Context, machine string) ([]AgentPluginView, error) {
	if s == nil || s.herdr == nil || machine == "" {
		return nil, nil
	}
	client, err := s.herdr.Client(machine)
	if err != nil {
		return nil, err
	}
	qctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(qctx, http.MethodGet, "http://node/api/agent-plugins", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("remote /api/agent-plugins returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Plugins []AgentPluginView `json:"plugins"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&payload); err != nil {
		return nil, err
	}
	return payload.Plugins, nil
}

// launchRemoteNodeAgent calls POST /api/agents on a remote node via yamux so a
// remote TUI plugin executes with that node's local ~/.calico/agents/*.json env.
func (s *Server) launchRemoteNodeAgent(ctx context.Context, machine, kind, name, cwd, label string, args []string, model, effort string, bypass bool) (paneID, wsID string, err error) {
	paneID, wsID, _, err = s.launchOnNode(ctx, machine, nodeLaunch{Kind: kind, Name: name, Cwd: cwd, Label: label, Args: args, Model: model, Effort: effort, Bypass: bypass})
	return paneID, wsID, err
}

// nodeLaunch is the body of a node's POST /api/agents (launchAgent).
type nodeLaunch struct {
	Kind       string   `json:"kind"`
	Name       string   `json:"name"`
	Cwd        string   `json:"cwd"`
	Label      string   `json:"label"`
	Args       []string `json:"args"`
	Model      string   `json:"model"`
	Effort     string   `json:"effort"`
	Prompt     string   `json:"prompt,omitempty"`
	Bypass     bool     `json:"bypass,omitempty"`     // a plugin's bypass flags and env (older nodes: left out)
	Permission string   `json:"permission,omitempty"` // only to a node with Machine.LaunchPerm
	Scratch    bool     `json:"scratch,omitempty"`    // no Cwd: the node makes a new folder of its own (older nodes: home)
	NoMemory   bool     `json:"no_memory,omitempty"`  // withoutAutoMemory, set by launchOnNode (older nodes: left on)
}

// launchOnNode is launchRemoteNodeAgent with l's first task: sent says the
// node typed it in. A 202 (a dialog, or the task not in) is an
// "agent_not_ready" error carrying the node's warning, with the pane.
func (s *Server) launchOnNode(ctx context.Context, machine string, l nodeLaunch) (paneID, wsID string, sent bool, err error) {
	kind := l.Kind
	l.NoMemory = ctx.Value(noAutoMemoryKey{}) != nil
	client, err := s.herdr.Client(machine)
	if err != nil {
		return "", "", false, err
	}
	payload, err := json.Marshal(l)
	if err != nil {
		return "", "", false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://node/api/agents", bytes.NewReader(payload))
	if err != nil {
		return "", "", false, err
	}
	req.Header.Set("Content-Type", "application/json")
	opSending(ctx)
	resp, err := client.Do(req)
	if err != nil {
		return "", "", false, err
	}
	defer resp.Body.Close()
	var out struct {
		PaneID      string `json:"pane_id"`
		WorkspaceID string `json:"workspace_id"`
		Warning     string `json:"warning"`
		Error       string `json:"error"`
		Sent        *bool  `json:"sent"` // older nodes: a 200 with a task means it went in
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return "", "", false, fmt.Errorf("remote launch HTTP %d: %w", resp.StatusCode, err)
	}
	// The node checks the request again (permissions, directory, agent).
	// Its explicit refusal before creating a workspace is safe to edit.
	// Losing the answer, a 5xx or a partial send proves no such thing.
	if resp.StatusCode >= 400 && resp.StatusCode < 500 && out.Error != "" && out.PaneID == "" && out.WorkspaceID == "" && (out.Sent == nil || !*out.Sent) {
		opProved(ctx, "")
	}
	paneID = join(out.PaneID, machine)
	wsID = join(out.WorkspaceID, machine)
	if paneID != "" && l.Name != "" && s.herdr != nil && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusAccepted) {
		s.herdr.Remember(paneID, l.Name)
	}
	if paneID != "" || wsID != "" {
		notifyWorkspaceCreated(ctx, paneID, wsID)
	}
	sent = strings.TrimSpace(l.Prompt) != "" && resp.StatusCode == http.StatusOK
	if out.Sent != nil {
		sent = *out.Sent
	}
	if resp.StatusCode == http.StatusAccepted {
		return paneID, wsID, sent, &HerdrError{Code: "agent_not_ready", Message: orStr(out.Warning, kind+" blocked on startup")}
	}
	if resp.StatusCode != http.StatusOK {
		return paneID, wsID, false, errors.New(orStr(out.Error, fmt.Sprintf("remote launch HTTP %d", resp.StatusCode)))
	}
	return paneID, wsID, sent, nil
}

// modelArgsForPlugin synthesizes Calico-internal launch args for a standalone plugin.
// For ACP plugins, these go to `calico _bridge <id>` (`--model`, `--effort`), which
// pluginProvider translates into the child binary's flags/env. For TUI plugins,
// these use the plugin's own model_flag / effort_flag directly.
func modelArgsForPlugin(spec *AgentPluginSpec, model, effort string) []string {
	if spec == nil {
		return nil
	}
	var out []string
	if spec.Protocol == "acp" {
		if m := strings.TrimSpace(model); m != "" {
			out = append(out, "--model", m)
		}
		if spec.supportsEffort() {
			if e := strings.TrimSpace(effort); e != "" {
				out = append(out, "--effort", e)
			}
		}
		return out
	}
	// TUI standalone plugin
	m := strings.TrimSpace(model)
	if m == "" {
		m = spec.DefaultModel
	}
	if m != "" && spec.ModelFlag != "" {
		out = append(out, spec.ModelFlag, m)
	}
	if spec.supportsEffort() {
		e := strings.TrimSpace(effort)
		if e == "" {
			e = spec.DefaultEffort
		}
		if e != "" && spec.EffortFlag != "" {
			out = append(out, spec.EffortFlag, e)
		}
	}
	return out
}

func bypassArgsForPlugin(spec *AgentPluginSpec) []string {
	if spec == nil {
		return nil
	}
	if spec.Protocol == "acp" {
		return []string{"-y"}
	}
	return slices.Clone(spec.BypassArgs)
}

func withBypassPlugin(args []string, spec *AgentPluginSpec, ask bool) []string {
	if ask || spec == nil {
		return args
	}
	for _, f := range bypassArgsForPlugin(spec) {
		if !contains(args, f) {
			args = append(args, f)
		}
	}
	return args
}

// applyTUIPluginEnv injects model_env / effort_env / bypass_env into a TUI
// plugin's launch override for one concrete launch.
func applyTUIPluginEnv(ov EngineLaunchOverride, spec *AgentPluginSpec, model, effort string, bypass bool) EngineLaunchOverride {
	if spec == nil {
		return ov
	}
	env := cloneStringMap(ov.Env)
	ensure := func() {
		if env == nil {
			env = map[string]string{}
		}
	}
	if bypass && len(spec.BypassEnv) > 0 {
		ensure()
		for k, v := range spec.BypassEnv {
			env[k] = v
		}
	}
	if spec.ModelEnv != "" {
		m := strings.TrimSpace(model)
		if m == "" {
			m = spec.DefaultModel
		}
		if m != "" {
			ensure()
			env[spec.ModelEnv] = m
		}
	}
	if spec.EffortEnv != "" && spec.supportsEffort() {
		e := strings.TrimSpace(effort)
		if e == "" {
			e = spec.DefaultEffort
		}
		if e != "" {
			ensure()
			env[spec.EffortEnv] = e
		}
	}
	ov.Env = env
	return ov
}

// isCustomCommandFatalLine catches immediate shell/exec failures when launching
// a custom TUI command or wrapper, without misclassifying interactive login prompts.
func isCustomCommandFatalLine(screen string) string {
	for _, l := range strings.Split(screen, "\n") {
		t := strings.TrimSpace(l)
		low := strings.ToLower(t)
		if strings.Contains(low, "command not found") ||
			strings.Contains(low, "no such file or directory") ||
			strings.Contains(low, "permission denied") ||
			strings.Contains(low, "exec format error") ||
			strings.Contains(low, "not found") && (strings.Contains(low, "sh:") || strings.Contains(low, "zsh:") || strings.Contains(low, "bash:")) {
			return t
		}
	}
	return ""
}

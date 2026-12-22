package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ---------------------------------------------------------------- Action (start / stop / restart / check)

func (m *LocalPluginManager) Action(ctx context.Context, id, action string) (LocalPluginView, string, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	if action != "start" && action != "stop" && action != "restart" && action != "check" && action != "enable" && action != "disable" {
		return LocalPluginView{}, "", &localPluginBadRequestError{fmt.Sprintf("unsupported action %q", action)}
	}
	it, err := m.findByID(id)
	if err != nil {
		return LocalPluginView{}, "", err
	}
	lk := m.lockFor(it.id)
	lk.Lock()
	defer lk.Unlock()

	if it.readOnly && action != "check" {
		return LocalPluginView{}, "", &localPluginConflictError{fmt.Sprintf("plugin %q is a read-only projection of %s; only check is supported", it.id, it.legacySource)}
	}
	if it.permError != "" {
		return LocalPluginView{}, "", &localPluginBadRequestError{it.permError}
	}

	_, startCmd, stopCmd, restartCmd, _ := m.effectiveCommands(&it.manifest)
	var outLines []string

	runStep := func(argv []string) error {
		stdout, stderr, _, rerr := m.runPluginCmd(ctx, it, argv, localPluginActionTimeout, nil)
		if s := firstRedactedLine(m.secrets, stdout, 160); s != "" {
			outLines = append(outLines, s)
		}
		if rerr != nil {
			errTxt := firstRedactedLine(m.secrets, stderr, 180)
			if errTxt == "" {
				errTxt = redactPluginText(m.secrets, rerr.Error())
			}
			return errors.New(errTxt)
		}
		return nil
	}

	switch action {
	case "start":
		if len(startCmd) > 0 {
			if err := runStep(startCmd); err != nil {
				return LocalPluginView{}, strings.Join(outLines, "\n"), err
			}
		} else if it.manifest.Kind == "service" {
			return LocalPluginView{}, "", &localPluginBadRequestError{"plugin does not declare start_cmd"}
		}
		if !it.readOnly {
			it.meta.Disabled = false
			_ = writeLocalPluginMeta(it.resolvedDir, it.meta)
			m.syncProviderRegistration(it)
		}

	case "stop":
		if len(stopCmd) > 0 {
			if err := runStep(stopCmd); err != nil {
				return LocalPluginView{}, strings.Join(outLines, "\n"), err
			}
		} else if it.manifest.Kind == "service" {
			return LocalPluginView{}, "", &localPluginBadRequestError{"plugin does not declare stop_cmd"}
		}
		if !it.readOnly {
			it.meta.Disabled = true
			_ = writeLocalPluginMeta(it.resolvedDir, it.meta)
			m.syncProviderRegistration(it)
		}

	case "restart":
		if len(restartCmd) > 0 {
			if err := runStep(restartCmd); err != nil {
				return LocalPluginView{}, strings.Join(outLines, "\n"), err
			}
		} else if len(stopCmd) > 0 && len(startCmd) > 0 {
			if err := runStep(stopCmd); err != nil {
				return LocalPluginView{}, strings.Join(outLines, "\n"), err
			}
			if err := runStep(startCmd); err != nil {
				return LocalPluginView{}, strings.Join(outLines, "\n"), err
			}
		} else if it.manifest.Kind == "service" {
			return LocalPluginView{}, "", &localPluginBadRequestError{"plugin does not declare restart_cmd or stop_cmd+start_cmd"}
		} else if !it.readOnly {
			it.meta.Disabled = false
			_ = writeLocalPluginMeta(it.resolvedDir, it.meta)
			m.syncProviderRegistration(it)
		}

	case "enable":
		if len(startCmd) > 0 {
			if err := runStep(startCmd); err != nil {
				return LocalPluginView{}, strings.Join(outLines, "\n"), err
			}
		}
		if !it.readOnly {
			it.meta.Disabled = false
			_ = writeLocalPluginMeta(it.resolvedDir, it.meta)
			m.syncProviderRegistration(it)
		}

	case "disable":
		if len(stopCmd) > 0 {
			if err := runStep(stopCmd); err != nil {
				return LocalPluginView{}, strings.Join(outLines, "\n"), err
			}
		}
		if !it.readOnly {
			it.meta.Disabled = true
			_ = writeLocalPluginMeta(it.resolvedDir, it.meta)
			m.syncProviderRegistration(it)
		}

	case "check":
		// Just force a fresh status probe below.
	}

	m.invalidateCache(it.id)
	probe := m.probeOne(ctx, it, true)
	view := m.buildView(it, probe)
	m.refreshSummaryAsync(ctx)
	return view, redactPluginText(m.secrets, strings.Join(outLines, "\n")), nil
}

// ValidateDefaultWebPlugin checks that id refers to an installed, writable,
// permission-safe plugin exposing a loopback web UI (via static web_url or
// dynamic status_cmd web_url). Running service plugins that do not expose a
// loopback web_url are rejected.
func (m *LocalPluginManager) ValidateDefaultWebPlugin(id string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	if err := validateLocalPluginID(id); err != nil {
		return &localPluginBadRequestError{"invalid default_web_plugin: " + err.Error()}
	}
	it, err := m.findByID(id)
	if err != nil {
		return &localPluginBadRequestError{fmt.Sprintf("default_web_plugin %q is not installed", id)}
	}
	if it.readOnly {
		return &localPluginBadRequestError{fmt.Sprintf("default_web_plugin %q cannot be a read-only plugin", id)}
	}
	if it.permError != "" {
		return &localPluginBadRequestError{fmt.Sprintf("default_web_plugin %q has unsafe manifest permissions", id)}
	}
	statusCmd, _, _, _, _ := m.effectiveCommands(&it.manifest)
	if it.manifest.WebURL != "" {
		if _, ok := parseLoopbackPluginWebURL(it.manifest.WebURL); ok {
			return nil
		}
		if len(statusCmd) == 0 {
			return &localPluginBadRequestError{fmt.Sprintf("default_web_plugin %q must expose a loopback web_url", id)}
		}
	} else if len(statusCmd) == 0 {
		return &localPluginBadRequestError{fmt.Sprintf("default_web_plugin %q does not expose a web_url", id)}
	}
	probe := m.probeOne(context.Background(), it, false)
	if webURL := m.effectiveWebURL(it, probe); pluginWebProxyURL(it.id, webURL) != "" {
		return nil
	}
	if probe.state == "connected" {
		return &localPluginBadRequestError{fmt.Sprintf("default_web_plugin %q is running without a loopback web_url", id)}
	}
	if it.manifest.WebURL != "" {
		return &localPluginBadRequestError{fmt.Sprintf("default_web_plugin %q must expose a loopback web_url", id)}
	}
	return nil
}

// SetAutoStart toggles opt-in Hub-startup auto-start for a local service plugin.
func (m *LocalPluginManager) SetAutoStart(ctx context.Context, id string, enabled bool) (LocalPluginView, error) {
	it, err := m.findByID(id)
	if err != nil {
		return LocalPluginView{}, err
	}
	lk := m.lockFor(it.id)
	lk.Lock()
	defer lk.Unlock()

	if it.readOnly {
		return LocalPluginView{}, &localPluginConflictError{fmt.Sprintf("plugin %q is a read-only projection; auto_start is not supported", it.id)}
	}
	if it.permError != "" {
		return LocalPluginView{}, &localPluginBadRequestError{it.permError}
	}
	if it.manifest.Kind != "service" {
		return LocalPluginView{}, &localPluginBadRequestError{fmt.Sprintf("plugin %q is kind %q; auto_start is only supported for service plugins", it.id, it.manifest.Kind)}
	}
	_, startCmd, _, _, _ := m.effectiveCommands(&it.manifest)
	if len(startCmd) == 0 {
		return LocalPluginView{}, &localPluginBadRequestError{fmt.Sprintf("plugin %q does not declare start_cmd", it.id)}
	}
	it.meta.AutoStart = enabled
	if enabled {
		it.meta.Disabled = false
	}
	if err := writeLocalPluginMeta(it.resolvedDir, it.meta); err != nil {
		return LocalPluginView{}, fmt.Errorf("write .meta.json: %w", err)
	}
	m.invalidateCache(it.id)
	probe := m.probeOne(ctx, it, false)
	view := m.buildView(it, probe)
	m.refreshSummaryAsync(ctx)
	return view, nil
}

func (m *LocalPluginManager) refreshSummaryAsync(_ context.Context) {
	m.recomputeSummary(true)
}

func (m *LocalPluginManager) refreshSummaryIfChanged() {
	m.recomputeSummary(false)
}

func (m *LocalPluginManager) recomputeSummary(alwaysNotify bool) {
	// Update cached summary based on current probe cache + discovery without blocking.
	items, errs := m.discover()
	var sum LocalPluginsSummary
	sum.Total = len(items)
	sum.SafeAutoUpdate = m.safeAutoUpdateEnabled()
	m.mu.Lock()
	for _, it := range items {
		if !it.readOnly {
			if upd, ok := m.updateCache[it.id]; ok && cachedUpdateMatchesInstalled(upd, it) && upd.updateAvailable {
				sum.UpdateAvailable++
			}
		}
		if it.permError != "" {
			sum.Error++
			continue
		}
		if p, ok := m.probeCache[it.id]; ok {
			switch p.state {
			case "connected":
				sum.Running++
			case "error":
				sum.Error++
			default:
				sum.Stopped++
			}
		} else {
			sum.Stopped++
		}
	}
	sum.Error += len(errs)
	prev := m.lastSummary
	had := m.hasSummary
	m.lastSummary = sum
	m.hasSummary = true
	m.mu.Unlock()
	if alwaysNotify || !had || prev != sum {
		m.notifyChanged()
	}
}

// ---------------------------------------------------------------- Config read / write

func (m *LocalPluginManager) readJSONMapFile(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func (m *LocalPluginManager) GetConfig(id string) (LocalPluginConfigResponse, error) {
	it, err := m.findByID(id)
	if err != nil {
		return LocalPluginConfigResponse{}, err
	}
	if it.readOnly {
		return LocalPluginConfigResponse{
			Schema:     []LocalPluginField{},
			Values:     map[string]any{},
			SecretSet:  map[string]bool{},
			ConfigPath: it.legacySource,
		}, nil
	}
	cfgPath, err := m.resolveConfigPath(it)
	if err != nil {
		return LocalPluginConfigResponse{}, err
	}
	rawCfg := m.readJSONMapFile(cfgPath)

	var agentEnv map[string]string
	if it.manifest.Kind == "bridge" {
		if spec, err := m.loadAgentSpec(it); err == nil && spec != nil {
			agentEnv = spec.Env
		}
	}

	values := map[string]any{}
	secretSet := map[string]bool{}
	ns := m.secretNamespace(it.id)
	for _, f := range it.manifest.ConfigSchema {
		if f.Type == "secret" {
			secretSet[f.Key] = m.secrets != nil && m.secrets.HasKey(ns, f.Key)
			continue
		}
		if f.Target == "agent_env" {
			if v, ok := agentEnv[f.Key]; ok {
				values[f.Key] = v
			} else if f.Default != nil {
				values[f.Key] = f.Default
			} else {
				values[f.Key] = ""
			}
			continue
		}
		if v, ok := rawCfg[f.Key]; ok {
			values[f.Key] = v
		} else if f.Default != nil {
			values[f.Key] = f.Default
		} else {
			switch f.Type {
			case "boolean":
				values[f.Key] = false
			case "string_list":
				values[f.Key] = []string{}
			default:
				values[f.Key] = ""
			}
		}
	}
	schema := it.manifest.ConfigSchema
	if schema == nil {
		schema = []LocalPluginField{}
	}
	return LocalPluginConfigResponse{
		Schema:     schema,
		Values:     values,
		SecretSet:  secretSet,
		ConfigPath: m.displayPath(cfgPath),
	}, nil
}

func normalizeStringListItem(f LocalPluginField, raw string) (string, error) {
	if f.PreserveTrailingSpace {
		if strings.ContainsAny(raw, "\x00\r\n") {
			return "", fmt.Errorf("field %q contains forbidden control character", f.Key)
		}
		s := strings.TrimLeftFunc(raw, unicode.IsSpace)
		s = strings.TrimRightFunc(s, func(r rune) bool {
			return unicode.IsSpace(r) && r != ' '
		})
		return s, nil
	}
	s := strings.TrimSpace(raw)
	if strings.ContainsAny(s, "\x00\r\n") {
		return "", fmt.Errorf("field %q contains forbidden control character", f.Key)
	}
	return s, nil
}

func coerceSchemaValue(f LocalPluginField, raw any) (any, error) {
	switch f.Type {
	case "boolean":
		b, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("field %q must be boolean", f.Key)
		}
		return b, nil
	case "number":
		var n float64
		switch x := raw.(type) {
		case float64:
			n = x
		case int:
			n = float64(x)
		case string:
			s := strings.TrimSpace(x)
			if s == "" {
				if f.Required {
					return nil, fmt.Errorf("field %q is required", f.Key)
				}
				return f.Default, nil
			}
			parsed, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return nil, fmt.Errorf("field %q must be a number", f.Key)
			}
			n = parsed
		default:
			return nil, fmt.Errorf("field %q must be a number", f.Key)
		}
		if f.Min != nil && n < *f.Min {
			return nil, fmt.Errorf("field %q must be >= %v", f.Key, *f.Min)
		}
		if f.Max != nil && n > *f.Max {
			return nil, fmt.Errorf("field %q must be <= %v", f.Key, *f.Max)
		}
		return n, nil
	case "select":
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("field %q must be a string", f.Key)
		}
		s = strings.TrimSpace(s)
		if s == "" && !f.Required {
			return "", nil
		}
		for _, opt := range f.Options {
			if opt.Value == s {
				return s, nil
			}
		}
		return nil, fmt.Errorf("field %q has invalid option %q", f.Key, s)
	case "string_list":
		var out []string
		addItem := func(rawItem string) error {
			s, err := normalizeStringListItem(f, rawItem)
			if err != nil {
				return err
			}
			if s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
			return nil
		}
		switch x := raw.(type) {
		case []any:
			for _, elem := range x {
				s, ok := elem.(string)
				if !ok {
					return nil, fmt.Errorf("field %q items must be strings", f.Key)
				}
				if err := addItem(s); err != nil {
					return nil, err
				}
			}
		case []string:
			for _, s := range x {
				if err := addItem(s); err != nil {
					return nil, err
				}
			}
		case string:
			if strings.ContainsRune(x, '\x00') {
				return nil, fmt.Errorf("field %q contains forbidden control character", f.Key)
			}
			normalized := strings.ReplaceAll(x, "\r\n", "\n")
			if strings.ContainsRune(normalized, '\r') {
				return nil, fmt.Errorf("field %q contains forbidden control character", f.Key)
			}
			for _, part := range strings.FieldsFunc(normalized, func(r rune) bool {
				return r == '\n' || r == ','
			}) {
				if err := addItem(part); err != nil {
					return nil, err
				}
			}
		case nil:
			out = []string{}
		default:
			return nil, fmt.Errorf("field %q must be a list of strings", f.Key)
		}
		if f.Required && len(out) == 0 {
			return nil, fmt.Errorf("field %q requires at least one item", f.Key)
		}
		if out == nil {
			out = []string{}
		}
		return out, nil
	default: // "string"
		s, ok := raw.(string)
		if !ok {
			if raw == nil {
				s = ""
			} else {
				return nil, fmt.Errorf("field %q must be a string", f.Key)
			}
		}
		s = strings.TrimSpace(s)
		if strings.ContainsAny(s, "\x00\r\n") {
			return nil, fmt.Errorf("field %q must be single-line without NUL bytes", f.Key)
		}
		if f.Required && s == "" {
			return nil, fmt.Errorf("field %q is required", f.Key)
		}
		return s, nil
	}
}

func (m *LocalPluginManager) SaveConfig(ctx context.Context, id string, req LocalPluginConfigSaveRequest) (LocalPluginConfigResponse, *LocalPluginView, error) {
	it, err := m.findByID(id)
	if err != nil {
		return LocalPluginConfigResponse{}, nil, err
	}
	if it.readOnly {
		return LocalPluginConfigResponse{}, nil, &localPluginConflictError{fmt.Sprintf("plugin %q is a read-only projection of %s", it.id, it.legacySource)}
	}
	lk := m.lockFor(it.id)
	lk.Lock()
	defer lk.Unlock()

	cfgPath, err := m.resolveConfigPath(it)
	if err != nil {
		return LocalPluginConfigResponse{}, nil, err
	}

	schemaByKey := map[string]LocalPluginField{}
	for _, f := range it.manifest.ConfigSchema {
		schemaByKey[f.Key] = f
	}

	configUpdates := map[string]any{}
	agentEnvUpdates := map[string]string{}
	secretUpdates := map[string]string{}
	var secretClears []string

	// Validate non-secret values against config_schema.
	for k, rawVal := range req.Values {
		f, ok := schemaByKey[k]
		if !ok {
			return LocalPluginConfigResponse{}, nil, &localPluginBadRequestError{fmt.Sprintf("unknown config field %q", k)}
		}
		if f.Type == "secret" {
			return LocalPluginConfigResponse{}, nil, &localPluginBadRequestError{fmt.Sprintf("secret field %q must be passed in secrets, not values", k)}
		}
		val, err := coerceSchemaValue(f, rawVal)
		if err != nil {
			return LocalPluginConfigResponse{}, nil, &localPluginBadRequestError{err.Error()}
		}
		if f.Target == "agent_env" {
			agentEnvUpdates[k] = fmt.Sprint(val)
		} else {
			configUpdates[k] = val
		}
	}

	// Validate required non-secret fields if not present in existing file either.
	existingCfg := m.readJSONMapFile(cfgPath)
	for _, f := range it.manifest.ConfigSchema {
		if f.Type == "secret" || !f.Required {
			continue
		}
		if _, sent := req.Values[f.Key]; sent {
			continue
		}
		if f.Target == "config" {
			if v, ok := existingCfg[f.Key]; !ok || v == nil || v == "" {
				return LocalPluginConfigResponse{}, nil, &localPluginBadRequestError{fmt.Sprintf("field %q is required", f.Key)}
			}
		}
	}

	// Validate secrets & clear_secrets (secrets ONLY touch SecretStore, never config.json/agent.json).
	for _, k := range req.ClearSecrets {
		f, ok := schemaByKey[k]
		if !ok || f.Type != "secret" {
			return LocalPluginConfigResponse{}, nil, &localPluginBadRequestError{fmt.Sprintf("invalid secret key %q in clear_secrets", k)}
		}
		secretClears = append(secretClears, k)
	}
	for k, v := range req.Secrets {
		f, ok := schemaByKey[k]
		if !ok || f.Type != "secret" {
			return LocalPluginConfigResponse{}, nil, &localPluginBadRequestError{fmt.Sprintf("invalid secret key %q", k)}
		}
		if strings.ContainsAny(v, "\x00\r\n") {
			return LocalPluginConfigResponse{}, nil, &localPluginBadRequestError{fmt.Sprintf("secret %q contains forbidden control character", k)}
		}
		if strings.TrimSpace(v) != "" {
			secretUpdates[k] = strings.TrimSpace(v)
		}
	}

	// 1) Persist secrets to 0600 secrets.json.
	ns := m.secretNamespace(it.id)
	if len(secretClears) > 0 && m.secrets != nil {
		if err := m.secrets.DeleteKeys(ns, secretClears...); err != nil {
			return LocalPluginConfigResponse{}, nil, fmt.Errorf("clear secrets: %w", err)
		}
	}
	if len(secretUpdates) > 0 && m.secrets != nil {
		if err := m.secrets.Update(ns, secretUpdates); err != nil {
			return LocalPluginConfigResponse{}, nil, fmt.Errorf("save secrets: %w", err)
		}
	}

	// 2) Atomically write non-secret config.json (0600), scrubbing any secret keys defensively.
	if len(configUpdates) > 0 {
		for k, v := range configUpdates {
			existingCfg[k] = v
		}
		for _, f := range it.manifest.ConfigSchema {
			if f.Type == "secret" {
				delete(existingCfg, f.Key)
			}
		}
		b, err := json.MarshalIndent(existingCfg, "", "  ")
		if err != nil {
			return LocalPluginConfigResponse{}, nil, err
		}
		b = append(b, '\n')
		if err := writeFileAtomic0600(cfgPath, b); err != nil {
			return LocalPluginConfigResponse{}, nil, fmt.Errorf("write config: %w", err)
		}
	}

	// 3) Atomically update non-secret agent.json env for target == "agent_env".
	if len(agentEnvUpdates) > 0 {
		if err := m.updatePluginAgentEnv(it, agentEnvUpdates); err != nil {
			return LocalPluginConfigResponse{}, nil, err
		}
	}

	// 4) Optional restart for running services.
	var updatedView *LocalPluginView
	if req.ApplyRestart && it.manifest.Kind == "service" {
		_, startCmd, stopCmd, restartCmd, _ := m.effectiveCommands(&it.manifest)
		if len(restartCmd) > 0 {
			_, _, _, _ = m.runPluginCmd(ctx, it, restartCmd, localPluginActionTimeout, nil)
		} else if len(stopCmd) > 0 && len(startCmd) > 0 {
			_, _, _, _ = m.runPluginCmd(ctx, it, stopCmd, localPluginActionTimeout, nil)
			_, _, _, _ = m.runPluginCmd(ctx, it, startCmd, localPluginActionTimeout, nil)
		}
	}
	if it.manifest.Kind == "provider" {
		m.syncProviderRegistration(it)
	}
	m.invalidateCache(it.id)
	probe := m.probeOne(ctx, it, true)
	v := m.buildView(it, probe)
	updatedView = &v
	m.refreshSummaryAsync(ctx)

	cfgResp, err := m.GetConfig(it.id)
	if err != nil {
		return LocalPluginConfigResponse{}, updatedView, err
	}
	return cfgResp, updatedView, nil
}

func (m *LocalPluginManager) updatePluginAgentEnv(it *discoveredLocalPlugin, updates map[string]string) error {
	if it.manifest.AgentFile == "" {
		return &localPluginBadRequestError{"agent_env target requires agent_file in plugin.json"}
	}
	agentPath, err := m.resolveSubSpecPath(it.manifest.AgentFile, it.resolvedDir)
	if err != nil {
		return &localPluginBadRequestError{err.Error()}
	}
	raw, err := os.ReadFile(agentPath)
	if err != nil {
		return fmt.Errorf("read agent_file: %w", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return fmt.Errorf("parse agent_file: %w", err)
	}
	envMap, _ := doc["env"].(map[string]any)
	if envMap == nil {
		envMap = map[string]any{}
	}
	for k, v := range updates {
		if !pluginEnvKeyRe.MatchString(k) {
			return &localPluginBadRequestError{fmt.Sprintf("invalid env key %q", k)}
		}
		if strings.TrimSpace(v) == "" {
			delete(envMap, k)
		} else {
			envMap[k] = v
		}
	}
	// Never keep secret fields inside agent.json.
	for _, f := range it.manifest.ConfigSchema {
		if f.Type == "secret" {
			delete(envMap, f.Key)
			if f.Env != "" {
				delete(envMap, f.Env)
			}
		}
	}
	doc["env"] = envMap
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic0600(agentPath, b)
}

// ---------------------------------------------------------------- Logs

func (m *LocalPluginManager) GetLogs(ctx context.Context, id string, reqLines int) (LocalPluginLogsResponse, error) {
	it, err := m.findByID(id)
	if err != nil {
		return LocalPluginLogsResponse{}, err
	}
	_, _, _, _, logsSpec := m.effectiveCommands(&it.manifest)
	if it.readOnly || logsSpec == nil {
		return LocalPluginLogsResponse{}, &localPluginBadRequestError{"plugin does not declare a logs source"}
	}
	lines := reqLines
	if lines <= 0 {
		lines = clampLogLines(logsSpec.TailLines)
	} else {
		lines = clampLogLines(lines)
	}

	cfgPath, err := m.resolveConfigPath(it)
	if err != nil {
		return LocalPluginLogsResponse{}, err
	}

	var rawBytes []byte
	var truncated bool
	var source string

	switch logsSpec.Type {
	case "file":
		logPath, err := m.resolveLogFilePath(logsSpec.Path, it, cfgPath)
		if err != nil {
			return LocalPluginLogsResponse{}, err
		}
		source = m.displayPath(logPath)
		data, trunc, rerr := readTailBytes(logPath, localPluginMaxLogBytes)
		if rerr != nil {
			if os.IsNotExist(rerr) {
				return LocalPluginLogsResponse{
					Lines:     []string{},
					Source:    source,
					Truncated: false,
					UpdatedAt: time.Now().UTC().Format(time.RFC3339),
				}, nil
			}
			return LocalPluginLogsResponse{}, fmt.Errorf("read log file: %w", rerr)
		}
		rawBytes = data
		truncated = trunc

	case "cmd":
		source = strings.Join(logsSpec.Cmd, " ")
		stdout, stderr, _, rerr := m.runPluginCmd(ctx, it, logsSpec.Cmd, localPluginLogsTimeout, map[string]string{
			"{{lines}}": strconv.Itoa(lines),
		})
		if rerr != nil && len(stdout) == 0 {
			errTxt := firstRedactedLine(m.secrets, stderr, 200)
			if errTxt == "" {
				errTxt = redactPluginText(m.secrets, rerr.Error())
			}
			return LocalPluginLogsResponse{}, errors.New(errTxt)
		}
		if len(stdout) > localPluginMaxLogBytes {
			rawBytes = stdout[len(stdout)-localPluginMaxLogBytes:]
			truncated = true
		} else {
			rawBytes = stdout
		}
	default:
		return LocalPluginLogsResponse{}, &localPluginBadRequestError{"unsupported logs type"}
	}

	redacted := redactPluginText(m.secrets, string(rawBytes))
	redacted = strings.ReplaceAll(redacted, "\r\n", "\n")
	allLines := strings.Split(strings.TrimRight(redacted, "\n"), "\n")
	if len(allLines) == 1 && allLines[0] == "" {
		allLines = []string{}
	}
	if len(allLines) > lines {
		allLines = allLines[len(allLines)-lines:]
		truncated = true
	}
	return LocalPluginLogsResponse{
		Lines:     allLines,
		Source:    source,
		Truncated: truncated,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func readTailBytes(path string, maxBytes int64) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !fi.Mode().IsRegular() {
		return nil, false, errors.New("log path is not a regular file")
	}
	size := fi.Size()
	if size == 0 {
		return nil, false, nil
	}
	truncated := false
	start := int64(0)
	if size > maxBytes {
		start = size - maxBytes
		truncated = true
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, false, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil, false, err
	}
	// If we started mid-line, drop the partial first line for readability.
	if truncated {
		if idx := bytes.IndexByte(data, '\n'); idx >= 0 && idx+1 < len(data) {
			data = data[idx+1:]
		}
	}
	return data, truncated, nil
}

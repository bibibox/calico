package calico

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ---------------------------------------------------------------- Redaction & validation

// redactPluginText scrubs both registered secrets from SecretStore and generic
// bearer tokens / key=value secrets / PEM private keys before text leaves Hub.
func redactPluginText(secrets *SecretStore, text string) string {
	if text == "" {
		return ""
	}
	out := text
	if secrets != nil {
		out = secrets.Redact(out)
	}
	out = redactPEMRe.ReplaceAllString(out, "[REDACTED_PRIVATE_KEY]")
	out = redactBearerRe.ReplaceAllString(out, "${1}[REDACTED]")
	out = redactKVSecRe.ReplaceAllString(out, "${1}[REDACTED]${3}")
	out = redactPrefixRe.ReplaceAllString(out, "[REDACTED]")
	return out
}

func validateLocalPluginID(id string) error {
	if id == "" {
		return &localPluginBadRequestError{"plugin id is required"}
	}
	if !localPluginIDRe.MatchString(id) {
		return &localPluginBadRequestError{fmt.Sprintf("invalid plugin id %q (must match ^[a-z0-9][a-z0-9_-]{0,31}$)", id)}
	}
	if localPluginReserved[id] {
		return &localPluginBadRequestError{fmt.Sprintf("plugin id %q is reserved", id)}
	}
	return nil
}

func defaultIconForKind(kind string) string {
	switch kind {
	case "provider":
		return "git"
	case "bridge":
		return "cpu"
	default:
		return "plug"
	}
}

func validateCmdArgv(field string, argv []string) error {
	if len(argv) == 0 {
		return nil
	}
	if len(argv) > localPluginMaxCmdArgs {
		return fmt.Errorf("%s has too many arguments (max %d)", field, localPluginMaxCmdArgs)
	}
	if strings.TrimSpace(argv[0]) == "" {
		return fmt.Errorf("%s[0] executable cannot be empty", field)
	}
	for i, arg := range argv {
		if len(arg) > localPluginMaxCmdArgLen {
			return fmt.Errorf("%s[%d] exceeds max length %d", field, i, localPluginMaxCmdArgLen)
		}
		if strings.ContainsAny(arg, "\x00\r\n") {
			return fmt.Errorf("%s[%d] contains forbidden control character", field, i)
		}
	}
	// Reject shell metacharacters or unknown variable expansions in argv[0].
	exe := strings.TrimSpace(argv[0])
	stripped := exe
	for _, ph := range []string{"${PLUGIN_DIR}", "${CONFIG_FILE}", "${CALICO_DIR}", "${UID}"} {
		stripped = strings.ReplaceAll(stripped, ph, "")
	}
	if strings.ContainsAny(stripped, " \t;&|`$<>()*?[]{}!\"'\\") {
		return fmt.Errorf("%s[0] %q contains forbidden shell characters (use argv array, no shell string)", field, exe)
	}
	return nil
}

func hasPathTraversalSegment(raw string) bool {
	if raw == "" {
		return false
	}
	if strings.ContainsAny(raw, "\x00\r\n") {
		return true
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == '/' || r == '\\' })
	for _, p := range parts {
		if p == ".." {
			return true
		}
	}
	return false
}

func validatePluginBinName(field, raw string) (string, error) {
	b := strings.TrimSpace(raw)
	if b == "" {
		return "", fmt.Errorf("%s: binary name cannot be empty", field)
	}
	if len(b) > 256 {
		return "", fmt.Errorf("%s: binary name %q is too long", field, b)
	}
	if strings.ContainsAny(b, "\x00\r\n") {
		return "", fmt.Errorf("%s: binary name %q contains forbidden control character", field, b)
	}
	if hasPathTraversalSegment(b) {
		return "", fmt.Errorf("%s: binary name %q must not contain path traversal", field, b)
	}
	if strings.ContainsAny(b, " \t;&|`$<>()*?[]{}!\"'\\") {
		return "", fmt.Errorf("%s: binary name %q contains forbidden shell characters", field, b)
	}
	return b, nil
}

// validatePluginWebURL enforces a strict http:// or https:// scheme allowlist
// with a non-empty host and no embedded credentials or control characters.
func validatePluginWebURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if len(s) > localPluginMaxWebURLLen {
		return "", fmt.Errorf("web_url is too long (max %d bytes)", localPluginMaxWebURLLen)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\t' {
			return "", fmt.Errorf("invalid web_url %q (contains forbidden whitespace or control character)", s)
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid web_url %q: %w", s, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("invalid web_url %q (only http:// and https:// URLs are allowed)", s)
	}
	if u.Opaque != "" || u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("invalid web_url %q (must include a valid host)", s)
	}
	if u.User != nil {
		return "", fmt.Errorf("invalid web_url %q (embedded credentials are not allowed)", s)
	}
	if strings.Contains(u.Hostname(), ":") && !strings.HasPrefix(u.Host, "[") {
		return "", fmt.Errorf("invalid web_url %q (invalid IPv6 host)", s)
	}
	return scheme + s[len(u.Scheme):], nil
}

// validatePluginSidebarURL validates a plugin sidebar page target.
// It accepts:
//   - empty string (no explicit sidebar URL override)
//   - safe root-relative paths starting with a single "/" (no "//", no "\" or
//     encoded backslash, no ".." traversal segments raw or decoded, no control
//     characters or whitespace)
//   - strict http:// or https:// URLs validated by validatePluginWebURL.
//
// Unsafe protocols (javascript:, data:, vbscript:, file:, blob:, etc.),
// protocol-relative URLs, embedded credentials, and path traversal are rejected.
func validatePluginSidebarURL(field, raw string) (string, error) {
	if field == "" {
		field = "sidebar.url"
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if len(s) > localPluginMaxWebURLLen {
		return "", fmt.Errorf("%s is too long (max %d bytes)", field, localPluginMaxWebURLLen)
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", fmt.Errorf("invalid %s %q (contains forbidden whitespace or control character)", field, s)
		}
		if r == '\\' {
			return "", fmt.Errorf("invalid %s %q (backslashes are not allowed)", field, s)
		}
	}
	if strings.HasPrefix(s, "/") {
		if strings.HasPrefix(s, "//") {
			return "", fmt.Errorf("invalid %s %q (protocol-relative URLs are not allowed)", field, s)
		}
		rawPath := s
		if idx := strings.IndexAny(rawPath, "?#"); idx >= 0 {
			rawPath = rawPath[:idx]
		}
		if strings.Contains(strings.ToLower(rawPath), "%5c") {
			return "", fmt.Errorf("invalid %s %q (encoded backslashes are not allowed)", field, s)
		}
		if hasPathTraversalSegment(rawPath) {
			return "", fmt.Errorf("invalid %s %q (path traversal is not allowed)", field, s)
		}
		unescaped, err := url.PathUnescape(rawPath)
		if err != nil {
			return "", fmt.Errorf("invalid %s %q: %w", field, s, err)
		}
		if strings.HasPrefix(unescaped, "//") || strings.Contains(unescaped, "\\") || hasPathTraversalSegment(unescaped) {
			return "", fmt.Errorf("invalid %s %q (unsafe relative path)", field, s)
		}
		for _, r := range unescaped {
			if r < 0x20 || r == 0x7f || unicode.IsControl(r) {
				return "", fmt.Errorf("invalid %s %q (contains encoded control character)", field, s)
			}
		}
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("invalid %s %q: %w", field, s, err)
		}
		if u.Scheme != "" || u.Host != "" || u.Opaque != "" || u.User != nil || !strings.HasPrefix(u.Path, "/") || hasPathTraversalSegment(u.Path) {
			return "", fmt.Errorf("invalid %s %q (must be a safe root-relative path)", field, s)
		}
		return s, nil
	}
	clean, err := validatePluginWebURL(s)
	if err != nil {
		return "", fmt.Errorf("invalid %s %q (only safe root-relative paths or http:// and https:// URLs are allowed)", field, s)
	}
	return clean, nil
}

func validatePluginSidebar(sb *LocalPluginSidebar) error {
	if sb == nil {
		return nil
	}
	sb.Title = strings.TrimSpace(sb.Title)
	if sb.Title != "" {
		for _, r := range sb.Title {
			if r < 0x20 || r == 0x7f || unicode.IsControl(r) {
				return errors.New("invalid sidebar.title (must be single-line without control characters)")
			}
		}
		if utf8.RuneCountInString(sb.Title) > localPluginMaxSidebarTitleRunes {
			return fmt.Errorf("sidebar.title is too long (max %d characters)", localPluginMaxSidebarTitleRunes)
		}
	}
	cleanPath, err := validatePluginSidebarURL("sidebar.path", sb.Path)
	if err != nil {
		return err
	}
	cleanURL, err := validatePluginSidebarURL("sidebar.url", sb.URL)
	if err != nil {
		return err
	}
	if cleanPath != "" && cleanURL != "" && cleanPath != cleanURL {
		return errors.New("sidebar cannot specify both path and url with different values")
	}
	sb.Path = cleanPath
	sb.URL = cleanURL
	sb.Icon = strings.ToLower(strings.TrimSpace(sb.Icon))
	if sb.Icon != "" && !localPluginIcons[sb.Icon] {
		sb.Icon = ""
	}
	return nil
}

func cloneLocalPluginSidebar(sb *LocalPluginSidebar) *LocalPluginSidebar {
	if sb == nil {
		return nil
	}
	cp := *sb
	if sb.Enabled != nil {
		b := *sb.Enabled
		cp.Enabled = &b
	}
	return &cp
}

func sidebarManifestTarget(sb *LocalPluginSidebar) string {
	if sb == nil {
		return ""
	}
	if s := strings.TrimSpace(sb.Path); s != "" {
		return s
	}
	return strings.TrimSpace(sb.URL)
}

func validateLocalPluginManifest(mf *LocalPluginManifest, expectedID string) error {
	if mf.SchemaVersion < 0 || mf.SchemaVersion > localPluginMaxSchemaVersion {
		return fmt.Errorf("unsupported schema_version %d (supported: 1, %d)", mf.SchemaVersion, localPluginMaxSchemaVersion)
	}
	mf.ID = strings.ToLower(strings.TrimSpace(mf.ID))
	if err := validateLocalPluginID(mf.ID); err != nil {
		return err
	}
	if expectedID != "" && mf.ID != expectedID {
		return fmt.Errorf("manifest id %q does not match directory name %q", mf.ID, expectedID)
	}
	mf.Name = strings.TrimSpace(mf.Name)
	if mf.Name == "" {
		return errors.New("name is required")
	}
	if utf8.RuneCountInString(mf.Name) > 64 {
		return errors.New("name is too long (max 64 characters)")
	}
	mf.Subtitle = strings.TrimSpace(mf.Subtitle)
	mf.Description = strings.TrimSpace(mf.Description)
	if mf.Description == "" {
		return errors.New("description is required")
	}
	if utf8.RuneCountInString(mf.Description) > 400 {
		return errors.New("description is too long (max 400 characters)")
	}
	mf.Kind = strings.ToLower(strings.TrimSpace(mf.Kind))
	if !localPluginKinds[mf.Kind] {
		return fmt.Errorf("invalid kind %q (must be service, provider, or bridge)", mf.Kind)
	}
	mf.Version = strings.TrimSpace(mf.Version)
	if mf.Version == "" || !localPluginSemverRe.MatchString(mf.Version) {
		return fmt.Errorf("invalid version %q (expected SemVer like 1.0.0)", mf.Version)
	}
	mf.MinCalicoVersion = strings.TrimSpace(mf.MinCalicoVersion)
	if mf.MinCalicoVersion != "" && !localPluginSemverRe.MatchString(mf.MinCalicoVersion) {
		return fmt.Errorf("invalid min_calico_version %q (expected SemVer like 0.3.5)", mf.MinCalicoVersion)
	}
	mf.Author = strings.TrimSpace(mf.Author)
	if strings.ContainsAny(mf.Author, "\x00\r\n") || utf8.RuneCountInString(mf.Author) > 128 {
		return errors.New("invalid author (must be single-line and <= 128 characters)")
	}
	mf.License = strings.TrimSpace(mf.License)
	if strings.ContainsAny(mf.License, "\x00\r\n") || utf8.RuneCountInString(mf.License) > 64 {
		return errors.New("invalid license (must be single-line and <= 64 characters)")
	}
	mf.Repository = strings.TrimSpace(mf.Repository)
	if mf.Repository != "" {
		if len(mf.Repository) > 512 || strings.ContainsAny(mf.Repository, " \t\x00\r\n") {
			return fmt.Errorf("invalid repository %q", mf.Repository)
		}
		lowRepo := strings.ToLower(mf.Repository)
		switch {
		case strings.HasPrefix(lowRepo, "https://"), strings.HasPrefix(lowRepo, "ssh://"):
			if u, err := url.Parse(mf.Repository); err != nil || u.Host == "" {
				return fmt.Errorf("invalid repository URL %q", mf.Repository)
			}
		case localPluginGitAtRe.MatchString(mf.Repository):
			// valid git@host:path
		default:
			return fmt.Errorf("invalid repository %q (only https://, ssh://, or git@ URLs are allowed)", mf.Repository)
		}
	}
	cleanWebURL, err := validatePluginWebURL(mf.WebURL)
	if err != nil {
		return err
	}
	mf.WebURL = cleanWebURL
	if err := validatePluginSidebar(mf.Sidebar); err != nil {
		return err
	}
	if err := validatePluginMessageActions(mf.MessageActions); err != nil {
		return err
	}
	if len(mf.Keywords) > 0 {
		if len(mf.Keywords) > 20 {
			return errors.New("keywords has too many entries (max 20)")
		}
		cleanKW := make([]string, 0, len(mf.Keywords))
		for _, rawKW := range mf.Keywords {
			kw := strings.TrimSpace(rawKW)
			if kw == "" || strings.ContainsAny(kw, "\x00\r\n") || utf8.RuneCountInString(kw) > 32 {
				return fmt.Errorf("invalid keyword %q", rawKW)
			}
			if !slices.Contains(cleanKW, kw) {
				cleanKW = append(cleanKW, kw)
			}
		}
		mf.Keywords = cleanKW
	}
	if mf.Requires != nil {
		if len(mf.Requires.OS) > 0 {
			cleanOS := make([]string, 0, len(mf.Requires.OS))
			for _, rawOS := range mf.Requires.OS {
				o := strings.ToLower(strings.TrimSpace(rawOS))
				if !localPluginSupportedOS[o] {
					return fmt.Errorf("requires.os: unsupported os %q (must be linux, darwin, or windows)", rawOS)
				}
				if !slices.Contains(cleanOS, o) {
					cleanOS = append(cleanOS, o)
				}
			}
			mf.Requires.OS = cleanOS
		}
		if len(mf.Requires.Bins) > 0 {
			cleanBins := make([]string, 0, len(mf.Requires.Bins))
			for _, rawBin := range mf.Requires.Bins {
				b, err := validatePluginBinName("requires.bins", rawBin)
				if err != nil {
					return err
				}
				if !slices.Contains(cleanBins, b) {
					cleanBins = append(cleanBins, b)
				}
			}
			mf.Requires.Bins = cleanBins
		}
		if len(mf.Requires.MinVersions) > 0 {
			cleanMV := make(map[string]string, len(mf.Requires.MinVersions))
			for rawBin, rawVer := range mf.Requires.MinVersions {
				b, err := validatePluginBinName("requires.min_versions", rawBin)
				if err != nil {
					return err
				}
				v := strings.TrimSpace(rawVer)
				if v == "" || !localPluginMinVerRe.MatchString(v) {
					return fmt.Errorf("requires.min_versions[%s]: invalid version %q", b, rawVer)
				}
				cleanMV[b] = v
			}
			mf.Requires.MinVersions = cleanMV
		}
	}
	if mf.Permissions != nil {
		mf.Permissions.Access = strings.ToLower(strings.TrimSpace(mf.Permissions.Access))
		if mf.Permissions.Access != "" && !localPluginAccessLevels[mf.Permissions.Access] {
			return fmt.Errorf("permissions.access: invalid value %q (must be read_only or read_write)", mf.Permissions.Access)
		}
		if len(mf.Permissions.HubScopes) > 0 {
			cleanScopes := make([]string, 0, len(mf.Permissions.HubScopes))
			for _, rawScope := range mf.Permissions.HubScopes {
				sc := strings.ToLower(strings.TrimSpace(rawScope))
				if sc == "" || !localPluginScopeRe.MatchString(sc) {
					return fmt.Errorf("permissions.hub_scopes: invalid scope %q", rawScope)
				}
				if !slices.Contains(cleanScopes, sc) {
					cleanScopes = append(cleanScopes, sc)
				}
			}
			mf.Permissions.HubScopes = cleanScopes
		}
		if len(mf.Permissions.Network) > 0 {
			cleanNet := make([]string, 0, len(mf.Permissions.Network))
			for _, rawHost := range mf.Permissions.Network {
				h := strings.TrimSpace(rawHost)
				if h == "" || len(h) > 253 || strings.ContainsAny(h, " \t\x00\r\n") {
					return fmt.Errorf("permissions.network: invalid host %q", rawHost)
				}
				if !slices.Contains(cleanNet, h) {
					cleanNet = append(cleanNet, h)
				}
			}
			mf.Permissions.Network = cleanNet
		}
		mf.Permissions.WriteConfirmation = strings.ToLower(strings.TrimSpace(mf.Permissions.WriteConfirmation))
		if mf.Permissions.WriteConfirmation != "" && !localPluginWriteConfirmations[mf.Permissions.WriteConfirmation] {
			return fmt.Errorf("permissions.write_confirmation: invalid value %q (must be owner_only, required, always, or none)", mf.Permissions.WriteConfirmation)
		}
	}
	mf.Icon = strings.ToLower(strings.TrimSpace(mf.Icon))
	if mf.Icon == "" {
		mf.Icon = defaultIconForKind(mf.Kind)
	} else if !localPluginIcons[mf.Icon] && !localPluginAgentIcons[mf.Icon] {
		mf.Icon = defaultIconForKind(mf.Kind)
	}

	if mf.StatusTimeoutSec < 0 {
		mf.StatusTimeoutSec = 0
	} else if mf.StatusTimeoutSec > localPluginMaxStatusTimeoutSec {
		mf.StatusTimeoutSec = localPluginMaxStatusTimeoutSec
	}
	mf.QuotaKind = normalizeOptionalQuotaKind(mf.QuotaKind)
	if err := validateOptionalQuotaKind(mf.QuotaKind); err != nil {
		return err
	}
	if err := validateOptionalContextWindows(mf.ContextWindow, mf.AutoCompactWindow); err != nil {
		return err
	}

	for _, pair := range []struct {
		name string
		argv []string
	}{
		{"status_cmd", mf.StatusCmd},
		{"start_cmd", mf.StartCmd},
		{"stop_cmd", mf.StopCmd},
		{"restart_cmd", mf.RestartCmd},
		{"doctor_cmd", mf.DoctorCmd},
		{"install_cmd", mf.InstallCmd},
		{"update_cmd", mf.UpdateCmd},
		{"uninstall_cmd", mf.UninstallCmd},
	} {
		if err := validateCmdArgv(pair.name, pair.argv); err != nil {
			return err
		}
	}
	if mf.Logs != nil {
		if err := validateLogsSpec("logs", mf.Logs); err != nil {
			return err
		}
	}
	for plat, ov := range mf.Platforms {
		if ov == nil {
			continue
		}
		if plat != "linux" && plat != "darwin" && plat != "windows" {
			return fmt.Errorf("unsupported platform override %q", plat)
		}
		for _, pair := range []struct {
			name string
			argv []string
		}{
			{"platforms." + plat + ".status_cmd", ov.StatusCmd},
			{"platforms." + plat + ".start_cmd", ov.StartCmd},
			{"platforms." + plat + ".stop_cmd", ov.StopCmd},
			{"platforms." + plat + ".restart_cmd", ov.RestartCmd},
		} {
			if err := validateCmdArgv(pair.name, pair.argv); err != nil {
				return err
			}
		}
		if ov.Logs != nil {
			if err := validateLogsSpec("platforms."+plat+".logs", ov.Logs); err != nil {
				return err
			}
		}
	}

	if hasPathTraversalSegment(mf.ConfigFile) {
		return fmt.Errorf("config_file %q must not contain path traversal", mf.ConfigFile)
	}
	if hasPathTraversalSegment(mf.ProviderFile) {
		return fmt.Errorf("provider_file %q must not contain path traversal", mf.ProviderFile)
	}
	if hasPathTraversalSegment(mf.AgentFile) {
		return fmt.Errorf("agent_file %q must not contain path traversal", mf.AgentFile)
	}

	seenKeys := map[string]bool{}
	for i := range mf.ConfigSchema {
		f := &mf.ConfigSchema[i]
		f.Key = strings.TrimSpace(f.Key)
		if !localPluginFieldKey.MatchString(f.Key) {
			return fmt.Errorf("config_schema[%d]: invalid key %q", i, f.Key)
		}
		if seenKeys[f.Key] {
			return fmt.Errorf("config_schema: duplicate key %q", f.Key)
		}
		seenKeys[f.Key] = true
		f.Label = strings.TrimSpace(f.Label)
		if f.Label == "" {
			f.Label = f.Key
		}
		f.Type = strings.ToLower(strings.TrimSpace(f.Type))
		if !localPluginFieldTypes[f.Type] {
			return fmt.Errorf("config_schema[%s]: unsupported type %q", f.Key, f.Type)
		}
		f.Target = strings.ToLower(strings.TrimSpace(f.Target))
		if f.Type == "secret" {
			// Secrets ALWAYS live in secrets.json and never in config.json/agent.json.
			f.Target = ""
			f.Env = strings.TrimSpace(f.Env)
			if f.Env != "" && !pluginEnvKeyRe.MatchString(f.Env) {
				return fmt.Errorf("config_schema[%s]: invalid env %q", f.Key, f.Env)
			}
		} else {
			if f.Target == "" {
				f.Target = "config"
			}
			if f.Target != "config" && f.Target != "agent_env" {
				return fmt.Errorf("config_schema[%s]: invalid target %q", f.Key, f.Target)
			}
			if f.Target == "agent_env" && !pluginEnvKeyRe.MatchString(f.Key) {
				return fmt.Errorf("config_schema[%s]: agent_env key must be a valid env identifier", f.Key)
			}
		}
		if f.Type == "select" && len(f.Options) == 0 {
			return fmt.Errorf("config_schema[%s]: select field requires options", f.Key)
		}
		if f.Type == "number" && f.Min != nil && f.Max != nil && *f.Min > *f.Max {
			return fmt.Errorf("config_schema[%s]: min cannot exceed max", f.Key)
		}
	}
	return nil
}

func validateLogsSpec(field string, l *LocalPluginLogsSpec) error {
	l.Type = strings.ToLower(strings.TrimSpace(l.Type))
	switch l.Type {
	case "file":
		l.Path = strings.TrimSpace(l.Path)
		if l.Path == "" {
			return fmt.Errorf("%s.path is required when type is file", field)
		}
		if hasPathTraversalSegment(l.Path) {
			return fmt.Errorf("%s.path %q must not contain path traversal", field, l.Path)
		}
	case "cmd":
		if len(l.Cmd) == 0 {
			return fmt.Errorf("%s.cmd is required when type is cmd", field)
		}
		if err := validateCmdArgv(field+".cmd", l.Cmd); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%s.type %q must be file or cmd", field, l.Type)
	}
	if l.TailLines < 0 || l.TailLines > localPluginMaxLogLines {
		l.TailLines = clampLogLines(l.TailLines)
	}
	return nil
}

func clampLogLines(n int) int {
	if n <= 0 {
		return localPluginDefaultLogLines
	}
	if n > localPluginMaxLogLines {
		return localPluginMaxLogLines
	}
	return n
}

func checkSafeFilePerms(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("insecure file permissions (%#o) on %s; run chmod go-w to allow execution", fi.Mode().Perm(), path)
	}
	return nil
}

// evalSymlinksLoose resolves symlinks for p even when one or more trailing
// path segments do not exist yet. It walks upward with os.Lstat to find the
// nearest existing ancestor, resolves symlinks on that ancestor, and rejoins
// the missing tail segments. If symlink resolution fails (for example, on a
// broken symlink), it falls back to filepath.Clean(p) so containment checks
// remain fail-closed.
func evalSymlinksLoose(p string) string {
	if p == "" {
		return ""
	}
	clean := filepath.Clean(p)
	cur := clean
	var missingRev []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		missingRev = append(missingRev, filepath.Base(cur))
		cur = parent
	}
	realAnc, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return clean
	}
	if len(missingRev) == 0 {
		return filepath.Clean(realAnc)
	}
	parts := make([]string, 0, 1+len(missingRev))
	parts = append(parts, realAnc)
	for i := len(missingRev) - 1; i >= 0; i-- {
		parts = append(parts, missingRev[i])
	}
	return filepath.Join(parts...)
}

func isWithinDir(target, root string) bool {
	if root == "" || target == "" {
		return false
	}
	rClean := evalSymlinksLoose(root)
	tClean := evalSymlinksLoose(target)
	rel, err := filepath.Rel(rClean, tClean)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

// ---------------------------------------------------------------- Effective manifest helpers

func effectiveStatusTimeout(mf *LocalPluginManifest) time.Duration {
	if mf == nil || mf.StatusTimeoutSec <= 0 {
		return localPluginStatusTimeout
	}
	sec := mf.StatusTimeoutSec
	if sec > localPluginMaxStatusTimeoutSec {
		sec = localPluginMaxStatusTimeoutSec
	}
	return time.Duration(sec) * time.Second
}

func (m *LocalPluginManager) effectiveCommands(mf *LocalPluginManifest) (status, start, stop, restart []string, logs *LocalPluginLogsSpec) {
	status = mf.StatusCmd
	start = mf.StartCmd
	stop = mf.StopCmd
	restart = mf.RestartCmd
	logs = mf.Logs
	if ov := mf.Platforms[runtime.GOOS]; ov != nil {
		if len(ov.StatusCmd) > 0 {
			status = ov.StatusCmd
		}
		if len(ov.StartCmd) > 0 {
			start = ov.StartCmd
		}
		if len(ov.StopCmd) > 0 {
			stop = ov.StopCmd
		}
		if len(ov.RestartCmd) > 0 {
			restart = ov.RestartCmd
		}
		if ov.Logs != nil {
			logs = ov.Logs
		}
	}
	return
}

func (m *LocalPluginManager) resolvePlaceholderPath(raw, pluginDir, configPath string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "${PLUGIN_DIR}", pluginDir)
	s = strings.ReplaceAll(s, "${CALICO_DIR}", m.calicoDir)
	if configPath != "" {
		s = strings.ReplaceAll(s, "${CONFIG_FILE}", configPath)
	}
	s = strings.ReplaceAll(s, "${UID}", strconv.Itoa(os.Getuid()))
	if (s == "~" || strings.HasPrefix(s, "~/")) && m.home != "" {
		s = expandIn(m.home, s)
	} else if !filepath.IsAbs(s) && pluginDir != "" && (strings.HasPrefix(s, "./") || strings.Contains(s, "/")) {
		s = filepath.Join(pluginDir, s)
	}
	return filepath.Clean(s)
}

func canonicalPluginPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return evalSymlinksLoose(p)
}

func sameLocalPluginFile(a, b string) bool {
	ca := canonicalPluginPath(a)
	cb := canonicalPluginPath(b)
	if ca == "" || cb == "" {
		return false
	}
	if ca == cb {
		return true
	}
	fiA, errA := os.Stat(ca)
	fiB, errB := os.Stat(cb)
	return errA == nil && errB == nil && os.SameFile(fiA, fiB)
}

func (m *LocalPluginManager) resolveConfigPath(it *discoveredLocalPlugin) (string, error) {
	defaultPath := filepath.Join(it.resolvedDir, "config.json")
	raw := strings.TrimSpace(it.manifest.ConfigFile)
	if raw == "" {
		return defaultPath, nil
	}
	if hasPathTraversalSegment(raw) {
		return "", &localPluginBadRequestError{"config_file contains path traversal"}
	}
	resolved := m.resolvePlaceholderPath(raw, it.resolvedDir, defaultPath)
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(it.resolvedDir, resolved)
	}
	resolved = filepath.Clean(resolved)
	if !isWithinDir(resolved, it.resolvedDir) && !isWithinDir(resolved, m.calicoDir) && !isWithinDir(resolved, m.home) {
		return "", &localPluginBadRequestError{"config_file must reside within plugin directory, ~/.calico, or home directory"}
	}
	return resolved, nil
}

func (m *LocalPluginManager) resolveSubSpecPath(raw, pluginDir string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if hasPathTraversalSegment(raw) {
		return "", fmt.Errorf("path %q must not contain '..'", raw)
	}
	resolved := m.resolvePlaceholderPath(raw, pluginDir, "")
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(pluginDir, resolved)
	}
	resolved = filepath.Clean(resolved)
	if !isWithinDir(resolved, pluginDir) && !isWithinDir(resolved, m.calicoDir) {
		return "", fmt.Errorf("referenced file %q escapes plugin and ~/.calico directories", raw)
	}
	return resolved, nil
}

func (m *LocalPluginManager) resolveLogFilePath(raw string, it *discoveredLocalPlugin, configPath string) (string, error) {
	if hasPathTraversalSegment(raw) {
		return "", &localPluginBadRequestError{"log path contains path traversal"}
	}
	resolved := m.resolvePlaceholderPath(raw, it.resolvedDir, configPath)
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(it.resolvedDir, resolved)
	}
	resolved = filepath.Clean(resolved)
	tmpDir := os.TempDir()
	if !isWithinDir(resolved, it.resolvedDir) && !isWithinDir(resolved, m.calicoDir) && !isWithinDir(resolved, m.home) && !isWithinDir(resolved, tmpDir) {
		return "", &localPluginBadRequestError{"log file path must reside within plugin directory, ~/.calico, home, or temp directory"}
	}
	return resolved, nil
}

func (m *LocalPluginManager) expandArgv(argv []string, pluginDir, configPath string, extraReplace map[string]string) ([]string, error) {
	if len(argv) == 0 {
		return nil, errors.New("empty command")
	}
	out := make([]string, len(argv))
	uidStr := strconv.Itoa(os.Getuid())
	for i, a := range argv {
		s := a
		s = strings.ReplaceAll(s, "${PLUGIN_DIR}", pluginDir)
		s = strings.ReplaceAll(s, "${CALICO_DIR}", m.calicoDir)
		if configPath != "" {
			s = strings.ReplaceAll(s, "${CONFIG_FILE}", configPath)
		}
		s = strings.ReplaceAll(s, "${UID}", uidStr)
		for k, v := range extraReplace {
			s = strings.ReplaceAll(s, k, v)
		}
		if (s == "~" || strings.HasPrefix(s, "~/")) && m.home != "" {
			s = expandIn(m.home, s)
		} else if i == 0 && strings.HasPrefix(s, "./") && pluginDir != "" {
			s = filepath.Clean(filepath.Join(pluginDir, s))
		}
		if strings.ContainsAny(s, "\x00\r\n") {
			return nil, fmt.Errorf("expanded argument %d contains forbidden control character", i)
		}
		out[i] = s
	}
	// If argv[0] is a local path inside pluginDir or explicit path, verify safe permissions.
	if strings.Contains(out[0], string(os.PathSeparator)) {
		if fi, err := os.Stat(out[0]); err == nil && !fi.IsDir() {
			if fi.Mode().Perm()&0o022 != 0 {
				return nil, fmt.Errorf("insecure executable permissions (%#o) on %s; run chmod go-w", fi.Mode().Perm(), m.displayPath(out[0]))
			}
		}
	}
	return out, nil
}

func (m *LocalPluginManager) secretEnvForPlugin(id string, schema []LocalPluginField) map[string]string {
	if m.secrets == nil {
		return nil
	}
	stored := m.secrets.Get(m.secretNamespace(id))
	if len(stored) == 0 {
		return nil
	}
	envMap := map[string]string{}
	for _, f := range schema {
		if f.Type != "secret" {
			continue
		}
		val := strings.TrimSpace(stored[f.Key])
		if val == "" {
			continue
		}
		envName := strings.TrimSpace(f.Env)
		if envName == "" && pluginEnvKeyRe.MatchString(f.Key) {
			envName = f.Key
		}
		if envName != "" && pluginEnvKeyRe.MatchString(envName) {
			envMap[envName] = val
		}
	}
	return envMap
}

// isHubSensitiveEnvKey reports whether an environment key belongs to Calico Hub
// or Herdr runtime internals and must be stripped before launching plugin subprocesses.
func isHubSensitiveEnvKey(key string) bool {
	up := strings.ToUpper(strings.TrimSpace(key))
	if up == "" {
		return false
	}
	// Legacy-prefixed variables may still carry pre-rename secrets.
	if strings.HasPrefix(up, "CALICO_") || strings.HasPrefix(up, strings.ToUpper(legacyName)+"_") || strings.HasPrefix(up, "HERDR_") {
		return true
	}
	return false
}

// isCalicoSecretEnvKey reports whether an environment key carries Hub credentials
// or server control settings that must never leak even to ACP bridge worker processes.
func isCalicoSecretEnvKey(key string) bool {
	up := strings.ToUpper(strings.TrimSpace(key))
	// Block every legacy-prefixed variable, legacy home included: it may still carry pre-rename secrets.
	if strings.HasPrefix(up, strings.ToUpper(legacyName)+"_") {
		return true
	}
	if !strings.HasPrefix(up, "CALICO_") {
		return false
	}
	// Keep old allowlists private even after their integration is removed.
	if strings.HasPrefix(up, "CALICO_AUTO_APPROVE_") {
		return true
	}
	switch up {
	case "CALICO_TOKEN", "CALICO_ADDR", "CALICO_URL", "CALICO_UI":
		return true
	}
	for _, kw := range []string{"TOKEN", "SECRET", "KEY", "PASS", "AUTH", "CREDENTIAL", "COOKIE", "SESSION"} {
		if strings.Contains(up, kw) {
			return true
		}
	}
	return false
}

// sanitizePluginBaseEnv strips Hub and Herdr sensitive/control variables from
// the inherited process environment, retaining only base system environment.
func sanitizePluginBaseEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok && isHubSensitiveEnvKey(k) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// stripCalicoSecretEnv strips CALICO_TOKEN and other Calico Hub secret/control
// env vars while keeping non-secret worker context (e.g. CALICO_HOME, HERDR_PANE_ID).
func stripCalicoSecretEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok && isCalicoSecretEnvKey(k) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func (m *LocalPluginManager) runPluginCmd(ctx context.Context, it *discoveredLocalPlugin, rawArgv []string, timeout time.Duration, extraReplace map[string]string) (stdout, stderr []byte, exitCode int, err error) {
	if it.permError != "" {
		return nil, nil, -1, errors.New(it.permError)
	}
	cfgPath, err := m.resolveConfigPath(it)
	if err != nil {
		return nil, nil, -1, err
	}
	argv, err := m.expandArgv(rawArgv, it.resolvedDir, cfgPath, extraReplace)
	if err != nil {
		return nil, nil, -1, err
	}
	exe := argv[0]
	if !strings.Contains(exe, string(os.PathSeparator)) {
		if found := findBin(exe, m.home); found != "" {
			exe = found
		}
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(tctx, exe, argv[1:]...)
	cmd.Dir = it.resolvedDir
	configureCLIProcGroup(cmd)
	baseEnv := sanitizePluginBaseEnv(os.Environ())
	pluginMetaEnv := map[string]string{
		"CALICO_PLUGIN_ID":   it.id,
		"CALICO_PLUGIN_DIR":  it.resolvedDir,
		"CALICO_CONFIG_FILE": cfgPath,
		"CALICO_DIR":         m.calicoDir,
	}
	secEnv := m.secretEnvForPlugin(it.id, it.manifest.ConfigSchema)
	cmd.Env = mergePluginEnv(baseEnv, secEnv, pluginMetaEnv)

	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &outBuf, max: localPluginMaxLogBytes + 4096}
	cmd.Stderr = &limitedWriter{w: &errBuf, max: 32 * 1024}

	runErr := cmd.Run()
	if runErr == nil {
		return outBuf.Bytes(), errBuf.Bytes(), 0, nil
	}
	if errors.Is(tctx.Err(), context.DeadlineExceeded) {
		return outBuf.Bytes(), errBuf.Bytes(), -1, fmt.Errorf("command timed out after %s", timeout)
	}
	var ee *exec.ExitError
	if errors.As(runErr, &ee) {
		return outBuf.Bytes(), errBuf.Bytes(), ee.ExitCode(), runErr
	}
	return outBuf.Bytes(), errBuf.Bytes(), -1, runErr
}

type limitedWriter struct {
	w   io.Writer
	n   int
	max int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n >= l.max {
		return len(p), nil
	}
	rem := l.max - l.n
	if len(p) > rem {
		p = p[:rem]
	}
	n, err := l.w.Write(p)
	l.n += n
	return len(p), err
}

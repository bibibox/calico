package calico

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/bibibox/calico/internal/gitforge"
)

const (
	localPluginMaxManifestBytes     = 64 * 1024
	localPluginMaxLogBytes          = 64 * 1024
	localPluginDefaultLogLines      = 120
	localPluginMaxLogLines          = 500
	localPluginStatusTimeout        = 5 * time.Second
	localPluginMaxStatusTimeoutSec  = 15
	localPluginStatusMaxTimeout     = localPluginMaxStatusTimeoutSec * time.Second
	localPluginSWRTimeoutThreshold  = 2
	localPluginForceRetryBackoff    = 150 * time.Millisecond
	localPluginActionTimeout        = 20 * time.Second
	localPluginLogsTimeout          = 10 * time.Second
	localPluginInstallTimeout       = 120 * time.Second
	localPluginBatchUpdateTimeout   = 5 * time.Minute
	localPluginProbeCacheTTL        = 45 * time.Second
	localPluginPreviewTTL           = 5 * time.Minute
	localPluginPreviewStaleTTL      = 30 * time.Minute
	localPluginPreviewDirPrefix     = "calico-plugin-preview-"
	localPluginProbeConcurrency     = 8
	localPluginSWRProbeConcurrency  = 2
	localPluginSelfHealMaxAttempts  = 6
	localPluginMaxCmdArgs           = 64
	localPluginMaxCmdArgLen         = 1024
	localPluginMaxWebURLLen         = 2048
	localPluginMaxSidebarTitleRunes = 32
	localPluginMaxPackCount         = 32
	localPluginMaxSchemaVersion     = 2
	localPluginBinProbeTimeout      = 3 * time.Second
)

var (
	localPluginIDRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	localPluginSemverRe   = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+([.-][A-Za-z0-9.-]+)?(\+[A-Za-z0-9.-]+)?$`)
	localPluginMinVerRe   = regexp.MustCompile(`^v?[0-9]+\.[0-9]+(\.[0-9]+)?([.-][A-Za-z0-9.-]+)?(\+[A-Za-z0-9.-]+)?$`)
	localPluginVerExtract = regexp.MustCompile(`v?([0-9]+)\.([0-9]+)(?:\.([0-9]+))?`)
	localPluginScopeRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9:_.-]{0,63}$`)
	localPluginFieldKey   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)
	localPluginRefRe      = regexp.MustCompile(`^[A-Za-z0-9._/@+-]{1,128}$`)
	localPluginGitAtRe    = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+:[A-Za-z0-9._/@~+-]+$`)
	localPluginReserved   = map[string]bool{
		"feishu": true, "telegram": true, "wechat": true, "github": true, "webhook": true, "lark": true,
		"install": true, "preview": true, "update": true, "action": true, "config": true, "logs": true,
		"all": true, "default": true, "none": true, "calico": true, "shell": true, "dream": true,
	}
	localPluginIcons = map[string]bool{
		"plug": true, "chat": true, "git": true, "cpu": true, "terminal": true,
		"gauge": true, "chart": true, "activity": true,
	}
	localPluginAgentIcons = map[string]bool{
		"claude": true, "codex": true, "windows-codex": true, "openai": true,
		"agy": true, "antigravity": true,
		"gemini": true, "gemini-cli": true,
		"opencode": true, "open-code": true,
		"doubao": true,
		"cursor": true, "cursor-agent": true,
		"pi": true, "omp": true, "oh-my-pi": true,
		"code": true, "spark": true, "agent": true, "bot": true, "shell": true,
	}
	localPluginKinds = map[string]bool{
		"service": true, "provider": true, "bridge": true,
	}
	localPluginFieldTypes = map[string]bool{
		"string": true, "secret": true, "number": true, "boolean": true, "select": true, "string_list": true,
	}
	localPluginSupportedOS = map[string]bool{
		"linux": true, "darwin": true, "windows": true,
	}
	localPluginAccessLevels = map[string]bool{
		"read_only": true, "read_write": true,
	}
	localPluginWriteConfirmations = map[string]bool{
		"owner_only": true, "required": true, "always": true, "none": true,
	}

	// Injectable probes for deterministic compatibility/doctor/update unit tests.
	pluginCurrentVersionFn  = func() string { return version }
	pluginCurrentOSFn       = func() string { return runtime.GOOS }
	pluginLookPathFn        = resolvePluginCommand
	pluginProbeBinVersionFn = probePluginBinVersion
	pluginRunGitReadOnlyFn  = runGitReadOnly

	defaultLocalPluginSelfHealSchedule = []time.Duration{
		15 * time.Second,
		30 * time.Second,
		60 * time.Second,
		5 * time.Minute,
	}

	// Generic secret redaction patterns applied on top of SecretStore.Redact.
	redactPEMRe    = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	redactBearerRe = regexp.MustCompile(`(?i)\b(authorization\s*[:=]\s*bearer\s+|bearer\s+)([A-Za-z0-9._~+/=-]{8,})`)
	redactKVSecRe  = regexp.MustCompile(`(?i)(\b(?:access_token|refresh_token|api_key|apikey|api_secret|client_secret|app_secret|webhook_secret|signing_secret|secret_key|private_key|password|passwd|token|secret)\s*[:=]\s*["']?)([^\s"',;&\r\n]{4,})(["']?)`)
	redactPrefixRe = regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr|glpat|xoxb|xoxp|xoxa|sk)-[A-Za-z0-9_-]{8,}\b`)
)

// Typed errors for clean HTTP status code mapping.
type localPluginConflictError struct{ msg string }

func (e *localPluginConflictError) Error() string { return e.msg }

type localPluginNotFoundError struct{ msg string }

func (e *localPluginNotFoundError) Error() string { return e.msg }

type localPluginBadRequestError struct{ msg string }

func (e *localPluginBadRequestError) Error() string { return e.msg }

// ---------------------------------------------------------------- Manifest schema

type LocalPluginPlatformOverride struct {
	StatusCmd  []string             `json:"status_cmd,omitempty"`
	StartCmd   []string             `json:"start_cmd,omitempty"`
	StopCmd    []string             `json:"stop_cmd,omitempty"`
	RestartCmd []string             `json:"restart_cmd,omitempty"`
	Logs       *LocalPluginLogsSpec `json:"logs,omitempty"`
}

type LocalPluginLogsSpec struct {
	Type      string   `json:"type"` // "file" | "cmd"
	Path      string   `json:"path,omitempty"`
	Cmd       []string `json:"cmd,omitempty"`
	TailLines int      `json:"tail_lines,omitempty"`
}

type LocalPluginSelectOpt struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type LocalPluginField struct {
	Key                   string                 `json:"key"`
	Label                 string                 `json:"label"`
	Type                  string                 `json:"type"` // string | secret | number | boolean | select | string_list
	Default               any                    `json:"default,omitempty"`
	Min                   *float64               `json:"min,omitempty"`
	Max                   *float64               `json:"max,omitempty"`
	Help                  string                 `json:"help,omitempty"`
	Required              bool                   `json:"required,omitempty"`
	PreserveTrailingSpace bool                   `json:"preserve_trailing_space,omitempty"`
	Target                string                 `json:"target,omitempty"` // "config" (default) | "agent_env"
	Env                   string                 `json:"env,omitempty"`    // env var name for secret injection
	Options               []LocalPluginSelectOpt `json:"options,omitempty"`
}

// LocalPluginRequires declares optional host prerequisites (Manifest v2).
type LocalPluginRequires struct {
	OS          []string          `json:"os,omitempty"`
	Bins        []string          `json:"bins,omitempty"`
	MinVersions map[string]string `json:"min_versions,omitempty"`
}

// LocalPluginPermissions declares the plugin's privilege scope (Manifest v2).
type LocalPluginPermissions struct {
	Access            string   `json:"access,omitempty"`             // "read_only" | "read_write"
	HubScopes         []string `json:"hub_scopes,omitempty"`         // scoped hub API permissions
	Network           []string `json:"network,omitempty"`            // expected outbound domains
	WriteConfirmation string   `json:"write_confirmation,omitempty"` // "owner_only" | "required" | "always" | "none"
}

// LocalPluginSidebar declares optional sidebar web-page entry metadata in plugin.json.
// When omitted, plugins with a valid web_url still expose a sidebar entry automatically
// using their manifest name and proxy/web URL. Background plugins with neither
// sidebar.path/url nor web_url are never shown in the sidebar.
type LocalPluginSidebar struct {
	Enabled *bool  `json:"enabled,omitempty"` // nil = default true when a safe target URL exists; explicit false hides plugin from sidebar
	Title   string `json:"title,omitempty"`   // optional short sidebar label (single-line, <= 32 runes); defaults to manifest name
	Path    string `json:"path,omitempty"`    // optional safe root-relative path ("/...") or http(s):// URL
	URL     string `json:"url,omitempty"`     // optional alias for path (safe root-relative path or http(s):// URL)
	Icon    string `json:"icon,omitempty"`    // optional monochrome icon token from localPluginIcons
}

// LocalPluginSidebarView is the sanitized sidebar page entry returned by
// GET /api/super/plugins. Omitted for background plugins with no page entry;
// when a plugin with a web_url explicitly opts out via sidebar.enabled=false,
// Enabled is false and Title/URL/Icon are omitted.
type LocalPluginSidebarView struct {
	Enabled bool   `json:"enabled"`
	Title   string `json:"title,omitempty"`
	URL     string `json:"url,omitempty"`
	Icon    string `json:"icon,omitempty"`
}

// LocalPluginMessageAction declares a read-only panel in a topic or message menu.
// Path is relative to the plugin's validated loopback web proxy.
type LocalPluginMessageAction struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	TitleZH string `json:"title_zh,omitempty"`
	Icon    string `json:"icon,omitempty"`
	Scope   string `json:"scope"`
	Path    string `json:"path"`
	Summary bool   `json:"summary,omitempty"`
}

// LocalPluginManifest is the declarative schema loaded from ~/.calico/plugins/<id>/plugin.json.
type LocalPluginManifest struct {
	SchemaVersion     int                                     `json:"schema_version,omitempty"` // 0/1 = v1 (default), 2 = v2
	ID                string                                  `json:"id"`
	Name              string                                  `json:"name"`
	Subtitle          string                                  `json:"subtitle,omitempty"`
	Description       string                                  `json:"description"`
	Kind              string                                  `json:"kind"` // "service" | "provider" | "bridge"
	Version           string                                  `json:"version"`
	MinCalicoVersion  string                                  `json:"min_calico_version,omitempty"`
	Icon              string                                  `json:"icon,omitempty"`
	Author            string                                  `json:"author,omitempty"`
	License           string                                  `json:"license,omitempty"`
	Repository        string                                  `json:"repository,omitempty"`
	WebURL            string                                  `json:"web_url,omitempty"`
	Sidebar           *LocalPluginSidebar                     `json:"sidebar,omitempty"`
	MessageActions    []LocalPluginMessageAction              `json:"message_actions,omitempty"`
	Keywords          []string                                `json:"keywords,omitempty"`
	Requires          *LocalPluginRequires                    `json:"requires,omitempty"`
	Permissions       *LocalPluginPermissions                 `json:"permissions,omitempty"`
	Manager           string                                  `json:"manager,omitempty"`
	StatusCmd         []string                                `json:"status_cmd,omitempty"`
	StatusTimeoutSec  int                                     `json:"status_timeout_sec,omitempty"`
	StartCmd          []string                                `json:"start_cmd,omitempty"`
	StopCmd           []string                                `json:"stop_cmd,omitempty"`
	RestartCmd        []string                                `json:"restart_cmd,omitempty"`
	DoctorCmd         []string                                `json:"doctor_cmd,omitempty"`
	Platforms         map[string]*LocalPluginPlatformOverride `json:"platforms,omitempty"`
	Logs              *LocalPluginLogsSpec                    `json:"logs,omitempty"`
	ConfigFile        string                                  `json:"config_file,omitempty"`
	ConfigSchema      []LocalPluginField                      `json:"config_schema,omitempty"`
	ProviderFile      string                                  `json:"provider_file,omitempty"`
	Provider          *gitforge.CLIProviderSpec               `json:"provider,omitempty"`
	AgentFile         string                                  `json:"agent_file,omitempty"`
	Agent             *AgentPluginSpec                        `json:"agent,omitempty"`
	QuotaKind         string                                  `json:"quota_kind,omitempty"`
	ContextWindow     int                                     `json:"context_window,omitempty"`
	AutoCompactWindow int                                     `json:"auto_compact_window,omitempty"`
	InstallCmd        []string                                `json:"install_cmd,omitempty"`
	UpdateCmd         []string                                `json:"update_cmd,omitempty"`
	UninstallCmd      []string                                `json:"uninstall_cmd,omitempty"`
}

// LocalPluginMeta is written by Hub to ~/.calico/plugins/<id>/.meta.json.
type LocalPluginMeta struct {
	Managed         bool   `json:"managed"`
	Source          string `json:"source,omitempty"`
	SourceType      string `json:"source_type,omitempty"`
	RepoURL         string `json:"repo_url,omitempty"`
	Ref             string `json:"ref,omitempty"`
	Commit          string `json:"commit,omitempty"`
	Subpath         string `json:"subpath,omitempty"`
	SubpathTreeHash string `json:"subpath_tree_hash,omitempty"`
	ManifestSHA256  string `json:"manifest_sha256,omitempty"`
	InstalledAt     string `json:"installed_at,omitempty"`
	UpdatedAt       string `json:"updated_at,omitempty"`
	Disabled        bool   `json:"disabled,omitempty"`
	AutoStart       bool   `json:"auto_start,omitempty"`
}

type localPluginPackManifest struct {
	Plugins []string `json:"plugins"`
}

// ---------------------------------------------------------------- API views & DTOs

type LocalPluginCapabilities struct {
	Start     bool `json:"start"`
	Stop      bool `json:"stop"`
	Restart   bool `json:"restart"`
	Check     bool `json:"check"`
	Logs      bool `json:"logs"`
	Config    bool `json:"config"`
	Update    bool `json:"update"`
	Uninstall bool `json:"uninstall"`
	Toggle    bool `json:"toggle"`
}

type LocalPluginView struct {
	SchemaVersion    int                     `json:"schema_version,omitempty"`
	ID               string                  `json:"id"`
	Name             string                  `json:"name"`
	Subtitle         string                  `json:"subtitle,omitempty"`
	Description      string                  `json:"description"`
	Kind             string                  `json:"kind"`
	Version          string                  `json:"version"`
	MinCalicoVersion string                  `json:"min_calico_version,omitempty"`
	Icon             string                  `json:"icon"`
	DetectAs         string                  `json:"detect_as,omitempty"`
	Author           string                  `json:"author,omitempty"`
	License          string                  `json:"license,omitempty"`
	Repository       string                  `json:"repository,omitempty"`
	WebURL           string                  `json:"web_url,omitempty"`
	WebProxyURL      string                  `json:"web_proxy_url,omitempty"`
	Sidebar          *LocalPluginSidebarView `json:"sidebar,omitempty"`
	Keywords         []string                `json:"keywords,omitempty"`
	Requires         *LocalPluginRequires    `json:"requires,omitempty"`
	Permissions      *LocalPluginPermissions `json:"permissions,omitempty"`
	Commands         map[string][]string     `json:"commands,omitempty"`
	Enabled          bool                    `json:"enabled"`
	AutoStart        bool                    `json:"auto_start,omitempty"`
	State            string                  `json:"state"` // connected | connecting | disabled | error | unconfigured
	RawState         string                  `json:"raw_state,omitempty"`
	Summary          string                  `json:"summary"`
	Error            string                  `json:"error,omitempty"`
	PID              int                     `json:"pid,omitempty"`
	UptimeSec        int64                   `json:"uptime_sec,omitempty"`
	InstallDir       string                  `json:"install_dir"`
	Source           string                  `json:"source,omitempty"`
	SourceType       string                  `json:"source_type,omitempty"`
	SourceRef        string                  `json:"source_ref,omitempty"`
	SourceCommit     string                  `json:"source_commit,omitempty"`
	SourceSubpath    string                  `json:"source_subpath,omitempty"`
	SourceRepoURL    string                  `json:"source_repo_url,omitempty"`
	Manager          string                  `json:"manager,omitempty"`
	ConfigPath       string                  `json:"config_path,omitempty"`
	LogSource        string                  `json:"log_source,omitempty"`
	ReadOnly         bool                    `json:"readonly,omitempty"`
	LegacySource     string                  `json:"legacy_source,omitempty"`
	DuplicateWarning string                  `json:"duplicate_warning,omitempty"`
	RegisteredForge  bool                    `json:"registered_forge,omitempty"`
	Capabilities     LocalPluginCapabilities `json:"capabilities"`
	ConfigSchema     []LocalPluginField      `json:"config_schema,omitempty"`
	UpdatedAt        string                  `json:"updated_at,omitempty"`
	LatestVersion    string                  `json:"latest_version,omitempty"`
	UpdateAvailable  bool                    `json:"update_available,omitempty"`
	UpdateCheckError string                  `json:"update_check_error,omitempty"`

	MessageActions []LocalPluginMessageAction `json:"message_actions,omitempty"`
}

type LocalPluginLoadError struct {
	ID    string `json:"id,omitempty"`
	Path  string `json:"path"`
	Error string `json:"error"`
}

type LocalPluginsSummary struct {
	Total           int  `json:"total"`
	Running         int  `json:"running"`
	Stopped         int  `json:"stopped"`
	Error           int  `json:"error"`
	UpdateAvailable int  `json:"update_available,omitempty"`
	SafeAutoUpdate  bool `json:"safe_auto_update,omitempty"`
}

type LocalPluginsListResponse struct {
	Plugins        []LocalPluginView      `json:"plugins"`
	Errors         []LocalPluginLoadError `json:"errors"`
	Summary        LocalPluginsSummary    `json:"summary"`
	SafeAutoUpdate bool                   `json:"safe_auto_update"`
}

type LocalPluginConfigResponse struct {
	Schema     []LocalPluginField `json:"schema"`
	Values     map[string]any     `json:"values"`
	SecretSet  map[string]bool    `json:"secret_set"`
	ConfigPath string             `json:"config_path"`
}

type LocalPluginConfigSaveRequest struct {
	Values       map[string]any    `json:"values"`
	Secrets      map[string]string `json:"secrets"`
	ClearSecrets []string          `json:"clear_secrets"`
	ApplyRestart bool              `json:"apply_restart"`
}

type LocalPluginLogsResponse struct {
	Lines     []string `json:"lines"`
	Source    string   `json:"source"`
	Truncated bool     `json:"truncated"`
	UpdatedAt string   `json:"updated_at"`
}

// LocalPluginCheckItem is one check outcome emitted by compatibility, validate, or doctor.
type LocalPluginCheckItem struct {
	Name    string `json:"name"`
	Status  string `json:"status"` // "ok" | "warn" | "fail"
	Message string `json:"message"`
}

// LocalPluginCompatCheck summarizes version and host prerequisite checks for a manifest.
type LocalPluginCompatCheck struct {
	Compatible    bool                   `json:"compatible"`
	CalicoVersion string                 `json:"calico_version,omitempty"`
	OS            string                 `json:"os,omitempty"`
	Checks        []LocalPluginCheckItem `json:"checks,omitempty"`
}

// LocalPluginUpdateDiffChange describes one security-relevant change between old and new plugin.json.
type LocalPluginUpdateDiffChange struct {
	Category string   `json:"category"` // "command_added" | "command_changed" | "command_removed" | "permission_escalated" | "permission_changed" | "web_url_added" | "web_url_changed" | "web_url_removed" | "sidebar_url_added" | "sidebar_url_changed" | "sidebar_url_removed"
	Field    string   `json:"field"`
	Severity string   `json:"severity"` // "high" | "medium" | "info"
	Summary  string   `json:"summary"`
	Before   []string `json:"before,omitempty"`
	After    []string `json:"after,omitempty"`
}

// LocalPluginUpdateDiff summarizes command and permission diffs between installed and candidate manifests.
type LocalPluginUpdateDiff struct {
	HasChanges           bool                          `json:"has_changes"`
	RequiresConfirmation bool                          `json:"requires_confirmation"`
	Changes              []LocalPluginUpdateDiffChange `json:"changes,omitempty"`
}

type LocalPluginDoctorReport struct {
	ID         string                 `json:"id"`
	Name       string                 `json:"name"`
	Kind       string                 `json:"kind"`
	Version    string                 `json:"version"`
	InstallDir string                 `json:"install_dir,omitempty"`
	ReadOnly   bool                   `json:"readonly,omitempty"`
	Healthy    bool                   `json:"healthy"`
	Checks     []LocalPluginCheckItem `json:"checks"`
}

type LocalPluginDoctorResponse struct {
	CalicoVersion string                    `json:"calico_version"`
	OS            string                    `json:"os"`
	Reports       []LocalPluginDoctorReport `json:"reports"`
	Errors        []LocalPluginLoadError    `json:"errors,omitempty"`
	Healthy       bool                      `json:"healthy"`
}

type LocalPluginValidateResult struct {
	Dir           string                 `json:"dir"`
	ManifestPath  string                 `json:"manifest_path"`
	ID            string                 `json:"id,omitempty"`
	Name          string                 `json:"name,omitempty"`
	Kind          string                 `json:"kind,omitempty"`
	Version       string                 `json:"version,omitempty"`
	SchemaVersion int                    `json:"schema_version,omitempty"`
	Valid         bool                   `json:"valid"`
	Strict        bool                   `json:"strict"`
	Checks        []LocalPluginCheckItem `json:"checks"`
}

type LocalPluginPreviewManifest struct {
	SchemaVersion    int                     `json:"schema_version,omitempty"`
	ID               string                  `json:"id"`
	Name             string                  `json:"name"`
	Subtitle         string                  `json:"subtitle,omitempty"`
	Description      string                  `json:"description"`
	Kind             string                  `json:"kind"`
	Version          string                  `json:"version"`
	MinCalicoVersion string                  `json:"min_calico_version,omitempty"`
	Icon             string                  `json:"icon"`
	Author           string                  `json:"author,omitempty"`
	License          string                  `json:"license,omitempty"`
	Repository       string                  `json:"repository,omitempty"`
	WebURL           string                  `json:"web_url,omitempty"`
	Sidebar          *LocalPluginSidebar     `json:"sidebar,omitempty"`
	Requires         *LocalPluginRequires    `json:"requires,omitempty"`
	Permissions      *LocalPluginPermissions `json:"permissions,omitempty"`
	Compat           *LocalPluginCompatCheck `json:"compat,omitempty"`
	Diff             *LocalPluginUpdateDiff  `json:"diff,omitempty"`
	TargetDir        string                  `json:"target_dir"`
	AlreadyInstalled bool                    `json:"already_installed"`
	ExistingVersion  string                  `json:"existing_version,omitempty"`
	ManifestSHA256   string                  `json:"manifest_sha256"`
	Commands         map[string][]string     `json:"commands"`
	ConfigSchema     []LocalPluginField      `json:"config_schema,omitempty"`
}

type LocalPluginPreviewResponse struct {
	PreviewToken string                       `json:"preview_token"`
	SourceType   string                       `json:"source_type"`
	ResolvedRef  string                       `json:"resolved_ref,omitempty"`
	Commit       string                       `json:"commit,omitempty"`
	Plugins      []LocalPluginPreviewManifest `json:"plugins"`
}

type LocalPluginInstallRequest struct {
	PreviewToken string   `json:"preview_token"`
	SelectedIDs  []string `json:"selected_ids"`
}

type LocalPluginUpdateRequest struct {
	DryRun       bool   `json:"dry_run"`
	PreviewToken string `json:"preview_token"`
	Source       string `json:"source,omitempty"`
	Ref          string `json:"ref,omitempty"`
	NoRestart    bool   `json:"no_restart,omitempty"`
}

type LocalPluginUpdateResponse struct {
	HasUpdate       bool                        `json:"has_update"`
	PreviousVersion string                      `json:"previous_version,omitempty"`
	CurrentVersion  string                      `json:"current_version"`
	LatestVersion   string                      `json:"latest_version"`
	PreviousCommit  string                      `json:"previous_commit,omitempty"`
	CurrentCommit   string                      `json:"current_commit,omitempty"`
	LatestCommit    string                      `json:"latest_commit,omitempty"`
	Source          string                      `json:"source,omitempty"`
	SourceType      string                      `json:"source_type,omitempty"`
	Ref             string                      `json:"ref,omitempty"`
	Restarted       bool                        `json:"restarted,omitempty"`
	PreviewToken    string                      `json:"preview_token,omitempty"`
	Manifest        *LocalPluginPreviewManifest `json:"manifest,omitempty"`
	Diff            *LocalPluginUpdateDiff      `json:"diff,omitempty"`
	Plugin          *LocalPluginView            `json:"plugin,omitempty"`
	Output          string                      `json:"output,omitempty"`
}

type LocalPluginBatchUpdateRequest struct {
	DryRun       bool     `json:"dry_run,omitempty"`
	PreviewToken string   `json:"preview_token,omitempty"`
	SelectedIDs  []string `json:"selected_ids,omitempty"`
	NoRestart    bool     `json:"no_restart,omitempty"`
}

type LocalPluginBatchUpdateItem struct {
	ID             string                      `json:"id"`
	Name           string                      `json:"name,omitempty"`
	Kind           string                      `json:"kind,omitempty"`
	Status         string                      `json:"status"` // "update_available" | "updated" | "up_to_date" | "skipped" | "failed"
	HasUpdate      bool                        `json:"has_update,omitempty"`
	CurrentVersion string                      `json:"current_version,omitempty"`
	LatestVersion  string                      `json:"latest_version,omitempty"`
	CurrentCommit  string                      `json:"current_commit,omitempty"`
	LatestCommit   string                      `json:"latest_commit,omitempty"`
	Source         string                      `json:"source,omitempty"`
	SourceType     string                      `json:"source_type,omitempty"`
	Ref            string                      `json:"ref,omitempty"`
	Subpath        string                      `json:"subpath,omitempty"`
	SkipReason     string                      `json:"skip_reason,omitempty"`
	Error          string                      `json:"error,omitempty"`
	Restarted      bool                        `json:"restarted,omitempty"`
	Manifest       *LocalPluginPreviewManifest `json:"manifest,omitempty"`
	Diff           *LocalPluginUpdateDiff      `json:"diff,omitempty"`
	Plugin         *LocalPluginView            `json:"plugin,omitempty"`
	Output         string                      `json:"output,omitempty"`
}

type LocalPluginBatchUpdateSummary struct {
	Total           int `json:"total"`
	UpdateAvailable int `json:"update_available"`
	Updated         int `json:"updated"`
	UpToDate        int `json:"up_to_date"`
	Skipped         int `json:"skipped"`
	Failed          int `json:"failed"`
}

type LocalPluginBatchUpdateResponse struct {
	DryRun               bool                          `json:"dry_run"`
	PreviewToken         string                        `json:"preview_token,omitempty"`
	RequiresConfirmation bool                          `json:"requires_confirmation,omitempty"`
	Items                []LocalPluginBatchUpdateItem  `json:"items"`
	Errors               []LocalPluginLoadError        `json:"errors,omitempty"`
	Summary              LocalPluginBatchUpdateSummary `json:"summary"`
}

// ---------------------------------------------------------------- Internal record types

type discoveredLocalPlugin struct {
	id               string
	dir              string // ~/.calico/plugins/<id>
	resolvedDir      string // symlink-resolved dir
	manifestPath     string
	manifest         LocalPluginManifest
	meta             LocalPluginMeta
	isSymlink        bool
	readOnly         bool
	legacySource     string
	legacyProvider   *gitforge.CLIProvider
	legacyAgent      *AgentPluginSpec
	duplicateWarning string
	permError        string
}

type cachedPluginProbe struct {
	at                  time.Time
	state               string
	rawState            string
	enabled             bool
	summary             string
	errMsg              string
	pid                 int
	uptimeSec           int64
	version             string
	webURL              string
	sidebar             *LocalPluginSidebar
	messageActions      []LocalPluginMessageAction
	timedOut            bool
	hasExplicitErrJSON  bool
	consecutiveTimeouts int
	agentKind           string
	quotaKind           string
	quotaAgentKinds     []string
	quota               *PluginQuotaPayload
	contextWindow       int
	autoCompactWindow   int
}

type pluginProbeFlight struct {
	done     chan struct{}
	forced   bool
	swr      bool
	selfHeal bool
	res      cachedPluginProbe
}

type pluginSelfHeal struct {
	cancel context.CancelFunc
}

type stagedPreviewItem struct {
	id              string
	srcDir          string
	subpath         string
	subpathTreeHash string
	subpathDirty    bool
	manifestPath    string
	manifestSHA256  string
	manifest        LocalPluginManifest
}

type pendingPluginPreview struct {
	token      string
	source     string
	sourceType string
	repoURL    string
	ref        string
	commit     string
	tempDir    string // non-empty if Hub created a temp clone dir to clean up
	createdAt  time.Time
	forPlugin  string // non-empty if bound to a specific plugin update
	items      map[string]*stagedPreviewItem
}

type stagedSourceResult struct {
	source      string
	sourceType  string
	repoURL     string
	repoSubpath string
	resolvedDir string
	tempDir     string
	resolvedRef string
	commit      string
	isGitRepo   bool
}

type pendingBatchUpdatePreview struct {
	token         string
	createdAt     time.Time
	sources       map[string]*stagedSourceResult
	items         []LocalPluginBatchUpdateItem
	loadErrors    []LocalPluginLoadError
	sourceKeyByID map[string]string
	stagedByID    map[string]*stagedPreviewItem
}

func (b *pendingBatchUpdatePreview) cleanupTempDirs() {
	if b == nil {
		return
	}
	for _, src := range b.sources {
		if src != nil && src.tempDir != "" {
			_ = os.RemoveAll(src.tempDir)
			src.tempDir = ""
		}
	}
}

// ---------------------------------------------------------------- Manager

type LocalPluginManager struct {
	calicoDir    string
	home         string
	secrets      *SecretStore
	integrations *IntegrationManager
	onChange     func()

	mu                  sync.Mutex
	pluginLocks         map[string]*sync.Mutex
	probeCache          map[string]cachedPluginProbe
	probeFlights        map[string]*pluginProbeFlight
	probeGen            map[string]uint64
	globalProbeGen      uint64
	probeTTL            time.Duration
	probeRetryBackoff   time.Duration
	probeSem            chan struct{}
	swrProbeSem         chan struct{}
	selfHeals           map[string]*pluginSelfHeal
	selfHealSchedule    []time.Duration
	selfHealJitter      float64
	selfHealMaxAttempts int
	bgCtx               context.Context
	bgCancel            context.CancelFunc
	bgWG                sync.WaitGroup
	stopped             bool
	previews            map[string]*pendingPluginPreview
	batchPreviews       map[string]*pendingBatchUpdatePreview
	lastSummary         LocalPluginsSummary
	hasSummary          bool

	// Periodic read-only update check cache & configuration.
	updateCache         map[string]cachedPluginUpdate
	updateCheckInFlight bool
	updateWakeCh        chan struct{}
	updateCatalogCache  cachedPluginCatalog
	updateCatalogURL    string
	updateCheckInterval time.Duration
	updateInitialDelay  time.Duration
	updateCacheTTL      time.Duration
	updateCheckTimeout  time.Duration
	updateBackoffBase   time.Duration
	updateBackoffMax    time.Duration
	updateDisabled      bool
	nowFn               func() time.Time
	fetchCatalogFn      func(ctx context.Context, catalogURL string) (map[string]pluginCatalogEntry, error)

	// Optional callbacks into Hub runtime state.
	defaultWebPluginFn func() string
	safeAutoUpdateFn   func() bool
	hasActiveWorkersFn func() bool

	// Optional per-manager overrides for deterministic unit tests.
	runGitFn   func(ctx context.Context, cwd string, args ...string) (string, error)
	runProbeFn func(ctx context.Context, it *discoveredLocalPlugin) cachedPluginProbe
}

func inferHomeForCalicoDir(calicoDir string) string {
	if clean := filepath.Clean(strings.TrimSpace(calicoDir)); clean != "" && filepath.Base(clean) == ".calico" {
		if dir := filepath.Dir(clean); dir != "" && dir != "." {
			return dir
		}
	}
	home, _ := os.UserHomeDir()
	return home
}

func newLocalPluginManager(calicoDir, home string, secrets *SecretStore, integrations *IntegrationManager, onChange func()) *LocalPluginManager {
	if home == "" {
		home = inferHomeForCalicoDir(calicoDir)
	}
	return &LocalPluginManager{
		calicoDir:      calicoDir,
		home:           home,
		secrets:        secrets,
		integrations:   integrations,
		onChange:       onChange,
		pluginLocks:    map[string]*sync.Mutex{},
		probeCache:     map[string]cachedPluginProbe{},
		probeFlights:   map[string]*pluginProbeFlight{},
		probeGen:       map[string]uint64{},
		probeSem:       make(chan struct{}, localPluginProbeConcurrency),
		swrProbeSem:    make(chan struct{}, localPluginSWRProbeConcurrency),
		selfHeals:      map[string]*pluginSelfHeal{},
		selfHealJitter: 0.25,
		previews:       map[string]*pendingPluginPreview{},
		batchPreviews:  map[string]*pendingBatchUpdatePreview{},
		updateCache:    map[string]cachedPluginUpdate{},
	}
}

func (m *LocalPluginManager) ensureProbeStateLocked() {
	if m.probeCache == nil {
		m.probeCache = map[string]cachedPluginProbe{}
	}
	if m.probeFlights == nil {
		m.probeFlights = map[string]*pluginProbeFlight{}
	}
	if m.probeGen == nil {
		m.probeGen = map[string]uint64{}
	}
	if m.probeSem == nil {
		m.probeSem = make(chan struct{}, localPluginProbeConcurrency)
	}
	if m.swrProbeSem == nil {
		m.swrProbeSem = make(chan struct{}, localPluginSWRProbeConcurrency)
	}
	if m.selfHeals == nil {
		m.selfHeals = map[string]*pluginSelfHeal{}
	}
}

func (m *LocalPluginManager) effectiveProbeTTL() time.Duration {
	m.mu.Lock()
	ttl := m.probeTTL
	m.mu.Unlock()
	if ttl > 0 {
		return ttl
	}
	return localPluginProbeCacheTTL
}

func (m *LocalPluginManager) effectiveForceRetryBackoff() time.Duration {
	m.mu.Lock()
	d := m.probeRetryBackoff
	m.mu.Unlock()
	if d > 0 {
		return d
	}
	if d < 0 {
		return 0
	}
	return localPluginForceRetryBackoff
}

func (m *LocalPluginManager) backgroundCtxLocked() context.Context {
	if m.bgCtx != nil {
		return m.bgCtx
	}
	return context.Background()
}

func (m *LocalPluginManager) currentProbeGenLocked(id string) uint64 {
	return m.globalProbeGen + m.probeGen[id]
}

// StartWarmup binds the Hub lifecycle context for async SWR refreshes, warms the
// probe cache, and asynchronously starts any opt-in auto-start service plugins
// without blocking Hub startup or shutdown.
func (m *LocalPluginManager) StartWarmup(ctx context.Context) {
	if m == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	bgCtx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.cancelAllSelfHealsLocked()
	if m.bgCancel != nil {
		m.bgCancel()
	}
	m.bgCtx = bgCtx
	m.bgCancel = cancel
	m.mu.Unlock()
	if bgCtx.Err() != nil {
		return
	}
	m.bgWG.Add(1)
	go func() {
		defer m.bgWG.Done()
		cleanupStalePluginPreviewDirs(os.TempDir(), localPluginPreviewStaleTTL, time.Now())
		warmCtx, warmCancel := context.WithTimeout(bgCtx, localPluginStatusMaxTimeout+10*time.Second)
		resp := m.List(warmCtx, false)
		warmCancel()
		if bgCtx.Err() != nil {
			return
		}
		m.autoStartServices(bgCtx, resp.Plugins)
	}()
	if !m.isPeriodicUpdateDisabled() {
		m.bgWG.Add(1)
		go m.runPeriodicUpdateLoop(bgCtx)
	}
}

func (m *LocalPluginManager) configuredDefaultWebPlugin() string {
	if m == nil || m.defaultWebPluginFn == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(m.defaultWebPluginFn()))
}

func (m *LocalPluginManager) safeAutoUpdateEnabled() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	fn := m.safeAutoUpdateFn
	m.mu.Unlock()
	if fn == nil {
		return false
	}
	return fn()
}

func (m *LocalPluginManager) hasActiveWorkers() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	fn := m.hasActiveWorkersFn
	m.mu.Unlock()
	if fn == nil {
		return false
	}
	return fn()
}

func (m *LocalPluginManager) autoStartServices(ctx context.Context, probed []LocalPluginView) {
	if m == nil || ctx.Err() != nil {
		return
	}
	defaultWeb := m.configuredDefaultWebPlugin()
	items, _ := m.discover()
	if len(items) == 0 {
		return
	}
	runningByID := make(map[string]bool, len(probed))
	for _, v := range probed {
		if v.State == "connected" {
			runningByID[v.ID] = true
		}
	}
	candidates := make([]*discoveredLocalPlugin, 0)
	for _, it := range items {
		if it.readOnly || it.permError != "" || it.meta.Disabled || it.manifest.Kind != "service" {
			continue
		}
		if !it.meta.AutoStart && (defaultWeb == "" || it.id != defaultWeb) {
			continue
		}
		_, startCmd, _, _, _ := m.effectiveCommands(&it.manifest)
		if len(startCmd) == 0 {
			continue
		}
		if runningByID[it.id] {
			continue
		}
		candidates = append(candidates, it)
	}
	if len(candidates) == 0 {
		return
	}

	const maxAutoStartConcurrency = 4
	sem := make(chan struct{}, maxAutoStartConcurrency)
	var wg sync.WaitGroup
	var mu sync.Mutex
	startedAny := false

	for _, cand := range candidates {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			lk := m.lockFor(id)
			lk.Lock()
			defer lk.Unlock()
			if ctx.Err() != nil {
				return
			}
			cur, err := m.findByID(id)
			if err != nil || cur.readOnly || cur.permError != "" || cur.meta.Disabled || cur.manifest.Kind != "service" {
				return
			}
			curDefaultWeb := m.configuredDefaultWebPlugin()
			if !cur.meta.AutoStart && (curDefaultWeb == "" || cur.id != curDefaultWeb) {
				return
			}
			_, startCmd, _, _, _ := m.effectiveCommands(&cur.manifest)
			if len(startCmd) == 0 {
				return
			}
			_, stderr, _, rerr := m.runPluginCmd(ctx, cur, startCmd, localPluginActionTimeout, nil)
			if rerr != nil && ctx.Err() == nil {
				errTxt := firstRedactedLine(m.secrets, stderr, 180)
				if errTxt == "" {
					errTxt = redactPluginText(m.secrets, rerr.Error())
				}
				log.Printf("plugin auto-start %s: %s", cur.id, errTxt)
			}
			m.invalidateCache(cur.id)
			if ctx.Err() == nil {
				probeCtx, probeCancel := context.WithTimeout(ctx, effectiveStatusTimeout(&cur.manifest)+2*time.Second)
				m.probeOne(probeCtx, cur, true)
				probeCancel()
				mu.Lock()
				startedAny = true
				mu.Unlock()
			}
		}(cand.id)
	}
	wg.Wait()
	if startedAny && ctx.Err() == nil {
		m.refreshSummaryIfChanged()
	}
}

// Stop cancels in-flight background warmup/SWR/self-heal probes and waits up to timeout.
func (m *LocalPluginManager) Stop(timeout time.Duration) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.stopped = true
	m.cancelAllSelfHealsLocked()
	m.cleanupAllPreviewsLocked()
	cancel := m.bgCancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if timeout <= 0 {
		m.bgWG.Wait()
		return
	}
	done := make(chan struct{})
	go func() {
		m.bgWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

func (m *LocalPluginManager) lockFor(id string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	lk := m.pluginLocks[id]
	if lk == nil {
		lk = &sync.Mutex{}
		m.pluginLocks[id] = lk
	}
	return lk
}

func (m *LocalPluginManager) pluginsRoot() string {
	return filepath.Join(m.calicoDir, "plugins")
}

func (m *LocalPluginManager) configBackupsRoot() string {
	return filepath.Join(m.pluginsRoot(), ".config-backups")
}

func (m *LocalPluginManager) secretNamespace(id string) string {
	return "plugin:" + id
}

func displayPathInHome(home, p string) string {
	if p == "" {
		return ""
	}
	clean := filepath.Clean(p)
	if home != "" {
		h := filepath.Clean(home)
		if clean == h {
			return "~"
		}
		if strings.HasPrefix(clean, h+string(os.PathSeparator)) {
			return "~" + clean[len(h):]
		}
		if hEval, err := filepath.EvalSymlinks(h); err == nil {
			hEval = filepath.Clean(hEval)
			if hEval != h {
				if clean == hEval {
					return "~"
				}
				if strings.HasPrefix(clean, hEval+string(os.PathSeparator)) {
					return "~" + clean[len(hEval):]
				}
			}
		}
	}
	return clean
}

func (m *LocalPluginManager) displayPath(p string) string {
	return displayPathInHome(m.home, p)
}

func (m *LocalPluginManager) notifyChanged() {
	if m.onChange != nil {
		m.onChange()
	}
}

func (m *LocalPluginManager) invalidateCache(id string) {
	m.mu.Lock()
	m.ensureProbeStateLocked()
	if id == "" {
		m.probeCache = map[string]cachedPluginProbe{}
		m.probeFlights = map[string]*pluginProbeFlight{}
		m.globalProbeGen++
		m.cancelAllSelfHealsLocked()
	} else {
		delete(m.probeCache, id)
		delete(m.probeFlights, id)
		m.probeGen[id]++
		m.cancelSelfHealLocked(id)
	}
	m.mu.Unlock()
}

// Summary returns the cached local plugin counts without blocking on subprocesses.
// Used by GET /api/super & SSE ticks so the sidebar badge reacts without polling.
func (m *LocalPluginManager) Summary() LocalPluginsSummary {
	if m == nil {
		return LocalPluginsSummary{}
	}
	m.mu.Lock()
	if m.hasSummary {
		s := m.lastSummary
		m.mu.Unlock()
		return s
	}
	m.mu.Unlock()

	// Fast filesystem-only count before first full List().
	items, errs := m.discover()
	var s LocalPluginsSummary
	s.Total = len(items)
	s.SafeAutoUpdate = m.safeAutoUpdateEnabled()
	for _, it := range items {
		if it.permError != "" {
			s.Error++
		}
	}
	s.Error += len(errs)
	return s
}

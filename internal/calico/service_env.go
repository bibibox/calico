package calico

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// #t17134: background services (systemd --user units and launchd plists)
// must inherit the proxy environment of the terminal that installs/updates
// Calico or runs `calico service sync-env`. Otherwise login/OAuth confirmation
// cards appear because the engine's sign-in round-trip cannot reach the
// network through the proxy the user's shell already uses.
//
// The sync command is deliberately non-destructive:
//   - Linux writes a systemd drop-in (calico-<svc>.service.d/10-calico-proxy-env.conf)
//     that adds Environment lines. Drop-ins apply to both file units and
//     transient units (e.g. a unit created with `systemd-run` carrying custom
//     ExecStart arguments), and systemd merges Environment= lines instead of
//     replacing the unit, so custom configuration is preserved.
//   - macOS surgically merges the EnvironmentVariables dict of the existing
//     plist, preserving PATH and every other key.
//
// docs/install.sh implements the same capture at install/service-update time
// (regenerating the owned unit/plist); this file is the one-click refresh path
// and the shared, unit-tested semantics.

// proxyEnvNames is the canonical set of proxy variables captured from the
// invoking terminal. Both cases are supported because different tools and
// platforms read different spellings.
var proxyEnvNames = []string{
	"http_proxy", "HTTP_PROXY",
	"https_proxy", "HTTPS_PROXY",
	"all_proxy", "ALL_PROXY",
	"no_proxy", "NO_PROXY",
}

// proxyEndpointNames are the variables that actually route traffic. The
// no_proxy pair is only written when at least one endpoint proxy is set.
var proxyEndpointNames = []string{
	"http_proxy", "HTTP_PROXY",
	"https_proxy", "HTTPS_PROXY",
	"all_proxy", "ALL_PROXY",
}

// loopbackNoProxy is always merged into no_proxy so hub<->node and loopback
// traffic (local UI, loopback SSO, local socket HTTP) is never sent through
// an upstream proxy.
var loopbackNoProxy = []string{"127.0.0.1", "localhost", "::1"}

// proxyDropinName is the managed systemd drop-in file name. The "10-" prefix
// keeps it early among drop-ins; the file is fully owned by this command and
// safe to delete to roll back.
const proxyDropinName = "10-calico-proxy-env.conf"

// envKV is one KEY=VALUE environment entry in output order.
type envKV struct {
	Key   string
	Value string
}

// mergeNoProxyList merges comma-separated no_proxy entries from the given raw
// values, trimming whitespace, dropping empties and deduplicating
// case-insensitively while preserving first-seen spelling and order. The
// loopback trio is always appended; repeated runs produce the same string.
func mergeNoProxyList(raw ...string) string {
	seen := map[string]bool{}
	var out []string
	add := func(entry string) {
		e := strings.TrimSpace(entry)
		if e == "" {
			return
		}
		key := strings.ToLower(e)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, e)
	}
	for _, r := range raw {
		for _, e := range strings.Split(r, ",") {
			add(e)
		}
	}
	for _, lb := range loopbackNoProxy {
		add(lb)
	}
	return strings.Join(out, ",")
}

// envMap turns an os.Environ-style list (KEY=VALUE) into a map.
func envMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		m[k] = v
	}
	return m
}

// collectProxyEnv returns every non-empty canonical proxy variable in env, in
// canonical name order. It is the raw capture used by callers that want all
// eight names (tests/contracts); service writes go through
// buildServiceProxyKVs which applies the loopback guard.
func collectProxyEnv(env []string) []envKV {
	m := envMap(env)
	var out []envKV
	for _, k := range proxyEnvNames {
		if v := strings.TrimSpace(m[k]); v != "" {
			out = append(out, envKV{Key: k, Value: v})
		}
	}
	return out
}

// buildServiceProxyKVs returns the environment entries to persist into a
// service unit/plist. When any endpoint proxy (http/https/all_proxy, either
// case) is non-empty, all non-empty endpoint variables are emitted and BOTH
// no_proxy spellings are set to the merged list built from the existing
// no_proxy and NO_PROXY values plus the loopback trio. Returns nil when no
// endpoint proxy is configured (nothing to sync).
func buildServiceProxyKVs(env []string) []envKV {
	m := envMap(env)
	hasEndpoint := false
	for _, k := range proxyEndpointNames {
		if strings.TrimSpace(m[k]) != "" {
			hasEndpoint = true
			break
		}
	}
	if !hasEndpoint {
		return nil
	}
	var kvs []envKV
	for _, k := range proxyEndpointNames {
		if v := strings.TrimSpace(m[k]); v != "" {
			kvs = append(kvs, envKV{Key: k, Value: v})
		}
	}
	np := mergeNoProxyList(m["no_proxy"], m["NO_PROXY"])
	kvs = append(kvs,
		envKV{Key: "no_proxy", Value: np},
		envKV{Key: "NO_PROXY", Value: np},
	)
	return kvs
}

// escapeSystemdEnvValue escapes a value for use inside
// Environment="KEY=VALUE" in a systemd unit or drop-in. It mirrors
// systemd_env_val in docs/install.sh (strip CR/LF, escape backslash, quote
// and percent).
func escapeSystemdEnvValue(v string) string {
	v = strings.ReplaceAll(v, "\r", "")
	v = strings.ReplaceAll(v, "\n", "")
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	v = strings.ReplaceAll(v, `%`, `%%`)
	return v
}

// renderSystemdProxyDropin renders the managed drop-in body. Only Environment
// lines are emitted; the main unit is untouched.
func renderSystemdProxyDropin(kvs []envKV) string {
	var b strings.Builder
	b.WriteString("# Managed by `calico service sync-env`.\n")
	b.WriteString("# Proxy environment captured from the terminal that ran the command.\n")
	b.WriteString("# This drop-in only adds Environment lines; the main unit and its\n")
	b.WriteString("# ExecStart and other custom configuration are never modified.\n")
	b.WriteString("# Remove this file and run `systemctl --user daemon-reload` to roll back.\n")
	b.WriteString("[Service]\n")
	for _, kv := range kvs {
		fmt.Fprintf(&b, "Environment=\"%s=%s\"\n", kv.Key, escapeSystemdEnvValue(kv.Value))
	}
	return b.String()
}

// xmlEscapePlist escapes text for a plist <string> body (same rule as xml()
// in docs/install.sh).
func xmlEscapePlist(s string) string {
	s = strings.ReplaceAll(s, `&`, `&amp;`)
	s = strings.ReplaceAll(s, `<`, `&lt;`)
	s = strings.ReplaceAll(s, `>`, `&gt;`)
	return s
}

var (
	plistEnvKeyRe        = regexp.MustCompile(`<key>\s*EnvironmentVariables\s*</key>`)
	plistDictTokenRe     = regexp.MustCompile(`<dict>|</dict>`)
	plistPairRe          = regexp.MustCompile(`(?s)<!--.*?-->|[ \t]*<key>\s*([^<]+?)\s*</key>\s*(?:<string>.*?</string>|<string\s*/>)[ \t]*\r?\n?`)
	plistWorkingDirKeyRe = regexp.MustCompile(`(?s)(<key>\s*WorkingDirectory\s*</key>\s*<string>)(.*?)(</string>)`)
)

func unescapePlistXML(s string) string {
	r := strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'")
	return r.Replace(strings.TrimSpace(s))
}

// sameDarwinHomePath reports whether raw refers to home (including "~",
// trailing slashes, or symlink-resolved home such as /var vs /private/var).
func sameDarwinHomePath(raw, home string) bool {
	home = strings.TrimSpace(home)
	if home == "" {
		return false
	}
	raw = strings.TrimSpace(raw)
	if raw == "~" || raw == "~/" {
		return true
	}
	if raw == "" {
		return false
	}
	cleanRaw := filepath.Clean(raw)
	cleanHome := filepath.Clean(home)
	if cleanRaw == cleanHome {
		return true
	}
	if rh, err := filepath.EvalSymlinks(cleanHome); err == nil && rh != "" {
		if cleanRaw == filepath.Clean(rh) {
			return true
		}
	}
	if rr, err := filepath.EvalSymlinks(cleanRaw); err == nil && rr != "" {
		cleanRR := filepath.Clean(rr)
		if cleanRR == cleanHome {
			return true
		}
		if rh, err := filepath.EvalSymlinks(cleanHome); err == nil && rh != "" && cleanRR == filepath.Clean(rh) {
			return true
		}
	}
	return false
}

// narrowDarwinPlistWorkingDirectory surgically rewrites a legacy launchd
// plist's <key>WorkingDirectory</key><string>...</string> from $HOME (or "~")
// to targetWorkDir (typically $HOME/.calico). Every other key, custom
// WorkingDirectory, and surrounding XML formatting remain untouched.
func narrowDarwinPlistWorkingDirectory(plist, home, targetWorkDir string) (string, bool) {
	home = strings.TrimSpace(home)
	targetWorkDir = strings.TrimSpace(targetWorkDir)
	if home == "" || targetWorkDir == "" || sameDarwinHomePath(targetWorkDir, home) {
		return plist, false
	}
	targetClean := filepath.Clean(targetWorkDir)
	m := plistWorkingDirKeyRe.FindStringSubmatchIndex(plist)
	if m == nil {
		return plist, false
	}
	cur := unescapePlistXML(plist[m[4]:m[5]])
	if !sameDarwinHomePath(cur, home) {
		return plist, false
	}
	updated := plist[:m[4]] + xmlEscapePlist(targetClean) + plist[m[5]:]
	return updated, updated != plist
}

// migrateDarwinPlistWorkingDirectoryFile checks plistPath on disk and, when
// its ProgramArguments[0] matches exe (if exe != "") and its WorkingDirectory
// is still $HOME, creates targetWorkDir and atomically rewrites the plist to
// use targetWorkDir.
func migrateDarwinPlistWorkingDirectoryFile(plistPath, exe, home, targetWorkDir string) (bool, error) {
	raw, err := os.ReadFile(plistPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if exe != "" {
		if svcBin := parsePlistProgram(raw); svcBin != "" && !sameExecutablePath(svcBin, exe) {
			return false, nil
		}
	}
	updated, changed := narrowDarwinPlistWorkingDirectory(string(raw), home, targetWorkDir)
	if !changed {
		return false, nil
	}
	if err := os.MkdirAll(targetWorkDir, 0o700); err != nil {
		return false, err
	}
	if err := writeFileAtomic(plistPath, []byte(updated), filePermOr(plistPath, 0o644)); err != nil {
		return false, err
	}
	return true, nil
}

// ensureDarwinDaemonWorkdir protects macOS background daemons (including
// existing installs upgraded in-place via syscall.Exec) from running in $HOME:
//  1. If the process's current working directory is $HOME, chdir into dir
//     (~/.calico) immediately so every child subprocess inherits ~/.calico.
//  2. When running with the standard ~/.calico data dir (non-isolated), repair
//     any legacy WorkingDirectory=$HOME in ~/Library/LaunchAgents/<label>.plist
//     matching the current executable so future launchd restarts stay narrowed.
func ensureDarwinDaemonWorkdir(home, dir, label string, isolated bool) {
	if updateGOOS() != "darwin" || strings.TrimSpace(home) == "" || strings.TrimSpace(dir) == "" {
		return
	}
	if wd, err := os.Getwd(); err == nil && sameDarwinHomePath(wd, home) && !sameDarwinHomePath(dir, home) {
		if err := os.Chdir(dir); err == nil {
			log.Printf("narrowed macOS daemon working directory from %s to %s", wd, dir)
		}
	}
	if isolated || label == "" {
		return
	}
	defaultDir := filepath.Join(filepath.Clean(home), ".calico")
	if filepath.Clean(dir) != defaultDir {
		return
	}
	exe, err := executablePath()
	if err != nil || strings.TrimSpace(exe) == "" {
		return
	}
	plistPath := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
	if migrated, merr := migrateDarwinPlistWorkingDirectoryFile(plistPath, exe, home, defaultDir); merr != nil {
		log.Printf("narrow launchd WorkingDirectory in %s: %v", plistPath, merr)
	} else if migrated {
		log.Printf("narrowed launchd WorkingDirectory in %s to %s", plistPath, defaultDir)
	}
}

// matchPlistDictEnd returns the [start,end) byte range of the closing
// </dict> that matches the <dict> opening at openStart (depth-scanned so
// nested dicts are handled).
func matchPlistDictEnd(plist string, openStart int) (closeStart, closeEnd int, ok bool) {
	depth := 0
	for _, m := range plistDictTokenRe.FindAllStringIndex(plist[openStart:], -1) {
		start := openStart + m[0]
		end := openStart + m[1]
		if plist[start:end] == "<dict>" {
			depth++
		} else {
			depth--
			if depth == 0 {
				return start, end, true
			}
		}
	}
	return 0, 0, false
}

// mergePlistEnvironment surgically updates the EnvironmentVariables dict of a
// launchd plist. Every canonical proxy name (proxyEnvNames, both cases) is
// treated as managed: existing managed pairs are stripped first and the given
// kvs are re-appended in canonical order, so a rerun with a different terminal
// environment both refreshes changed values and drops proxy keys that have
// disappeared (the plist equivalent of re-rendering the systemd drop-in).
// Every other key (PATH, custom variables), non-string values, comments, and
// the rest of the plist are preserved. If the dict is absent, a new
// EnvironmentVariables dict is inserted before the top-level closing tag
// (unless kvs is empty).
func mergePlistEnvironment(plist string, kvs []envKV) (string, error) {
	managed := map[string]bool{}
	for _, name := range proxyEnvNames {
		managed[name] = true
	}
	for _, kv := range kvs {
		managed[kv.Key] = true
	}
	newPairs := ""
	for _, kv := range kvs {
		newPairs += fmt.Sprintf("\n    <key>%s</key><string>%s</string>",
			xmlEscapePlist(kv.Key), xmlEscapePlist(kv.Value))
	}

	loc := plistEnvKeyRe.FindStringIndex(plist)
	if loc == nil {
		if len(kvs) == 0 {
			return plist, nil
		}
		closeIdx := strings.LastIndex(plist, "</dict>")
		if closeIdx < 0 {
			return "", errors.New("plist does not contain a top-level <dict>")
		}
		block := "<key>EnvironmentVariables</key>\n  <dict>" + newPairs + "\n  </dict>\n  "
		return plist[:closeIdx] + block + plist[closeIdx:], nil
	}

	keyEnd := loc[1]
	rel := strings.Index(plist[keyEnd:], "<dict>")
	if rel < 0 {
		return "", errors.New("EnvironmentVariables key is not followed by a <dict>")
	}
	dictStart := keyEnd + rel
	closeStart, _, ok := matchPlistDictEnd(plist, dictStart)
	if !ok {
		return "", errors.New("EnvironmentVariables <dict> is not closed")
	}
	inner := plist[dictStart+len("<dict>") : closeStart]
	var preserved strings.Builder
	last := 0
	removed := 0
	for _, m := range plistPairRe.FindAllStringSubmatchIndex(inner, -1) {
		if m[2] < 0 {
			continue // XML comment: preserve verbatim
		}
		key := strings.TrimSpace(inner[m[2]:m[3]])
		if !managed[key] {
			continue
		}
		preserved.WriteString(inner[last:m[0]])
		last = m[1]
		removed++
	}
	preserved.WriteString(inner[last:])
	if len(kvs) == 0 {
		if removed == 0 {
			return plist, nil
		}
		return plist[:dictStart+len("<dict>")] + preserved.String() + plist[closeStart:], nil
	}
	body := strings.TrimRight(preserved.String(), " \t\r\n") + newPairs + "\n  "
	return plist[:dictStart+len("<dict>")] + body + plist[closeStart:], nil
}

// writeFileAtomic writes data to path via a temp file in the same directory
// and an atomic rename, preserving the requested permission bits.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".calico-sync-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func filePermOr(path string, def os.FileMode) os.FileMode {
	if fi, err := os.Stat(path); err == nil {
		return fi.Mode().Perm()
	}
	return def
}

// serviceTarget describes one calico background service on this machine.
type serviceTarget struct {
	Kind       string // "hub" | "node"
	Unit       string // systemd unit name, e.g. calico-hub
	Label      string // launchd label, e.g. com.calico.hub
	UnitFile   string // managed systemd unit path (may not exist for transient units)
	DropinFile string // managed drop-in path
	PlistFile  string // launchd plist path
}

// serviceSyncOptions are the flags for `calico service sync-env`.
type serviceSyncOptions struct {
	Target    string // auto | hub | node | all
	Clear     bool
	DryRun    bool
	NoRestart bool
}

// Injectable seams so the CLI orchestration can be tested with temp HOME and
// mock systemctl/launchctl on PATH (or swapped runners).
var (
	serviceGOOS    = runtime.GOOS
	serviceHomeDir = os.UserHomeDir
	serviceEnviron = os.Environ
	serviceUID     = func() string { return strconv.Itoa(os.Getuid()) }
	serviceRunCmd  = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, name, args...).CombinedOutput()
	}
)

func printServiceUsage(out io.Writer) {
	fmt.Fprintln(out, "usage: calico service sync-env [--service auto|hub|node|all] [--clear] [--dry-run] [--no-restart]")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Capture this terminal's proxy environment (http_proxy/https_proxy/all_proxy")
	fmt.Fprintln(out, "and uppercase variants) into the background calico service, and ensure")
	fmt.Fprintln(out, "127.0.0.1, localhost and ::1 stay in no_proxy for loopback traffic.")
	fmt.Fprintln(out, "Linux writes a non-destructive systemd drop-in; macOS merges the launchd")
	fmt.Fprintln(out, "plist EnvironmentVariables dict (pass --clear to remove managed proxy keys).")
	fmt.Fprintln(out, "The service is reloaded/restarted unless --no-restart is given.")
}

// cliService implements `calico service ...`. The only action today is
// sync-env; bare `calico service` is a one-click alias for it.
func cliService(args []string) error {
	rest := args
	if len(args) > 0 {
		switch args[0] {
		case "sync-env", "sync_env", "syncenv", "sync":
			rest = args[1:]
		case "help", "-h", "--help":
			printServiceUsage(os.Stdout)
			return nil
		default:
			if strings.HasPrefix(args[0], "-") {
				rest = args // flags may precede the (defaulted) subcommand
			} else {
				return fmt.Errorf("unknown service subcommand %q (supported: sync-env)", args[0])
			}
		}
	}
	fs := flag.NewFlagSet("service sync-env", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	target := fs.String("service", "auto", "target service: auto|hub|node|all")
	clearProxy := fs.Bool("clear", false, "explicitly clear managed proxy environment variables from the service")
	dryRun := fs.Bool("dry-run", false, "print the configuration that would be written without changing files or restarting")
	noRestart := fs.Bool("no-restart", false, "write the configuration but do not reload/restart the service")
	if err := fs.Parse(rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printServiceUsage(os.Stdout)
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	return runServiceSyncEnv(serviceSyncOptions{
		Target:    *target,
		Clear:     *clearProxy,
		DryRun:    *dryRun,
		NoRestart: *noRestart,
	}, serviceEnviron(), os.Stdout)
}

func buildServiceTargets(sel, home, xdgConfig string) ([]serviceTarget, error) {
	var kinds []string
	switch sel {
	case "", "auto":
		kinds = []string{"hub", "node"}
	case "all":
		kinds = []string{"hub", "node"}
	case "hub", "node":
		kinds = []string{sel}
	default:
		return nil, fmt.Errorf("invalid --service %q: want auto, hub, node or all", sel)
	}
	configBase := xdgConfig
	if configBase == "" {
		configBase = filepath.Join(home, ".config")
	}
	unitDir := filepath.Join(configBase, "systemd", "user")
	targets := make([]serviceTarget, 0, len(kinds))
	for _, k := range kinds {
		targets = append(targets, serviceTarget{
			Kind:       k,
			Unit:       "calico-" + k,
			Label:      "com.calico." + k,
			UnitFile:   filepath.Join(unitDir, "calico-"+k+".service"),
			DropinFile: filepath.Join(unitDir, "calico-"+k+".service.d", proxyDropinName),
			PlistFile:  filepath.Join(home, "Library", "LaunchAgents", "com.calico."+k+".plist"),
		})
	}
	return targets, nil
}

// resolveServiceTargets applies auto-detection: only installed/loaded services
// are targeted; when none is found it falls back to calico-hub so the command
// still prepares the configuration for a service installed later.
func resolveServiceTargets(sel, home, xdgConfig string, out io.Writer) ([]serviceTarget, error) {
	targets, err := buildServiceTargets(sel, home, xdgConfig)
	if err != nil {
		return nil, err
	}
	if sel != "" && sel != "auto" {
		return targets, nil
	}
	var present []serviceTarget
	for _, t := range targets {
		if serviceGOOS == "darwin" {
			if darwinPlistPresent(t) {
				present = append(present, t)
			}
		} else if linuxUnitPresent(t) {
			present = append(present, t)
		}
	}
	if len(present) == 0 {
		fmt.Fprintln(out, "未检测到已安装的 calico 后台服务；按 calico-hub 写入配置（安装或重启服务后自动生效）。")
		return targets[:1], nil
	}
	return present, nil
}

// linuxUnitPresent reports whether the systemd user unit exists as a managed
// file, has a managed proxy drop-in, or is currently loaded (covers transient
// units from systemd-run).
func linuxUnitPresent(t serviceTarget) bool {
	if _, err := os.Stat(t.UnitFile); err == nil {
		return true
	}
	if _, err := os.Stat(t.DropinFile); err == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := serviceRunCmd(ctx, "systemctl", "--user", "show", "-p", "LoadState", "--value", t.Unit)
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) == "loaded"
}

func darwinPlistPresent(t serviceTarget) bool {
	if _, err := os.Stat(t.PlistFile); err == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := serviceRunCmd(ctx, "launchctl", "print", fmt.Sprintf("gui/%s/%s", serviceUID(), t.Label))
	return err == nil
}

func runServiceSyncEnv(opts serviceSyncOptions, env []string, out io.Writer) error {
	var kvs []envKV
	if !opts.Clear {
		kvs = buildServiceProxyKVs(env)
		if len(kvs) == 0 {
			fmt.Fprintln(out, "当前终端没有检测到 http_proxy / https_proxy / all_proxy（含大写变体），未修改任何服务配置。")
			fmt.Fprintln(out, "请在已配置代理环境变量的终端里重新运行：calico service sync-env（如需清理旧代理请显式加 --clear）")
			return nil
		}
	}
	home, err := serviceHomeDir()
	if err != nil {
		return err
	}
	targets, err := resolveServiceTargets(opts.Target, home, os.Getenv("XDG_CONFIG_HOME"), out)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return fmt.Errorf("no calico service target resolved for --service %q", opts.Target)
	}
	if !opts.Clear {
		keyNames := make([]string, 0, len(kvs))
		for _, kv := range kvs {
			keyNames = append(keyNames, kv.Key)
		}
		// Real runs print key NAMES and paths only — never proxy values.
		fmt.Fprintf(out, "检测到代理环境变量，将同步 %d 项：%s\n", len(kvs), strings.Join(keyNames, " "))
	}
	for _, t := range targets {
		if serviceGOOS == "darwin" {
			if err := syncDarwinTarget(t, kvs, opts, out); err != nil {
				return err
			}
		} else {
			if err := syncLinuxTarget(t, kvs, opts, out); err != nil {
				return err
			}
		}
	}
	return nil
}

func syncLinuxTarget(t serviceTarget, kvs []envKV, opts serviceSyncOptions, out io.Writer) error {
	if opts.Clear {
		if _, err := os.Stat(t.DropinFile); errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(out, "✓ %s 无需清理（未发现代理 drop-in：%s）\n", t.Unit, t.DropinFile)
			return nil
		} else if err != nil {
			return fmt.Errorf("stat drop-in %s: %w", t.DropinFile, err)
		}
		if opts.DryRun {
			fmt.Fprintf(out, "[dry-run] 将删除代理 drop-in：%s\n", t.DropinFile)
			return nil
		}
		if err := os.Remove(t.DropinFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove drop-in %s: %w", t.DropinFile, err)
		}
		fmt.Fprintf(out, "✓ 已移除 systemd 代理 drop-in：%s\n", t.DropinFile)
	}
	if !opts.Clear {
		rendered := renderSystemdProxyDropin(kvs)
		if opts.DryRun {
			fmt.Fprintf(out, "[dry-run] 将写入 %s：\n%s\n", t.DropinFile, rendered)
			return nil
		}
		if err := writeFileAtomic(t.DropinFile, []byte(rendered), filePermOr(t.DropinFile, 0o644)); err != nil {
			return fmt.Errorf("write drop-in %s: %w", t.DropinFile, err)
		}
		fmt.Fprintf(out, "✓ 已写入 systemd drop-in：%s\n", t.DropinFile)
	}
	if opts.NoRestart {
		fmt.Fprintf(out, "  （--no-restart 未重载；执行 systemctl --user daemon-reload && systemctl --user restart %s 后生效）\n", t.Unit)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	out2, err := serviceRunCmd(ctx, "systemctl", "--user", "daemon-reload")
	cancel()
	if err != nil {
		return fmt.Errorf("systemctl --user daemon-reload failed: %w: %s", err, strings.TrimSpace(string(out2)))
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 30*time.Second)
	out2, err = serviceRunCmd(ctx2, "systemctl", "--user", "restart", t.Unit)
	cancel2()
	if err != nil {
		return fmt.Errorf("systemctl --user restart %s failed: %w: %s", t.Unit, err, strings.TrimSpace(string(out2)))
	}
	verb := "注入"
	if opts.Clear {
		verb = "清理"
	}
	fmt.Fprintf(out, "✓ 已 daemon-reload 并重启 %s，代理环境已%s\n", t.Unit, verb)
	return nil
}

func syncDarwinTarget(t serviceTarget, kvs []envKV, opts serviceSyncOptions, out io.Writer) error {
	raw, err := os.ReadFile(t.PlistFile)
	if err != nil {
		return fmt.Errorf("read launchd plist %s: %w（请先运行安装脚本生成服务）", t.PlistFile, err)
	}
	merged, err := mergePlistEnvironment(string(raw), kvs)
	if err != nil {
		return fmt.Errorf("merge proxy environment into %s: %w", t.PlistFile, err)
	}
	if opts.Clear && merged == string(raw) {
		fmt.Fprintf(out, "✓ %s 无需清理（%s 未包含代理环境变量）\n", t.Label, t.PlistFile)
		return nil
	}
	home, _ := serviceHomeDir()
	narrowedWorkDir := false
	targetWorkDir := ""
	if !opts.Clear && home != "" {
		targetWorkDir = filepath.Join(home, ".calico")
		if narrowed, changed := narrowDarwinPlistWorkingDirectory(merged, home, targetWorkDir); changed {
			merged = narrowed
			narrowedWorkDir = true
		}
	}
	if opts.DryRun {
		if opts.Clear {
			fmt.Fprintf(out, "[dry-run] 将从 %s 清理 EnvironmentVariables 中的代理变量\n", t.PlistFile)
			return nil
		}
		fmt.Fprintf(out, "[dry-run] 将更新 %s 的 EnvironmentVariables：\n", t.PlistFile)
		for _, kv := range kvs {
			fmt.Fprintf(out, "  %s=%s\n", kv.Key, kv.Value)
		}
		if narrowedWorkDir {
			fmt.Fprintf(out, "[dry-run] 同时收窄 WorkingDirectory → %s\n", targetWorkDir)
		}
		return nil
	}
	if narrowedWorkDir {
		if err := os.MkdirAll(targetWorkDir, 0o700); err != nil {
			return fmt.Errorf("create working directory %s: %w", targetWorkDir, err)
		}
	}
	if err := writeFileAtomic(t.PlistFile, []byte(merged), filePermOr(t.PlistFile, 0o644)); err != nil {
		return fmt.Errorf("write plist %s: %w", t.PlistFile, err)
	}
	if opts.Clear {
		fmt.Fprintf(out, "✓ 已从 launchd plist 清理代理变量：%s（其余配置保留）\n", t.PlistFile)
	} else if narrowedWorkDir {
		fmt.Fprintf(out, "✓ 已更新 launchd plist：%s（EnvironmentVariables 已合并，WorkingDirectory 已收窄至 %s，其余配置保留）\n", t.PlistFile, targetWorkDir)
	} else {
		fmt.Fprintf(out, "✓ 已更新 launchd plist：%s（EnvironmentVariables 已合并，其余配置保留）\n", t.PlistFile)
	}
	if opts.NoRestart {
		fmt.Fprintln(out, "  （--no-restart 未重载；重新运行本命令或 bootout/bootstrap 后生效）")
		return nil
	}
	if err := reloadDarwinLaunchd(t); err != nil {
		return err
	}
	fmt.Fprintf(out, "✓ 已重新加载 launchd 服务 %s\n", t.Label)
	return nil
}

// reloadDarwinLaunchd reloads a launchd job the same way docs/install.sh does:
// bootout (teardown is asynchronous, so poll `launchctl print` until the job
// is gone) then bootstrap with a few retries. kickstart -k would NOT re-read
// a changed plist, hence the full bootout/bootstrap cycle.
func reloadDarwinLaunchd(t serviceTarget) error {
	uid := serviceUID()
	target := fmt.Sprintf("gui/%s/%s", uid, t.Label)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	_, _ = serviceRunCmd(ctx, "launchctl", "bootout", target)
	cancel()
	for i := 0; i < launchdBootoutMaxTries; i++ {
		ctxP, cancelP := context.WithTimeout(context.Background(), 2*time.Second)
		_, err := serviceRunCmd(ctxP, "launchctl", "print", target)
		cancelP()
		if err != nil {
			break
		}
		time.Sleep(launchdBootoutPoll)
	}
	var lastErr error
	for attempt := 1; attempt <= launchdBootstrapRetries; attempt++ {
		ctxB, cancelB := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := serviceRunCmd(ctxB, "launchctl", "bootstrap", "gui/"+uid, t.PlistFile)
		cancelB()
		if err == nil {
			return nil
		}
		lastErr = err
		if attempt < launchdBootstrapRetries {
			time.Sleep(launchdBootstrapDelay)
		}
	}
	return fmt.Errorf("launchctl bootstrap %s failed after %d attempts: %w", t.PlistFile, launchdBootstrapRetries, lastErr)
}

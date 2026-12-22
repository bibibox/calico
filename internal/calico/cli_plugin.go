package calico

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const pluginUsageText = `usage: calico plugin <command> [args]

Commands:
  ls | list [--refresh] [--json]               list installed plugins and status
  info <id> [--refresh] [--json]               show plugin details, permissions, and commands
  add <source> [--ref REF] [--id ID]... [--yes]
                                               preview and install plugin(s) from local path or Git URL
  start <id>                                   start a plugin service
  stop <id>                                    stop a plugin service
  restart <id>                                 restart a plugin service
  enable <id>                                  enable a plugin
  disable <id>                                 disable a plugin
  autostart <id> [on|off]                      view or toggle Hub-startup auto-start for a service plugin
  auto-update [on|off] [--json]                view or toggle silent safe auto-updates for managed plugins
  default-web [id | --clear] [--json]          view, set, or clear the default web plugin homepage
  logs <id> [--lines N]                        show redacted plugin logs
  update <id> [--source SRC] [--ref REF] [--check] [--yes] [--no-restart] [--json]
                                               preview command/permission diff and update a plugin
  update --all [--check] [--yes] [--no-restart] [--json]
                                               check or update all installed plugins with recorded sources
  remove <id> [--purge]                        remove a plugin (alias: rm, uninstall; keeps config backup unless --purge)
  doctor [id] [--json]                         diagnose plugin manifest, prerequisites, permissions, and health
  validate [--strict] [--json] [dir]           validate a local plugin directory (default: current directory)
`

type pluginCLIRunner struct {
	callAPI   func(method, path string, body any, timeout time.Duration) ([]byte, error)
	in        io.Reader
	out       io.Writer
	errOut    io.Writer
	calicoDir string
	home      string
	cwd       string
}

func defaultPluginCLIRunner() *pluginCLIRunner {
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	return &pluginCLIRunner{
		callAPI:   cliCallWithTimeout,
		in:        os.Stdin,
		out:       os.Stdout,
		errOut:    os.Stderr,
		calicoDir: calicoDir(),
		home:      home,
		cwd:       cwd,
	}
}

func cliPlugin(args []string) error {
	return defaultPluginCLIRunner().run(args)
}

func (r *pluginCLIRunner) run(args []string) error {
	if r.out == nil {
		r.out = os.Stdout
	}
	if r.errOut == nil {
		r.errOut = os.Stderr
	}
	if r.in == nil {
		r.in = strings.NewReader("")
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: calico plugin ls|info|add|start|stop|restart|enable|disable|autostart|auto-update|default-web|logs|update|remove|doctor|validate …")
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(r.out, pluginUsageText)
		return nil
	case "ls", "list":
		return r.cmdList(args[1:])
	case "info":
		return r.cmdInfo(args[1:])
	case "add", "install":
		return r.cmdAdd(args[1:])
	case "start", "stop", "restart", "enable", "disable", "check":
		return r.cmdAction(args[0], args[1:])
	case "autostart":
		return r.cmdAutoStart(args[1:])
	case "auto-update", "autoupdate":
		return r.cmdAutoUpdate(args[1:])
	case "default-web":
		return r.cmdDefaultWeb(args[1:])
	case "logs":
		return r.cmdLogs(args[1:])
	case "update":
		return r.cmdUpdate(args[1:])
	case "remove", "rm", "uninstall":
		return r.cmdRemove(args[1:])
	case "doctor":
		return r.cmdDoctor(args[1:])
	case "validate":
		return r.cmdValidate(args[1:])
	default:
		return fmt.Errorf("unknown plugin command %q (supported: ls, info, add, start, stop, restart, enable, disable, autostart, auto-update, default-web, logs, update, remove, doctor, validate)", args[0])
	}
}

func pluginCheckIcon(status string) string {
	switch status {
	case "ok":
		return "✓"
	case "warn":
		return "!"
	default:
		return "✗"
	}
}

func (r *pluginCLIRunner) promptYesNo(prompt string) (bool, error) {
	fmt.Fprint(r.out, prompt)
	rd := bufio.NewReader(r.in)
	line, err := rd.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes", nil
}

func (r *pluginCLIRunner) normalizeLocalSourceArg(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return s
	}
	if strings.HasPrefix(s, "-") || strings.Contains(s, "://") || strings.HasPrefix(strings.ToLower(s), "ext::") || localPluginGitAtRe.MatchString(s) {
		return s
	}
	if s == "~" || strings.HasPrefix(s, "~/") || filepath.IsAbs(s) {
		return s
	}
	base := r.cwd
	if base == "" {
		base, _ = os.Getwd()
	}
	if base != "" {
		return filepath.Clean(filepath.Join(base, s))
	}
	if abs, err := filepath.Abs(s); err == nil {
		return abs
	}
	return s
}

func (r *pluginCLIRunner) cmdList(args []string) error {
	fs := flag.NewFlagSet("plugin ls", flag.ContinueOnError)
	fs.SetOutput(r.errOut)
	refresh := fs.Bool("refresh", false, "force fresh status probes instead of cached results")
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(args, map[string]bool{}, map[string]bool{"refresh": true, "json": true, "h": true, "help": true})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("usage: calico plugin ls [--refresh] [--json]")
	}
	path := "/api/super/plugins"
	if *refresh {
		path += "?refresh=1"
	}
	b, err := r.callAPI("GET", path, nil, 30*time.Second)
	if err != nil {
		return err
	}
	if *asJSON {
		r.out.Write(b)
		if len(b) == 0 || b[len(b)-1] != '\n' {
			fmt.Fprintln(r.out)
		}
		return nil
	}
	var resp LocalPluginsListResponse
	if err := json.Unmarshal(b, &resp); err != nil {
		r.out.Write(b)
		return nil
	}
	if len(resp.Plugins) == 0 && len(resp.Errors) == 0 {
		fmt.Fprintln(r.out, "No plugins installed. Run `calico plugin add <path-or-git-url>` to install one.")
		return nil
	}
	if len(resp.Plugins) > 0 {
		fmt.Fprintf(r.out, "%-20s %-10s %-10s %-13s %s\n", "ID", "KIND", "VERSION", "STATE", "SUMMARY")
		for _, p := range resp.Plugins {
			state := orStr(p.State, "unknown")
			if p.ReadOnly {
				state += " (ro)"
			}
			sum := p.Summary
			if p.State == "error" && p.Error != "" {
				sum = p.Error
			}
			fmt.Fprintf(r.out, "%-20s %-10s %-10s %-13s %s\n", p.ID, p.Kind, p.Version, state, sum)
		}
	}
	fmt.Fprintf(r.out, "\nTotal: %d (running=%d, stopped=%d, error=%d)\n",
		resp.Summary.Total, resp.Summary.Running, resp.Summary.Stopped, resp.Summary.Error)
	if len(resp.Errors) > 0 {
		fmt.Fprintln(r.out, "\nLoad errors:")
		for _, e := range resp.Errors {
			fmt.Fprintf(r.out, "  ✗ %s (%s): %s\n", orStr(e.ID, "-"), e.Path, e.Error)
		}
	}
	return nil
}

func (r *pluginCLIRunner) cmdInfo(args []string) error {
	fs := flag.NewFlagSet("plugin info", flag.ContinueOnError)
	fs.SetOutput(r.errOut)
	refresh := fs.Bool("refresh", false, "force fresh status probe")
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(args, map[string]bool{}, map[string]bool{"refresh": true, "json": true, "h": true, "help": true})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: calico plugin info <id> [--refresh] [--json]")
	}
	targetID := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	path := "/api/super/plugins"
	if *refresh {
		path += "?refresh=1"
	}
	b, err := r.callAPI("GET", path, nil, 30*time.Second)
	if err != nil {
		return err
	}
	var resp LocalPluginsListResponse
	if err := json.Unmarshal(b, &resp); err != nil {
		return err
	}
	var found *LocalPluginView
	for i := range resp.Plugins {
		if strings.EqualFold(resp.Plugins[i].ID, targetID) {
			found = &resp.Plugins[i]
			break
		}
	}
	if found == nil {
		return fmt.Errorf("unknown plugin %q", targetID)
	}
	if *asJSON {
		out, _ := json.MarshalIndent(found, "", "  ")
		fmt.Fprintln(r.out, string(out))
		return nil
	}

	sv := found.SchemaVersion
	if sv == 0 {
		sv = 1
	}
	fmt.Fprintf(r.out, "ID:           %s\n", found.ID)
	fmt.Fprintf(r.out, "Name:         %s\n", found.Name)
	if found.Subtitle != "" {
		fmt.Fprintf(r.out, "Subtitle:     %s\n", found.Subtitle)
	}
	fmt.Fprintf(r.out, "Description:  %s\n", found.Description)
	fmt.Fprintf(r.out, "Kind:         %s\n", found.Kind)
	fmt.Fprintf(r.out, "Version:      %s (schema v%d)\n", found.Version, sv)
	if found.MinCalicoVersion != "" {
		fmt.Fprintf(r.out, "Min Calico:   %s\n", found.MinCalicoVersion)
	}
	fmt.Fprintf(r.out, "State:        %s (enabled=%v)\n", found.State, found.Enabled)
	if found.Kind == "service" && found.Capabilities.Start {
		autoLabel := "off"
		if found.AutoStart {
			autoLabel = "on"
		}
		fmt.Fprintf(r.out, "Auto-start:   %s\n", autoLabel)
	}
	if found.Summary != "" {
		fmt.Fprintf(r.out, "Summary:      %s\n", found.Summary)
	}
	if found.Error != "" {
		fmt.Fprintf(r.out, "Error:        %s\n", found.Error)
	}
	if found.PID > 0 {
		pidLine := strconv.Itoa(found.PID)
		if found.UptimeSec > 0 {
			pidLine += " (uptime " + formatDurationBrief(found.UptimeSec) + ")"
		}
		fmt.Fprintf(r.out, "PID:          %s\n", pidLine)
	}
	if found.Author != "" {
		fmt.Fprintf(r.out, "Author:       %s\n", found.Author)
	}
	if found.License != "" {
		fmt.Fprintf(r.out, "License:      %s\n", found.License)
	}
	if found.Repository != "" {
		fmt.Fprintf(r.out, "Repository:   %s\n", found.Repository)
	}
	if found.WebURL != "" {
		fmt.Fprintf(r.out, "Web URL:      %s\n", found.WebURL)
	}
	if found.WebProxyURL != "" {
		fmt.Fprintf(r.out, "Web proxy:    %s\n", found.WebProxyURL)
	}
	if len(found.Keywords) > 0 {
		fmt.Fprintf(r.out, "Keywords:     %s\n", strings.Join(found.Keywords, ", "))
	}
	fmt.Fprintf(r.out, "Install dir:  %s\n", found.InstallDir)
	if found.Source != "" {
		fmt.Fprintf(r.out, "Source:       %s\n", found.Source)
	}
	if found.SourceType != "" {
		fmt.Fprintf(r.out, "Source type:  %s\n", found.SourceType)
	}
	if found.SourceSubpath != "" {
		fmt.Fprintf(r.out, "Source path:  %s\n", found.SourceSubpath)
	}
	if found.SourceRepoURL != "" && found.SourceRepoURL != found.Repository && !strings.HasPrefix(found.Source, found.SourceRepoURL) {
		fmt.Fprintf(r.out, "Source repo:  %s\n", found.SourceRepoURL)
	}
	if found.Manager != "" {
		fmt.Fprintf(r.out, "Manager:      %s\n", found.Manager)
	}
	if found.ConfigPath != "" {
		fmt.Fprintf(r.out, "Config path:  %s\n", found.ConfigPath)
	}
	if found.LogSource != "" {
		fmt.Fprintf(r.out, "Log source:   %s\n", found.LogSource)
	}
	if found.ReadOnly {
		fmt.Fprintf(r.out, "Read-only:    true (%s)\n", found.LegacySource)
	}
	if found.DuplicateWarning != "" {
		fmt.Fprintf(r.out, "Warning:      %s\n", found.DuplicateWarning)
	}
	if found.Requires != nil {
		fmt.Fprintln(r.out, "Requires:")
		if len(found.Requires.OS) > 0 {
			fmt.Fprintf(r.out, "  os:           %s\n", strings.Join(found.Requires.OS, ", "))
		}
		if len(found.Requires.Bins) > 0 {
			fmt.Fprintf(r.out, "  bins:         %s\n", strings.Join(found.Requires.Bins, ", "))
		}
		if len(found.Requires.MinVersions) > 0 {
			keys := make([]string, 0, len(found.Requires.MinVersions))
			for k := range found.Requires.MinVersions {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				parts = append(parts, k+">="+found.Requires.MinVersions[k])
			}
			fmt.Fprintf(r.out, "  min_versions: %s\n", strings.Join(parts, ", "))
		}
	}
	r.writePermissionsSection(found.Permissions)
	r.writeCommandsSection(found.Commands)
	if len(found.ConfigSchema) > 0 {
		fmt.Fprintf(r.out, "Config fields (%d):\n", len(found.ConfigSchema))
		for _, f := range found.ConfigSchema {
			reqMark := ""
			if f.Required {
				reqMark = " [required]"
			}
			fmt.Fprintf(r.out, "  - %s (%s)%s\n", f.Key, f.Type, reqMark)
		}
	}
	return nil
}

func (r *pluginCLIRunner) writePermissionsSection(perm *LocalPluginPermissions) {
	fmt.Fprintln(r.out, "Permissions:")
	if perm == nil || (perm.Access == "" && len(perm.HubScopes) == 0 && len(perm.Network) == 0 && perm.WriteConfirmation == "") {
		fmt.Fprintln(r.out, "  (not declared / v1 manifest)")
		return
	}
	if perm.Access != "" {
		fmt.Fprintf(r.out, "  access:             %s\n", perm.Access)
	}
	if len(perm.HubScopes) > 0 {
		fmt.Fprintf(r.out, "  hub_scopes:         %s\n", strings.Join(perm.HubScopes, ", "))
	}
	if len(perm.Network) > 0 {
		fmt.Fprintf(r.out, "  network:            %s\n", strings.Join(perm.Network, ", "))
	}
	if perm.WriteConfirmation != "" {
		fmt.Fprintf(r.out, "  write_confirmation: %s\n", perm.WriteConfirmation)
	}
}

func (r *pluginCLIRunner) writeCommandsSection(cmds map[string][]string) {
	fmt.Fprintln(r.out, "Commands:")
	if len(cmds) == 0 {
		fmt.Fprintln(r.out, "  (none)")
		return
	}
	keys := make([]string, 0, len(cmds))
	for k := range cmds {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(r.out, "  %-14s %s\n", k+":", strings.Join(cmds[k], " "))
	}
}

func (r *pluginCLIRunner) writeCompatSection(compat *LocalPluginCompatCheck) {
	fmt.Fprintln(r.out, "Compatibility & Prerequisites:")
	if compat == nil || len(compat.Checks) == 0 {
		fmt.Fprintln(r.out, "  ✓ no version or prerequisite constraints declared")
		return
	}
	for _, c := range compat.Checks {
		fmt.Fprintf(r.out, "  %s %-22s %s\n", pluginCheckIcon(c.Status), c.Name, c.Message)
	}
	if !compat.Compatible {
		fmt.Fprintln(r.out, "  ! WARNING: One or more compatibility or prerequisite checks failed.")
	}
}

func (r *pluginCLIRunner) writeDiffSection(diff *LocalPluginUpdateDiff) {
	if diff == nil || !diff.HasChanges || len(diff.Changes) == 0 {
		return
	}
	fmt.Fprintln(r.out, "Security Diff (old vs candidate plugin.json):")
	for _, ch := range diff.Changes {
		tag := "[INFO]"
		switch ch.Severity {
		case "high":
			tag = "[HIGH]"
		case "medium":
			tag = "[MED]"
		}
		fmt.Fprintf(r.out, "  %s %-28s %s\n", tag, ch.Field, ch.Summary)
	}
	if diff.RequiresConfirmation {
		fmt.Fprintln(r.out, "  ! WARNING: Candidate adds/modifies executable commands or escalates permissions.")
	}
}

func (r *pluginCLIRunner) cmdAdd(args []string) error {
	fs := flag.NewFlagSet("plugin add", flag.ContinueOnError)
	fs.SetOutput(r.errOut)
	ref := fs.String("ref", "", "optional Git branch, tag, or ref")
	yes := fs.Bool("yes", false, "skip interactive y/N confirmation (for scripts)")
	var ids flagList
	fs.Var(&ids, "id", "specific plugin id(s) to install from a multi-plugin pack (repeatable)")
	reordered := reorderKnownFlagsFirst(args,
		map[string]bool{"ref": true, "id": true},
		map[string]bool{"yes": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: calico plugin add <source> [--ref REF] [--id ID]... [--yes]")
	}
	source := r.normalizeLocalSourceArg(fs.Arg(0))
	timeout := localPluginInstallTimeout + 15*time.Second

	// Step 1: Read-only preview
	pvBytes, err := r.callAPI("POST", "/api/super/plugins/install/preview", map[string]any{
		"source": source,
		"ref":    strings.TrimSpace(*ref),
	}, timeout)
	if err != nil {
		return err
	}
	var pv LocalPluginPreviewResponse
	if err := json.Unmarshal(pvBytes, &pv); err != nil {
		return fmt.Errorf("parse preview response: %w", err)
	}
	if len(pv.Plugins) == 0 {
		return fmt.Errorf("source contains no installable plugins")
	}

	// Filter selected IDs if --id was specified
	selectedSet := map[string]bool{}
	var selectedIDs []string
	if len(ids) > 0 {
		byID := map[string]bool{}
		for _, p := range pv.Plugins {
			byID[p.ID] = true
		}
		for _, rawID := range ids {
			id := strings.ToLower(strings.TrimSpace(rawID))
			if !byID[id] {
				return fmt.Errorf("plugin %q not found in source preview", rawID)
			}
			if !selectedSet[id] {
				selectedSet[id] = true
				selectedIDs = append(selectedIDs, id)
			}
		}
	} else {
		for _, p := range pv.Plugins {
			selectedSet[p.ID] = true
			selectedIDs = append(selectedIDs, p.ID)
		}
	}

	// Render preview summary
	sourceInfo := fmt.Sprintf("%s (%s", source, pv.SourceType)
	if pv.ResolvedRef != "" {
		sourceInfo += ", ref=" + pv.ResolvedRef
	}
	if pv.Commit != "" {
		sourceInfo += ", commit=" + pv.Commit
	}
	sourceInfo += ")"
	fmt.Fprintf(r.out, "Source: %s\n", sourceInfo)

	hasRiskyDiff := false
	for _, p := range pv.Plugins {
		if !selectedSet[p.ID] {
			continue
		}
		sv := p.SchemaVersion
		if sv == 0 {
			sv = 1
		}
		fmt.Fprintf(r.out, "\nPlugin: %s (%s) · kind=%s · version=%s · schema=v%d\n", p.ID, p.Name, p.Kind, p.Version, sv)
		if p.AlreadyInstalled {
			fmt.Fprintf(r.out, "Upgrade: %s -> %s (target: %s)\n", orStr(p.ExistingVersion, "unknown"), p.Version, p.TargetDir)
		} else {
			fmt.Fprintf(r.out, "Target:  %s\n", p.TargetDir)
		}
		if p.WebURL != "" {
			fmt.Fprintf(r.out, "Web URL: %s\n", p.WebURL)
		}
		if p.ManifestSHA256 != "" {
			sha := p.ManifestSHA256
			if len(sha) > 16 {
				sha = sha[:16] + "…"
			}
			fmt.Fprintf(r.out, "SHA-256: %s\n", sha)
		}
		r.writeCompatSection(p.Compat)
		r.writePermissionsSection(p.Permissions)
		r.writeCommandsSection(p.Commands)
		if p.Diff != nil && p.Diff.HasChanges {
			r.writeDiffSection(p.Diff)
			if p.Diff.RequiresConfirmation {
				hasRiskyDiff = true
			}
		}
	}

	if !*yes {
		prompt := "\nProceed with install? [y/N]: "
		if hasRiskyDiff {
			prompt = "\nAccept command/permission changes above and proceed with install? [y/N]: "
		}
		ok, perr := r.promptYesNo(prompt)
		if perr != nil {
			return perr
		}
		if !ok {
			fmt.Fprintln(r.out, "Install canceled.")
			return nil
		}
	}

	// Step 2: Confirm install
	instBytes, err := r.callAPI("POST", "/api/super/plugins/install", LocalPluginInstallRequest{
		PreviewToken: pv.PreviewToken,
		SelectedIDs:  selectedIDs,
	}, timeout)
	if err != nil {
		return err
	}
	var res struct {
		OK      bool              `json:"ok"`
		Plugins []LocalPluginView `json:"plugins"`
		Output  string            `json:"output"`
	}
	if err := json.Unmarshal(instBytes, &res); err != nil {
		r.out.Write(instBytes)
		return nil
	}
	for _, p := range res.Plugins {
		fmt.Fprintf(r.out, "✓ Installed %s v%s (%s)\n", p.ID, p.Version, p.State)
	}
	if strings.TrimSpace(res.Output) != "" {
		fmt.Fprintln(r.out, res.Output)
	}
	return nil
}

func (r *pluginCLIRunner) cmdAction(action string, args []string) error {
	fs := flag.NewFlagSet("plugin "+action, flag.ContinueOnError)
	fs.SetOutput(r.errOut)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: calico plugin %s <id>", action)
	}
	id := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	b, err := r.callAPI("POST", "/api/super/plugins/"+url.PathEscape(id)+"/action", map[string]any{
		"action": action,
	}, 35*time.Second)
	if err != nil {
		return err
	}
	var res struct {
		OK     bool            `json:"ok"`
		Plugin LocalPluginView `json:"plugin"`
		Output string          `json:"output"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		r.out.Write(b)
		return nil
	}
	fmt.Fprintf(r.out, "✓ %s %s: state=%s (%s)\n", action, res.Plugin.ID, res.Plugin.State, orStr(res.Plugin.Summary, "ok"))
	if strings.TrimSpace(res.Output) != "" {
		fmt.Fprintln(r.out, res.Output)
	}
	return nil
}

func (r *pluginCLIRunner) cmdAutoStart(args []string) error {
	fs := flag.NewFlagSet("plugin autostart", flag.ContinueOnError)
	fs.SetOutput(r.errOut)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		return fmt.Errorf("usage: calico plugin autostart <id> [on|off]")
	}
	id := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	if fs.NArg() == 1 {
		b, err := r.callAPI("GET", "/api/super/plugins", nil, 30*time.Second)
		if err != nil {
			return err
		}
		var resp LocalPluginsListResponse
		if err := json.Unmarshal(b, &resp); err != nil {
			return err
		}
		for _, p := range resp.Plugins {
			if strings.EqualFold(p.ID, id) {
				state := "off"
				if p.AutoStart {
					state = "on"
				}
				fmt.Fprintf(r.out, "%s: auto-start=%s\n", p.ID, state)
				return nil
			}
		}
		return fmt.Errorf("unknown plugin %q", id)
	}
	val := strings.ToLower(strings.TrimSpace(fs.Arg(1)))
	var want bool
	switch val {
	case "on", "true", "1", "enable", "enabled":
		want = true
	case "off", "false", "0", "disable", "disabled":
		want = false
	default:
		return fmt.Errorf("invalid autostart value %q (expected on or off)", fs.Arg(1))
	}
	b, err := r.callAPI("POST", "/api/super/plugins/"+url.PathEscape(id)+"/autostart", map[string]any{
		"auto_start": want,
	}, 30*time.Second)
	if err != nil {
		return err
	}
	var res struct {
		OK     bool            `json:"ok"`
		Plugin LocalPluginView `json:"plugin"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		r.out.Write(b)
		return nil
	}
	state := "off"
	if res.Plugin.AutoStart {
		state = "on"
	}
	fmt.Fprintf(r.out, "✓ %s auto-start=%s\n", res.Plugin.ID, state)
	return nil
}

func (r *pluginCLIRunner) cmdAutoUpdate(args []string) error {
	fs := flag.NewFlagSet("plugin auto-update", flag.ContinueOnError)
	fs.SetOutput(r.errOut)
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(args, map[string]bool{}, map[string]bool{"json": true, "h": true, "help": true})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: calico plugin auto-update [on|off] [--json]")
	}
	if fs.NArg() == 0 {
		b, err := r.callAPI("GET", "/api/super/settings", nil, 20*time.Second)
		if err != nil {
			return err
		}
		var cur struct {
			Settings Settings `json:"settings"`
		}
		if err := json.Unmarshal(b, &cur); err != nil {
			return fmt.Errorf("parse settings: %w", err)
		}
		enabled := cur.Settings.pluginSafeAutoUpdateEnabled()
		if *asJSON {
			out, _ := json.Marshal(map[string]any{"plugin_safe_auto_update": enabled})
			fmt.Fprintln(r.out, string(out))
			return nil
		}
		if enabled {
			fmt.Fprintln(r.out, "Plugin safe auto-update: on (compatible updates without command/permission changes; defers service/bridge while workers are active)")
		} else {
			fmt.Fprintln(r.out, "Plugin safe auto-update: off")
		}
		return nil
	}
	val := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	var want bool
	switch val {
	case "on", "true", "1", "enable", "enabled":
		want = true
	case "off", "false", "0", "disable", "disabled":
		want = false
	default:
		return fmt.Errorf("invalid auto-update value %q (expected on or off)", fs.Arg(0))
	}
	sb, err := r.callAPI("PATCH", "/api/super/settings", map[string]any{
		"plugin_safe_auto_update": want,
	}, 20*time.Second)
	if err != nil {
		return err
	}
	var saved struct {
		Settings Settings `json:"settings"`
	}
	if err := json.Unmarshal(sb, &saved); err != nil {
		r.out.Write(sb)
		return nil
	}
	enabled := saved.Settings.pluginSafeAutoUpdateEnabled()
	if *asJSON {
		out, _ := json.Marshal(map[string]any{"plugin_safe_auto_update": enabled})
		fmt.Fprintln(r.out, string(out))
		return nil
	}
	if enabled {
		fmt.Fprintln(r.out, "✓ Plugin safe auto-update enabled")
	} else {
		fmt.Fprintln(r.out, "✓ Plugin safe auto-update disabled")
	}
	return nil
}

func (r *pluginCLIRunner) cmdDefaultWeb(args []string) error {
	fs := flag.NewFlagSet("plugin default-web", flag.ContinueOnError)
	fs.SetOutput(r.errOut)
	clearFlag := fs.Bool("clear", false, "clear the default web plugin and use native Calico UI")
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(args, map[string]bool{}, map[string]bool{"clear": true, "json": true, "h": true, "help": true})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *clearFlag && fs.NArg() > 0 {
		return fmt.Errorf("cannot combine --clear with a plugin id")
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: calico plugin default-web [id | --clear] [--json]")
	}
	b, err := r.callAPI("GET", "/api/super/settings", nil, 20*time.Second)
	if err != nil {
		return err
	}
	var cur struct {
		Settings Settings `json:"settings"`
	}
	if err := json.Unmarshal(b, &cur); err != nil {
		return fmt.Errorf("parse settings: %w", err)
	}
	if !*clearFlag && fs.NArg() == 0 {
		if *asJSON {
			out, _ := json.Marshal(map[string]any{"default_web_plugin": cur.Settings.DefaultWebPlugin})
			fmt.Fprintln(r.out, string(out))
			return nil
		}
		if cur.Settings.DefaultWebPlugin == "" {
			fmt.Fprintln(r.out, "Default web plugin: (none — native Calico UI)")
		} else {
			fmt.Fprintf(r.out, "Default web plugin: %s (/plugins/%s/; bypass via /?native=1)\n", cur.Settings.DefaultWebPlugin, cur.Settings.DefaultWebPlugin)
		}
		return nil
	}
	nextID := ""
	if !*clearFlag {
		raw := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
		if raw != "" && raw != "none" && raw != "off" && raw != "native" {
			nextID = raw
		}
	}
	cur.Settings.DefaultWebPlugin = nextID
	sb, err := r.callAPI("POST", "/api/super/settings", map[string]any{
		"settings": cur.Settings,
	}, 20*time.Second)
	if err != nil {
		return err
	}
	var saved struct {
		Settings Settings `json:"settings"`
	}
	if err := json.Unmarshal(sb, &saved); err != nil {
		r.out.Write(sb)
		return nil
	}
	if *asJSON {
		out, _ := json.Marshal(map[string]any{"default_web_plugin": saved.Settings.DefaultWebPlugin})
		fmt.Fprintln(r.out, string(out))
		return nil
	}
	if saved.Settings.DefaultWebPlugin == "" {
		fmt.Fprintln(r.out, "✓ Default web plugin cleared (using native Calico UI)")
	} else {
		fmt.Fprintf(r.out, "✓ Default web plugin set to %s (/plugins/%s/; bypass via /?native=1)\n", saved.Settings.DefaultWebPlugin, saved.Settings.DefaultWebPlugin)
	}
	return nil
}

func (r *pluginCLIRunner) cmdLogs(args []string) error {
	fs := flag.NewFlagSet("plugin logs", flag.ContinueOnError)
	fs.SetOutput(r.errOut)
	lines := fs.Int("lines", 0, "number of tail lines to show")
	reordered := reorderKnownFlagsFirst(args, map[string]bool{"lines": true}, map[string]bool{"h": true, "help": true})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: calico plugin logs <id> [--lines N]")
	}
	id := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	path := "/api/super/plugins/" + url.PathEscape(id) + "/logs"
	if *lines > 0 {
		path += "?lines=" + strconv.Itoa(*lines)
	}
	b, err := r.callAPI("GET", path, nil, 20*time.Second)
	if err != nil {
		return err
	}
	var resp LocalPluginLogsResponse
	if err := json.Unmarshal(b, &resp); err != nil {
		r.out.Write(b)
		return nil
	}
	if len(resp.Lines) == 0 {
		fmt.Fprintf(r.out, "(no log output from %s)\n", resp.Source)
		return nil
	}
	for _, ln := range resp.Lines {
		fmt.Fprintln(r.out, ln)
	}
	return nil
}

func formatPluginVersionTransition(curVer, latestVer, curCommit, latestCommit string) string {
	verLine := fmt.Sprintf("%s -> %s", orStr(curVer, "unknown"), orStr(latestVer, "unknown"))
	showCommits := (curCommit != "" || latestCommit != "") &&
		!(curCommit == "local directory" && (latestCommit == "" || latestCommit == "local directory")) &&
		!(curCommit == "" && latestCommit == "local directory")
	if showCommits && (curCommit != latestCommit || curVer == latestVer) {
		verLine += fmt.Sprintf(" (commit %s -> %s)", orStr(curCommit, "-"), orStr(latestCommit, "-"))
	}
	return verLine
}

func (r *pluginCLIRunner) cmdUpdate(args []string) error {
	fs := flag.NewFlagSet("plugin update", flag.ContinueOnError)
	fs.SetOutput(r.errOut)
	all := fs.Bool("all", false, "check or update all installed plugins with recorded sources")
	yes := fs.Bool("yes", false, "skip interactive y/N confirmation (for scripts)")
	checkOnly := fs.Bool("check", false, "preview available update(s) and security diff without applying")
	noRestart := fs.Bool("no-restart", false, "do not automatically restart running plugins after update")
	asJSON := fs.Bool("json", false, "output raw JSON")
	sourceFlag := fs.String("source", "", "override installation source path or Git URL (single plugin only)")
	refFlag := fs.String("ref", "", "override Git branch, tag, or ref (single plugin only)")
	reordered := reorderKnownFlagsFirst(
		args,
		map[string]bool{"source": true, "ref": true},
		map[string]bool{"all": true, "yes": true, "check": true, "no-restart": true, "json": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *all {
		if fs.NArg() > 0 {
			return fmt.Errorf("cannot combine --all with a plugin id; usage: calico plugin update --all [--check] [--yes] [--no-restart] [--json]")
		}
		if strings.TrimSpace(*sourceFlag) != "" || strings.TrimSpace(*refFlag) != "" {
			return fmt.Errorf("cannot combine --all with --source or --ref")
		}
		return r.cmdUpdateAll(*checkOnly, *yes, *noRestart, *asJSON)
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: calico plugin update <id> [--source SRC] [--ref REF] [--check] [--yes] [--no-restart] [--json]\n       calico plugin update --all [--check] [--yes] [--no-restart] [--json]")
	}
	id := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	src := ""
	if strings.TrimSpace(*sourceFlag) != "" {
		src = r.normalizeLocalSourceArg(*sourceFlag)
	}
	return r.cmdUpdateOne(id, src, strings.TrimSpace(*refFlag), *checkOnly, *yes, *noRestart, *asJSON)
}

func (r *pluginCLIRunner) cmdUpdateOne(id, source, ref string, checkOnly, yes, noRestart, asJSON bool) error {
	timeout := localPluginInstallTimeout + 15*time.Second

	// Step 1: Dry-run update preview & manifest diff
	dryBytes, err := r.callAPI("POST", "/api/super/plugins/"+url.PathEscape(id)+"/update", LocalPluginUpdateRequest{
		DryRun:    true,
		Source:    source,
		Ref:       ref,
		NoRestart: noRestart,
	}, timeout)
	if err != nil {
		return err
	}
	var dryResp LocalPluginUpdateResponse
	if err := json.Unmarshal(dryBytes, &dryResp); err != nil {
		return fmt.Errorf("parse update preview: %w", err)
	}

	diff := dryResp.Diff
	if diff == nil && dryResp.Manifest != nil {
		diff = dryResp.Manifest.Diff
	}
	hasDiff := diff != nil && diff.HasChanges

	if asJSON {
		if checkOnly || (!dryResp.HasUpdate && !hasDiff) {
			out, _ := json.MarshalIndent(dryResp, "", "  ")
			fmt.Fprintln(r.out, string(out))
			return nil
		}
		if !yes {
			return fmt.Errorf("--json requires --check or --yes when an update is available")
		}
	} else {
		fmt.Fprintf(r.out, "Plugin:  %s\n", id)
		if dryResp.Source != "" {
			srcLine := dryResp.Source
			if dryResp.Ref != "" {
				srcLine += " (" + dryResp.Ref + ")"
			}
			fmt.Fprintf(r.out, "Source:  %s\n", srcLine)
		}
		verLine := fmt.Sprintf("%s -> %s", orStr(dryResp.CurrentVersion, "unknown"), orStr(dryResp.LatestVersion, "unknown"))
		if dryResp.CurrentCommit != "" || dryResp.LatestCommit != "" {
			verLine += fmt.Sprintf(" (commit %s -> %s)", orStr(dryResp.CurrentCommit, "-"), orStr(dryResp.LatestCommit, "-"))
		}
		fmt.Fprintf(r.out, "Version: %s\n", verLine)

		if dryResp.Manifest != nil {
			if dryResp.Manifest.ManifestSHA256 != "" {
				sha := dryResp.Manifest.ManifestSHA256
				if len(sha) > 16 {
					sha = sha[:16] + "…"
				}
				fmt.Fprintf(r.out, "SHA-256: %s\n", sha)
			}
			r.writeCompatSection(dryResp.Manifest.Compat)
			r.writePermissionsSection(dryResp.Manifest.Permissions)
			r.writeCommandsSection(dryResp.Manifest.Commands)
		}
		if hasDiff {
			r.writeDiffSection(diff)
		}

		if !dryResp.HasUpdate && !hasDiff {
			fmt.Fprintf(r.out, "Plugin %s is already up to date (%s).\n", id, dryResp.CurrentVersion)
			return nil
		}
		if checkOnly {
			return nil
		}

		if !yes {
			prompt := "\nProceed with update? [y/N]: "
			if diff != nil && diff.RequiresConfirmation {
				prompt = "\nAccept the command/permission changes above and apply update? [y/N]: "
			}
			ok, perr := r.promptYesNo(prompt)
			if perr != nil {
				return perr
			}
			if !ok {
				fmt.Fprintln(r.out, "Update canceled.")
				return nil
			}
		}
	}

	// Step 2: Apply confirmed update
	applyBytes, err := r.callAPI("POST", "/api/super/plugins/"+url.PathEscape(id)+"/update", LocalPluginUpdateRequest{
		PreviewToken: dryResp.PreviewToken,
		NoRestart:    noRestart,
	}, timeout)
	if err != nil {
		return err
	}
	var applyResp LocalPluginUpdateResponse
	if err := json.Unmarshal(applyBytes, &applyResp); err != nil {
		r.out.Write(applyBytes)
		return nil
	}
	if asJSON {
		out, _ := json.MarshalIndent(applyResp, "", "  ")
		fmt.Fprintln(r.out, string(out))
		return nil
	}
	state := "ok"
	newVer := applyResp.LatestVersion
	if applyResp.Plugin != nil {
		state = applyResp.Plugin.State
		newVer = applyResp.Plugin.Version
	}
	if applyResp.Restarted {
		state += ", restarted"
	}
	fmt.Fprintf(r.out, "✓ Updated %s -> v%s (%s)\n", id, newVer, state)
	if strings.TrimSpace(applyResp.Output) != "" {
		fmt.Fprintln(r.out, applyResp.Output)
	}
	return nil
}

func (r *pluginCLIRunner) cmdUpdateAll(checkOnly, yes, noRestart, asJSON bool) error {
	timeout := localPluginBatchUpdateTimeout + 15*time.Second

	// Step 1: Dry-run check across all installed plugins
	dryBytes, err := r.callAPI("POST", "/api/super/plugins/update", LocalPluginBatchUpdateRequest{
		DryRun:    true,
		NoRestart: noRestart,
	}, timeout)
	if err != nil {
		return err
	}
	var dryResp LocalPluginBatchUpdateResponse
	if err := json.Unmarshal(dryBytes, &dryResp); err != nil {
		return fmt.Errorf("parse batch update preview: %w", err)
	}

	if len(dryResp.Items) == 0 && len(dryResp.Errors) == 0 {
		if asJSON {
			out, _ := json.MarshalIndent(dryResp, "", "  ")
			fmt.Fprintln(r.out, string(out))
			return nil
		}
		fmt.Fprintln(r.out, "No plugins installed.")
		return nil
	}

	failCount := dryResp.Summary.Failed + len(dryResp.Errors)

	if asJSON {
		if checkOnly || dryResp.Summary.UpdateAvailable == 0 {
			out, _ := json.MarshalIndent(dryResp, "", "  ")
			fmt.Fprintln(r.out, string(out))
			if failCount > 0 {
				return fmt.Errorf("plugin update --all failed for %d plugin(s)", failCount)
			}
			return nil
		}
		if !yes {
			return fmt.Errorf("--json requires --check or --yes when updates are available")
		}
	} else {
		showFullPreview := checkOnly || dryResp.Summary.UpdateAvailable == 0 || !yes
		for _, it := range dryResp.Items {
			switch it.Status {
			case "update_available":
				diff := it.Diff
				if diff == nil && it.Manifest != nil {
					diff = it.Manifest.Diff
				}
				if showFullPreview {
					srcTag := ""
					if it.Source != "" {
						srcTag = " [" + it.Source
						if it.Ref != "" {
							srcTag += " · " + it.Ref
						}
						srcTag += "]"
					}
					fmt.Fprintf(r.out, "↑ %s: %s%s\n", it.ID, formatPluginVersionTransition(it.CurrentVersion, it.LatestVersion, it.CurrentCommit, it.LatestCommit), srcTag)
					if it.Manifest != nil && it.Manifest.Compat != nil && !it.Manifest.Compat.Compatible {
						r.writeCompatSection(it.Manifest.Compat)
					}
				}
				if diff != nil && diff.HasChanges {
					if !showFullPreview {
						fmt.Fprintf(r.out, "Plugin %s:\n", it.ID)
					}
					r.writeDiffSection(diff)
				}
			case "up_to_date":
				if showFullPreview {
					fmt.Fprintf(r.out, "· %s: up to date (%s)\n", it.ID, orStr(it.CurrentVersion, "unknown"))
				}
			case "skipped":
				if showFullPreview {
					fmt.Fprintf(r.out, "- %s: skipped — %s\n", it.ID, orStr(it.SkipReason, "no installation source recorded"))
				}
			case "failed":
				if showFullPreview {
					fmt.Fprintf(r.out, "✗ %s: failed — %s\n", it.ID, orStr(it.Error, "update check failed"))
				}
			}
		}
		if showFullPreview && len(dryResp.Errors) > 0 {
			fmt.Fprintln(r.out, "\nLoad errors:")
			for _, e := range dryResp.Errors {
				fmt.Fprintf(r.out, "  ✗ %s (%s): %s\n", orStr(e.ID, "-"), e.Path, e.Error)
			}
		}

		if checkOnly {
			fmt.Fprintf(r.out, "\nSummary: %d update(s) available, %d up to date, %d skipped, %d failed\n",
				dryResp.Summary.UpdateAvailable, dryResp.Summary.UpToDate, dryResp.Summary.Skipped, failCount)
			if failCount > 0 {
				return fmt.Errorf("plugin update --all failed for %d plugin(s)", failCount)
			}
			return nil
		}
		if dryResp.Summary.UpdateAvailable == 0 {
			fmt.Fprintf(r.out, "\nSummary: 0 updated, %d up to date, %d skipped, %d failed\n",
				dryResp.Summary.UpToDate, dryResp.Summary.Skipped, failCount)
			if failCount > 0 {
				return fmt.Errorf("plugin update --all failed for %d plugin(s)", failCount)
			}
			return nil
		}
		if !yes {
			prompt := fmt.Sprintf("\nProceed with updating %d plugin(s)? [y/N]: ", dryResp.Summary.UpdateAvailable)
			if dryResp.RequiresConfirmation {
				prompt = fmt.Sprintf("\nAccept the command/permission changes above and update %d plugin(s)? [y/N]: ", dryResp.Summary.UpdateAvailable)
			}
			ok, perr := r.promptYesNo(prompt)
			if perr != nil {
				return perr
			}
			if !ok {
				fmt.Fprintln(r.out, "Update canceled.")
				return nil
			}
		}
	}

	// Step 2: Apply confirmed batch update
	applyBytes, err := r.callAPI("POST", "/api/super/plugins/update", LocalPluginBatchUpdateRequest{
		PreviewToken: dryResp.PreviewToken,
		NoRestart:    noRestart,
	}, timeout)
	if err != nil {
		return err
	}
	var applyResp LocalPluginBatchUpdateResponse
	if err := json.Unmarshal(applyBytes, &applyResp); err != nil {
		r.out.Write(applyBytes)
		return nil
	}
	applyFailCount := applyResp.Summary.Failed + len(applyResp.Errors)
	if asJSON {
		out, _ := json.MarshalIndent(applyResp, "", "  ")
		fmt.Fprintln(r.out, string(out))
		if applyFailCount > 0 {
			return fmt.Errorf("plugin update --all failed for %d plugin(s)", applyFailCount)
		}
		return nil
	}

	if !yes {
		fmt.Fprintln(r.out)
	}
	restartedCount := 0
	for _, it := range applyResp.Items {
		switch it.Status {
		case "updated":
			state := "ok"
			if it.Plugin != nil && it.Plugin.State != "" {
				state = it.Plugin.State
			}
			if it.Restarted {
				restartedCount++
				state += ", restarted"
			}
			srcTag := ""
			if it.Source != "" {
				srcTag = " [" + it.Source
				if it.Ref != "" {
					srcTag += " · " + it.Ref
				}
				srcTag += "]"
			}
			fmt.Fprintf(r.out, "✓ %s: %s (%s)%s\n", it.ID, formatPluginVersionTransition(it.CurrentVersion, it.LatestVersion, it.CurrentCommit, it.LatestCommit), state, srcTag)
			if strings.TrimSpace(it.Output) != "" {
				fmt.Fprintf(r.out, "  %s\n", strings.ReplaceAll(strings.TrimSpace(it.Output), "\n", "\n  "))
			}
		case "up_to_date":
			fmt.Fprintf(r.out, "· %s: up to date (%s)\n", it.ID, orStr(it.CurrentVersion, "unknown"))
		case "skipped":
			fmt.Fprintf(r.out, "- %s: skipped — %s\n", it.ID, orStr(it.SkipReason, "no installation source recorded"))
		case "failed":
			fmt.Fprintf(r.out, "✗ %s: failed — %s\n", it.ID, orStr(it.Error, "update failed"))
		}
	}
	if len(applyResp.Errors) > 0 {
		fmt.Fprintln(r.out, "\nLoad errors:")
		for _, e := range applyResp.Errors {
			fmt.Fprintf(r.out, "  ✗ %s (%s): %s\n", orStr(e.ID, "-"), e.Path, e.Error)
		}
	}
	if restartedCount > 0 {
		fmt.Fprintf(r.out, "\nSummary: %d updated (%d restarted), %d up to date, %d skipped, %d failed\n",
			applyResp.Summary.Updated, restartedCount, applyResp.Summary.UpToDate, applyResp.Summary.Skipped, applyFailCount)
	} else {
		fmt.Fprintf(r.out, "\nSummary: %d updated, %d up to date, %d skipped, %d failed\n",
			applyResp.Summary.Updated, applyResp.Summary.UpToDate, applyResp.Summary.Skipped, applyFailCount)
	}
	if applyFailCount > 0 {
		return fmt.Errorf("plugin update --all failed for %d plugin(s)", applyFailCount)
	}
	return nil
}

func (r *pluginCLIRunner) cmdRemove(args []string) error {
	fs := flag.NewFlagSet("plugin remove", flag.ContinueOnError)
	fs.SetOutput(r.errOut)
	purge := fs.Bool("purge", false, "also delete saved config.json and plugin secrets")
	reordered := reorderKnownFlagsFirst(args, map[string]bool{}, map[string]bool{"purge": true, "h": true, "help": true})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: calico plugin remove <id> [--purge]")
	}
	id := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	keep := "1"
	if *purge {
		keep = "0"
	}
	_, err := r.callAPI("DELETE", "/api/super/plugins/"+url.PathEscape(id)+"?keep_config="+keep, nil, localPluginInstallTimeout+10*time.Second)
	if err != nil {
		return err
	}
	if *purge {
		fmt.Fprintf(r.out, "✓ Removed plugin %s (config and secrets purged)\n", id)
	} else {
		fmt.Fprintf(r.out, "✓ Removed plugin %s (config backup preserved)\n", id)
	}
	return nil
}

func (r *pluginCLIRunner) cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("plugin doctor", flag.ContinueOnError)
	fs.SetOutput(r.errOut)
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(args, map[string]bool{}, map[string]bool{"json": true, "h": true, "help": true})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: calico plugin doctor [id] [--json]")
	}
	path := "/api/super/plugins/doctor"
	if fs.NArg() == 1 {
		id := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
		path += "?id=" + url.QueryEscape(id)
	}
	b, err := r.callAPI("GET", path, nil, 35*time.Second)
	if err != nil {
		return err
	}
	var resp LocalPluginDoctorResponse
	if err := json.Unmarshal(b, &resp); err != nil {
		r.out.Write(b)
		return nil
	}
	if *asJSON {
		out, _ := json.MarshalIndent(resp, "", "  ")
		fmt.Fprintln(r.out, string(out))
		if !resp.Healthy {
			return fmt.Errorf("plugin doctor found unhealthy checks")
		}
		return nil
	}

	fmt.Fprintf(r.out, "Calico: %s · OS: %s\n", orStr(resp.CalicoVersion, "dev"), resp.OS)
	if len(resp.Reports) == 0 && len(resp.Errors) == 0 {
		fmt.Fprintln(r.out, "No plugins installed.")
		return nil
	}
	for _, rep := range resp.Reports {
		statusTag := "healthy"
		if !rep.Healthy {
			statusTag = "issues found"
		}
		fmt.Fprintf(r.out, "\n%s (%s v%s) — %s\n", rep.ID, rep.Kind, rep.Version, statusTag)
		for _, c := range rep.Checks {
			fmt.Fprintf(r.out, "  %s %-24s %s\n", pluginCheckIcon(c.Status), c.Name, c.Message)
		}
	}
	if len(resp.Errors) > 0 {
		fmt.Fprintln(r.out, "\nLoad errors:")
		for _, e := range resp.Errors {
			fmt.Fprintf(r.out, "  ✗ %s (%s): %s\n", orStr(e.ID, "-"), e.Path, e.Error)
		}
	}
	if !resp.Healthy {
		return fmt.Errorf("plugin doctor found unhealthy checks")
	}
	return nil
}

func (r *pluginCLIRunner) cmdValidate(args []string) error {
	fs := flag.NewFlagSet("plugin validate", flag.ContinueOnError)
	fs.SetOutput(r.errOut)
	strict := fs.Bool("strict", false, "fail on unknown manifest fields, missing v2 permissions, or host OS mismatch")
	asJSON := fs.Bool("json", false, "output raw JSON")
	reordered := reorderKnownFlagsFirst(args, map[string]bool{}, map[string]bool{"strict": true, "json": true, "h": true, "help": true})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: calico plugin validate [--strict] [--json] [dir]")
	}
	dir := r.cwd
	if dir == "" {
		dir = "."
	}
	if fs.NArg() == 1 {
		arg := strings.TrimSpace(fs.Arg(0))
		if arg != "" {
			if arg == "~" || strings.HasPrefix(arg, "~/") || filepath.IsAbs(arg) {
				dir = arg
			} else if r.cwd != "" {
				dir = filepath.Clean(filepath.Join(r.cwd, arg))
			} else {
				dir = arg
			}
		}
	}

	results, err := ValidatePluginDir(dir, r.calicoDir, r.home, *strict)
	if err != nil {
		return err
	}
	allValid := true
	for _, res := range results {
		if !res.Valid {
			allValid = false
		}
	}
	if *asJSON {
		out, _ := json.MarshalIndent(results, "", "  ")
		fmt.Fprintln(r.out, string(out))
		if !allValid {
			return fmt.Errorf("plugin validation failed")
		}
		return nil
	}

	for i, res := range results {
		if i > 0 {
			fmt.Fprintln(r.out)
		}
		header := res.ManifestPath
		if res.ID != "" {
			header = fmt.Sprintf("%s (%s v%s, schema v%d) — %s", res.ID, res.Kind, res.Version, res.SchemaVersion, res.ManifestPath)
		}
		if res.Valid {
			fmt.Fprintf(r.out, "✓ %s\n", header)
		} else {
			fmt.Fprintf(r.out, "✗ %s\n", header)
		}
		for _, c := range res.Checks {
			fmt.Fprintf(r.out, "  %s %-24s %s\n", pluginCheckIcon(c.Status), c.Name, c.Message)
		}
	}
	if !allValid {
		return fmt.Errorf("plugin validation failed")
	}
	return nil
}

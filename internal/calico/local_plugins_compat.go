package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/bibibox/calico/internal/gitforge"
)

// ---------------------------------------------------------------- Compatibility, upgrade diff, doctor & validate

// parsePluginSemver parses "0.3.5", "v0.3.5", "3.10", or "1.2.3-rc1" into [major, minor, patch].
// Returns ok=false for non-numeric versions like "dev", "legacy", or "".
func parsePluginSemver(raw string) ([3]int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return [3]int{}, false
	}
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, p := range parts {
		if p == "" {
			return [3]int{}, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

func comparePluginSemver(a, b [3]int) int {
	for i := 0; i < 3; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

func extractSemverFromOutput(raw string) string {
	m := localPluginVerExtract.FindStringSubmatch(raw)
	if len(m) < 3 {
		return ""
	}
	patch := "0"
	if len(m) >= 4 && m[3] != "" {
		patch = m[3]
	}
	return m[1] + "." + m[2] + "." + patch
}

func probePluginBinVersion(binPath string) string {
	if strings.TrimSpace(binPath) == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), localPluginBinProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, "--version")
	configureCLIProcGroup(cmd)
	cmd.Env = sanitizePluginBaseEnv(os.Environ())
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &outBuf, max: 4096}
	cmd.Stderr = &limitedWriter{w: &errBuf, max: 4096}
	_ = cmd.Run()
	combined := strings.TrimSpace(outBuf.String() + "\n" + errBuf.String())
	return extractSemverFromOutput(combined)
}

func evaluatePluginCompat(mf *LocalPluginManifest, home string, osMismatchFail bool) LocalPluginCompatCheck {
	curVer := strings.TrimSpace(pluginCurrentVersionFn())
	if curVer == "" {
		curVer = "dev"
	}
	curOS := pluginCurrentOSFn()
	res := LocalPluginCompatCheck{
		Compatible:    true,
		CalicoVersion: curVer,
		OS:            curOS,
	}
	addCheck := func(name, status, msg string) {
		res.Checks = append(res.Checks, LocalPluginCheckItem{
			Name:    name,
			Status:  status,
			Message: msg,
		})
		if status == "fail" {
			res.Compatible = false
		}
	}

	// 1. min_calico_version check
	if reqVer := strings.TrimSpace(mf.MinCalicoVersion); reqVer != "" {
		want, okWant := parsePluginSemver(reqVer)
		have, okHave := parsePluginSemver(curVer)
		switch {
		case !okWant:
			addCheck("min_calico_version", "fail", fmt.Sprintf("invalid min_calico_version %q", reqVer))
		case !okHave:
			addCheck("min_calico_version", "warn", fmt.Sprintf("requires calico >= %s (current build %q; skipped)", reqVer, curVer))
		case comparePluginSemver(have, want) < 0:
			addCheck("min_calico_version", "fail", fmt.Sprintf("requires calico >= %s (current is %s)", reqVer, curVer))
		default:
			addCheck("min_calico_version", "ok", fmt.Sprintf("calico %s >= %s", curVer, reqVer))
		}
	}

	if mf.Requires == nil {
		return res
	}

	// 2. requires.os check
	if len(mf.Requires.OS) > 0 {
		if slices.Contains(mf.Requires.OS, curOS) {
			addCheck("requires.os", "ok", fmt.Sprintf("os %s supported (%s)", curOS, strings.Join(mf.Requires.OS, ", ")))
		} else {
			status := "warn"
			if osMismatchFail {
				status = "fail"
			}
			addCheck("requires.os", status, fmt.Sprintf("current os %s not in requires.os [%s]", curOS, strings.Join(mf.Requires.OS, ", ")))
		}
	}

	// 3. requires.bins check (also collect resolved paths for min_versions)
	resolvedBins := map[string]string{}
	checkedBins := map[string]bool{}
	for _, bin := range mf.Requires.Bins {
		checkedBins[bin] = true
		found := pluginLookPathFn(bin, home)
		if found == "" {
			addCheck("requires.bin:"+bin, "fail", fmt.Sprintf("required command %q not found in PATH", bin))
			continue
		}
		resolvedBins[bin] = found
		addCheck("requires.bin:"+bin, "ok", fmt.Sprintf("%s (%s)", bin, displayPathInHome(home, found)))
	}

	// 4. requires.min_versions check
	if len(mf.Requires.MinVersions) > 0 {
		keys := make([]string, 0, len(mf.Requires.MinVersions))
		for k := range mf.Requires.MinVersions {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, bin := range keys {
			minVerStr := mf.Requires.MinVersions[bin]
			found := resolvedBins[bin]
			if found == "" && !checkedBins[bin] {
				found = pluginLookPathFn(bin, home)
			}
			if found == "" {
				if !checkedBins[bin] {
					addCheck("requires.min_version:"+bin, "fail", fmt.Sprintf("required command %q (>= %s) not found in PATH", bin, minVerStr))
				}
				continue
			}
			want, okWant := parsePluginSemver(minVerStr)
			if !okWant {
				addCheck("requires.min_version:"+bin, "fail", fmt.Sprintf("invalid min_version %q for %s", minVerStr, bin))
				continue
			}
			gotStr := pluginProbeBinVersionFn(found)
			got, okGot := parsePluginSemver(gotStr)
			if !okGot {
				addCheck("requires.min_version:"+bin, "warn", fmt.Sprintf("could not detect %s version (required >= %s)", bin, minVerStr))
				continue
			}
			if comparePluginSemver(got, want) < 0 {
				addCheck("requires.min_version:"+bin, "fail", fmt.Sprintf("%s version %s < required %s", bin, gotStr, minVerStr))
			} else {
				addCheck("requires.min_version:"+bin, "ok", fmt.Sprintf("%s %s >= %s", bin, gotStr, minVerStr))
			}
		}
	}

	return res
}

func collectAllManifestCommands(mf *LocalPluginManifest) map[string][]string {
	cmds := map[string][]string{}
	if mf == nil {
		return cmds
	}
	add := func(name string, argv []string) {
		if len(argv) > 0 {
			cmds[name] = slices.Clone(argv)
		}
	}
	add("install_cmd", mf.InstallCmd)
	add("update_cmd", mf.UpdateCmd)
	add("uninstall_cmd", mf.UninstallCmd)
	add("start_cmd", mf.StartCmd)
	add("stop_cmd", mf.StopCmd)
	add("restart_cmd", mf.RestartCmd)
	add("status_cmd", mf.StatusCmd)
	add("doctor_cmd", mf.DoctorCmd)
	if mf.Logs != nil && mf.Logs.Type == "cmd" {
		add("logs_cmd", mf.Logs.Cmd)
	}
	if mf.Agent != nil && strings.TrimSpace(mf.Agent.Command) != "" {
		argv := append([]string{strings.TrimSpace(mf.Agent.Command)}, mf.Agent.Args...)
		add("agent.command", argv)
	}
	if mf.Provider != nil {
		add("provider.probe_cmd", mf.Provider.Probe.Cmd)
		if mf.Provider.ReposCmd != nil {
			add("provider.repos_cmd", mf.Provider.ReposCmd.Cmd)
		}
		add("provider.poll_cmd", mf.Provider.PollCmd)
		add("provider.sample_cmd", mf.Provider.SampleCmd)
		if mf.Provider.CommentCmd != nil {
			add("provider.comment_cmd", mf.Provider.CommentCmd.Cmd)
		}
	}
	for plat, ov := range mf.Platforms {
		if ov == nil {
			continue
		}
		prefix := "platforms." + plat + "."
		add(prefix+"start_cmd", ov.StartCmd)
		add(prefix+"stop_cmd", ov.StopCmd)
		add(prefix+"restart_cmd", ov.RestartCmd)
		add(prefix+"status_cmd", ov.StatusCmd)
		if ov.Logs != nil && ov.Logs.Type == "cmd" {
			add(prefix+"logs_cmd", ov.Logs.Cmd)
		}
	}
	return cmds
}

func accessLevelRank(access string) int {
	switch strings.ToLower(strings.TrimSpace(access)) {
	case "read_only":
		return 1
	case "read_write":
		return 2
	default:
		return 0
	}
}

func writeConfirmationStrict(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "owner_only", "required", "always":
		return true
	default:
		return false
	}
}

func sliceAddedItems(oldList, newList []string) []string {
	var added []string
	for _, item := range newList {
		if !slices.Contains(oldList, item) {
			added = append(added, item)
		}
	}
	sort.Strings(added)
	return added
}

func (m *LocalPluginManager) computePluginManifestDiff(oldMF, newMF *LocalPluginManifest) *LocalPluginUpdateDiff {
	diff := &LocalPluginUpdateDiff{}
	if oldMF == nil || newMF == nil {
		return diff
	}

	// 1. Compare executable commands (top-level & platform overrides).
	oldCmds := collectAllManifestCommands(oldMF)
	newCmds := collectAllManifestCommands(newMF)
	keySet := map[string]bool{}
	for k := range oldCmds {
		keySet[k] = true
	}
	for k := range newCmds {
		keySet[k] = true
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		oldArgv := oldCmds[k]
		newArgv := newCmds[k]
		switch {
		case len(oldArgv) == 0 && len(newArgv) > 0:
			diff.HasChanges = true
			diff.RequiresConfirmation = true
			diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
				Category: "command_added",
				Field:    k,
				Severity: "high",
				Summary:  fmt.Sprintf("added executable command %s: %s", k, strings.Join(newArgv, " ")),
				After:    slices.Clone(newArgv),
			})
		case len(oldArgv) > 0 && len(newArgv) > 0 && !slices.Equal(oldArgv, newArgv):
			diff.HasChanges = true
			diff.RequiresConfirmation = true
			diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
				Category: "command_changed",
				Field:    k,
				Severity: "high",
				Summary:  fmt.Sprintf("modified command %s: %s -> %s", k, strings.Join(oldArgv, " "), strings.Join(newArgv, " ")),
				Before:   slices.Clone(oldArgv),
				After:    slices.Clone(newArgv),
			})
		case len(oldArgv) > 0 && len(newArgv) == 0:
			diff.HasChanges = true
			diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
				Category: "command_removed",
				Field:    k,
				Severity: "info",
				Summary:  fmt.Sprintf("removed command %s", k),
				Before:   slices.Clone(oldArgv),
			})
		}
	}

	// 2. Compare permissions (access, hub_scopes, network, write_confirmation).
	var oldPerm, newPerm LocalPluginPermissions
	if oldMF.Permissions != nil {
		oldPerm = *oldMF.Permissions
	}
	if newMF.Permissions != nil {
		newPerm = *newMF.Permissions
	}

	if oldPerm.Access != newPerm.Access {
		diff.HasChanges = true
		beforeLabel := orStr(oldPerm.Access, "(unspecified)")
		afterLabel := orStr(newPerm.Access, "(unspecified)")
		if newPerm.Access == "read_write" && accessLevelRank(newPerm.Access) > accessLevelRank(oldPerm.Access) {
			diff.RequiresConfirmation = true
			diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
				Category: "permission_escalated",
				Field:    "permissions.access",
				Severity: "high",
				Summary:  fmt.Sprintf("permission access escalated: %s -> %s", beforeLabel, afterLabel),
				Before:   []string{beforeLabel},
				After:    []string{afterLabel},
			})
		} else {
			diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
				Category: "permission_changed",
				Field:    "permissions.access",
				Severity: "info",
				Summary:  fmt.Sprintf("permission access changed: %s -> %s", beforeLabel, afterLabel),
				Before:   []string{beforeLabel},
				After:    []string{afterLabel},
			})
		}
	}

	addedScopes := sliceAddedItems(oldPerm.HubScopes, newPerm.HubScopes)
	removedScopes := sliceAddedItems(newPerm.HubScopes, oldPerm.HubScopes)
	if len(addedScopes) > 0 {
		diff.HasChanges = true
		diff.RequiresConfirmation = true
		diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
			Category: "permission_escalated",
			Field:    "permissions.hub_scopes",
			Severity: "high",
			Summary:  fmt.Sprintf("added hub scopes: %s", strings.Join(addedScopes, ", ")),
			Before:   slices.Clone(oldPerm.HubScopes),
			After:    slices.Clone(newPerm.HubScopes),
		})
	} else if len(removedScopes) > 0 {
		diff.HasChanges = true
		diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
			Category: "permission_changed",
			Field:    "permissions.hub_scopes",
			Severity: "info",
			Summary:  fmt.Sprintf("removed hub scopes: %s", strings.Join(removedScopes, ", ")),
			Before:   slices.Clone(oldPerm.HubScopes),
			After:    slices.Clone(newPerm.HubScopes),
		})
	}

	addedNet := sliceAddedItems(oldPerm.Network, newPerm.Network)
	removedNet := sliceAddedItems(newPerm.Network, oldPerm.Network)
	if len(addedNet) > 0 {
		diff.HasChanges = true
		diff.RequiresConfirmation = true
		diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
			Category: "permission_escalated",
			Field:    "permissions.network",
			Severity: "medium",
			Summary:  fmt.Sprintf("added network domains: %s", strings.Join(addedNet, ", ")),
			Before:   slices.Clone(oldPerm.Network),
			After:    slices.Clone(newPerm.Network),
		})
	} else if len(removedNet) > 0 {
		diff.HasChanges = true
		diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
			Category: "permission_changed",
			Field:    "permissions.network",
			Severity: "info",
			Summary:  fmt.Sprintf("removed network domains: %s", strings.Join(removedNet, ", ")),
			Before:   slices.Clone(oldPerm.Network),
			After:    slices.Clone(newPerm.Network),
		})
	}

	if oldPerm.WriteConfirmation != newPerm.WriteConfirmation {
		diff.HasChanges = true
		beforeWC := orStr(oldPerm.WriteConfirmation, "(unspecified)")
		afterWC := orStr(newPerm.WriteConfirmation, "(unspecified)")
		if writeConfirmationStrict(oldPerm.WriteConfirmation) && !writeConfirmationStrict(newPerm.WriteConfirmation) {
			diff.RequiresConfirmation = true
			diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
				Category: "permission_escalated",
				Field:    "permissions.write_confirmation",
				Severity: "high",
				Summary:  fmt.Sprintf("write_confirmation relaxed: %s -> %s", beforeWC, afterWC),
				Before:   []string{beforeWC},
				After:    []string{afterWC},
			})
		} else {
			diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
				Category: "permission_changed",
				Field:    "permissions.write_confirmation",
				Severity: "info",
				Summary:  fmt.Sprintf("write_confirmation changed: %s -> %s", beforeWC, afterWC),
				Before:   []string{beforeWC},
				After:    []string{afterWC},
			})
		}
	}

	// 3. Compare web_url (external link target).
	oldWebURL := strings.TrimSpace(oldMF.WebURL)
	newWebURL := strings.TrimSpace(newMF.WebURL)
	if oldWebURL != newWebURL {
		diff.HasChanges = true
		switch {
		case oldWebURL == "":
			diff.RequiresConfirmation = true
			diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
				Category: "web_url_added",
				Field:    "web_url",
				Severity: "medium",
				Summary:  fmt.Sprintf("added web_url: %s", newWebURL),
				After:    []string{newWebURL},
			})
		case newWebURL == "":
			diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
				Category: "web_url_removed",
				Field:    "web_url",
				Severity: "info",
				Summary:  fmt.Sprintf("removed web_url: %s", oldWebURL),
				Before:   []string{oldWebURL},
			})
		default:
			diff.RequiresConfirmation = true
			diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
				Category: "web_url_changed",
				Field:    "web_url",
				Severity: "medium",
				Summary:  fmt.Sprintf("modified web_url: %s -> %s", oldWebURL, newWebURL),
				Before:   []string{oldWebURL},
				After:    []string{newWebURL},
			})
		}
	}

	// 4. Compare sidebar page target (path/url).
	oldSidebarURL := sidebarManifestTarget(oldMF.Sidebar)
	newSidebarURL := sidebarManifestTarget(newMF.Sidebar)
	if oldSidebarURL != newSidebarURL {
		diff.HasChanges = true
		switch {
		case oldSidebarURL == "":
			diff.RequiresConfirmation = true
			diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
				Category: "sidebar_url_added",
				Field:    "sidebar.url",
				Severity: "medium",
				Summary:  fmt.Sprintf("added sidebar page target: %s", newSidebarURL),
				After:    []string{newSidebarURL},
			})
		case newSidebarURL == "":
			diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
				Category: "sidebar_url_removed",
				Field:    "sidebar.url",
				Severity: "info",
				Summary:  fmt.Sprintf("removed sidebar page target: %s", oldSidebarURL),
				Before:   []string{oldSidebarURL},
			})
		default:
			diff.RequiresConfirmation = true
			diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
				Category: "sidebar_url_changed",
				Field:    "sidebar.url",
				Severity: "medium",
				Summary:  fmt.Sprintf("modified sidebar page target: %s -> %s", oldSidebarURL, newSidebarURL),
				Before:   []string{oldSidebarURL},
				After:    []string{newSidebarURL},
			})
		}
	}

	// 5. Compare action declarations by ID. Reordering does not change an
	// endpoint, but additions and changes must be reviewed before updating.
	oldActions := make(map[string]LocalPluginMessageAction, len(oldMF.MessageActions))
	for _, action := range oldMF.MessageActions {
		oldActions[action.ID] = action
	}
	describeAction := func(action LocalPluginMessageAction) []string {
		raw, _ := json.Marshal(action)
		return []string{string(raw)}
	}
	for _, action := range newMF.MessageActions {
		oldAction, hadAction := oldActions[action.ID]
		delete(oldActions, action.ID)
		if hadAction && oldAction == action {
			continue
		}
		diff.HasChanges = true
		diff.RequiresConfirmation = true
		change := LocalPluginUpdateDiffChange{
			Category: "message_action_added",
			Field:    "message_actions[" + action.ID + "]",
			Severity: "medium",
			Summary:  fmt.Sprintf("added message action %s: %s %s", action.ID, action.Scope, action.Path),
			After:    describeAction(action),
		}
		if hadAction {
			change.Category = "message_action_changed"
			change.Summary = fmt.Sprintf("modified message action %s", action.ID)
			if oldAction.Scope != action.Scope || oldAction.Path != action.Path {
				change.Summary += fmt.Sprintf(": %s %s -> %s %s", oldAction.Scope, oldAction.Path, action.Scope, action.Path)
			}
			change.Before = describeAction(oldAction)
		}
		diff.Changes = append(diff.Changes, change)
	}
	for _, action := range oldMF.MessageActions {
		if _, removed := oldActions[action.ID]; !removed {
			continue
		}
		diff.HasChanges = true
		diff.Changes = append(diff.Changes, LocalPluginUpdateDiffChange{
			Category: "message_action_removed",
			Field:    "message_actions[" + action.ID + "]",
			Severity: "info",
			Summary:  fmt.Sprintf("removed message action %s: %s %s", action.ID, action.Scope, action.Path),
			Before:   describeAction(action),
		})
	}

	return diff
}

func (m *LocalPluginManager) checkCommandExecutable(cmdName string, rawArgv []string, pluginDir, cfgPath string, missingIsFail bool) LocalPluginCheckItem {
	argv, err := m.expandArgv(rawArgv, pluginDir, cfgPath, nil)
	if err != nil {
		return LocalPluginCheckItem{Name: "cmd:" + cmdName, Status: "fail", Message: err.Error()}
	}
	exe := argv[0]
	if strings.Contains(exe, string(os.PathSeparator)) {
		fi, serr := os.Stat(exe)
		if serr != nil {
			return LocalPluginCheckItem{Name: "cmd:" + cmdName, Status: "fail", Message: fmt.Sprintf("executable %s not found: %v", m.displayPath(exe), serr)}
		}
		if fi.IsDir() {
			return LocalPluginCheckItem{Name: "cmd:" + cmdName, Status: "fail", Message: fmt.Sprintf("executable %s is a directory", m.displayPath(exe))}
		}
		if fi.Mode().Perm()&0o022 != 0 {
			return LocalPluginCheckItem{Name: "cmd:" + cmdName, Status: "fail", Message: fmt.Sprintf("insecure permissions (%#o) on %s; run chmod go-w", fi.Mode().Perm(), m.displayPath(exe))}
		}
		return LocalPluginCheckItem{Name: "cmd:" + cmdName, Status: "ok", Message: m.displayPath(exe)}
	}
	found := pluginLookPathFn(exe, m.home)
	if found == "" {
		st := "warn"
		if missingIsFail {
			st = "fail"
		}
		return LocalPluginCheckItem{Name: "cmd:" + cmdName, Status: st, Message: fmt.Sprintf("command %q not found in PATH", exe)}
	}
	return LocalPluginCheckItem{Name: "cmd:" + cmdName, Status: "ok", Message: fmt.Sprintf("%s (%s)", exe, m.displayPath(found))}
}

func (m *LocalPluginManager) doctorOne(ctx context.Context, it *discoveredLocalPlugin) LocalPluginDoctorReport {
	rep := LocalPluginDoctorReport{
		ID:         it.id,
		Name:       it.manifest.Name,
		Kind:       it.manifest.Kind,
		Version:    it.manifest.Version,
		InstallDir: m.displayPath(it.dir),
		ReadOnly:   it.readOnly,
		Healthy:    true,
	}
	add := func(item LocalPluginCheckItem) {
		rep.Checks = append(rep.Checks, item)
		if item.Status == "fail" {
			rep.Healthy = false
		}
	}

	// 1. Manifest & file permissions
	if it.permError != "" {
		add(LocalPluginCheckItem{Name: "manifest_perms", Status: "fail", Message: redactPluginText(m.secrets, it.permError)})
	} else {
		sv := it.manifest.SchemaVersion
		if sv == 0 {
			sv = 1
		}
		if it.readOnly {
			add(LocalPluginCheckItem{Name: "manifest", Status: "ok", Message: fmt.Sprintf("legacy read-only projection (%s)", it.legacySource)})
		} else {
			add(LocalPluginCheckItem{Name: "manifest", Status: "ok", Message: fmt.Sprintf("schema v%d (%s)", sv, m.displayPath(it.manifestPath))})
		}
	}

	// 2. Permissions metadata
	if !it.readOnly {
		if it.manifest.Permissions != nil {
			var parts []string
			if it.manifest.Permissions.Access != "" {
				parts = append(parts, "access="+it.manifest.Permissions.Access)
			}
			if len(it.manifest.Permissions.HubScopes) > 0 {
				parts = append(parts, "scopes="+strings.Join(it.manifest.Permissions.HubScopes, ","))
			}
			if len(it.manifest.Permissions.Network) > 0 {
				parts = append(parts, "network="+strings.Join(it.manifest.Permissions.Network, ","))
			}
			if it.manifest.Permissions.WriteConfirmation != "" {
				parts = append(parts, "write_confirm="+it.manifest.Permissions.WriteConfirmation)
			}
			if len(parts) > 0 {
				add(LocalPluginCheckItem{Name: "permissions", Status: "ok", Message: strings.Join(parts, " ")})
			} else if it.manifest.SchemaVersion >= 2 {
				add(LocalPluginCheckItem{Name: "permissions", Status: "warn", Message: "v2 manifest permissions block is empty"})
			}
		} else if it.manifest.SchemaVersion >= 2 {
			add(LocalPluginCheckItem{Name: "permissions", Status: "warn", Message: "v2 manifest omits permissions declaration"})
		}
	}

	// 3. Compatibility & prerequisites (min_calico_version, requires.os, requires.bins, requires.min_versions)
	compat := evaluatePluginCompat(&it.manifest, m.home, true)
	for _, c := range compat.Checks {
		add(c)
	}

	// 4. Executable checks for declared commands
	if !it.readOnly {
		cfgPath, _ := m.resolveConfigPath(it)
		cmds := m.collectPreviewCommands(&it.manifest)
		cmdNames := make([]string, 0, len(cmds))
		for k := range cmds {
			cmdNames = append(cmdNames, k)
		}
		sort.Strings(cmdNames)
		for _, k := range cmdNames {
			add(m.checkCommandExecutable(k, cmds[k], it.resolvedDir, cfgPath, true))
		}
	}

	// 5. Required config / secrets check
	if !it.readOnly && len(it.manifest.ConfigSchema) > 0 {
		cfgResp, err := m.GetConfig(it.id)
		if err != nil {
			add(LocalPluginCheckItem{Name: "config", Status: "fail", Message: redactPluginText(m.secrets, err.Error())})
		} else {
			var missing []string
			for _, f := range it.manifest.ConfigSchema {
				if !f.Required {
					continue
				}
				if f.Type == "secret" {
					if !cfgResp.SecretSet[f.Key] {
						missing = append(missing, f.Key+" (secret)")
					}
					continue
				}
				v, ok := cfgResp.Values[f.Key]
				if !ok || v == nil || fmt.Sprint(v) == "" || fmt.Sprint(v) == "[]" {
					missing = append(missing, f.Key)
				}
			}
			if len(missing) > 0 {
				add(LocalPluginCheckItem{Name: "config", Status: "warn", Message: "missing required config: " + strings.Join(missing, ", ")})
			} else {
				add(LocalPluginCheckItem{Name: "config", Status: "ok", Message: fmt.Sprintf("%d schema field(s) ready", len(it.manifest.ConfigSchema))})
			}
		}
	}

	// 6. Live status probe
	probe := m.probeOne(ctx, it, true)
	switch probe.state {
	case "connected":
		add(LocalPluginCheckItem{Name: "probe", Status: "ok", Message: orStr(probe.summary, "running")})
	case "error":
		add(LocalPluginCheckItem{Name: "probe", Status: "fail", Message: orStr(probe.errMsg, orStr(probe.summary, "probe error"))})
	default:
		add(LocalPluginCheckItem{Name: "probe", Status: "warn", Message: fmt.Sprintf("%s (%s)", probe.state, orStr(probe.summary, "inactive"))})
	}

	// 7. Optional doctor_cmd
	if !it.readOnly && it.permError == "" && len(it.manifest.DoctorCmd) > 0 {
		stdout, stderr, exitCode, rerr := m.runPluginCmd(ctx, it, it.manifest.DoctorCmd, localPluginActionTimeout, nil)
		if rerr == nil && exitCode == 0 {
			msg := firstRedactedLine(m.secrets, stdout, 160)
			if msg == "" {
				msg = "doctor_cmd passed"
			}
			add(LocalPluginCheckItem{Name: "doctor_cmd", Status: "ok", Message: msg})
		} else {
			msg := firstRedactedLine(m.secrets, stderr, 180)
			if msg == "" {
				msg = firstRedactedLine(m.secrets, stdout, 180)
			}
			if msg == "" && rerr != nil {
				msg = redactPluginText(m.secrets, rerr.Error())
			}
			add(LocalPluginCheckItem{Name: "doctor_cmd", Status: "fail", Message: orStr(msg, fmt.Sprintf("exit code %d", exitCode))})
		}
	}

	// 8. Legacy duplicate warning
	if it.duplicateWarning != "" {
		add(LocalPluginCheckItem{Name: "duplicate", Status: "warn", Message: it.duplicateWarning})
	}

	return rep
}

// Doctor diagnoses one installed plugin (when targetID != "") or all installed plugins.
func (m *LocalPluginManager) Doctor(ctx context.Context, targetID string) (LocalPluginDoctorResponse, error) {
	curVer := strings.TrimSpace(pluginCurrentVersionFn())
	if curVer == "" {
		curVer = "dev"
	}
	resp := LocalPluginDoctorResponse{
		CalicoVersion: curVer,
		OS:            pluginCurrentOSFn(),
		Reports:       []LocalPluginDoctorReport{},
		Healthy:       true,
	}

	targetID = strings.TrimSpace(targetID)
	if targetID != "" {
		it, err := m.findByID(targetID)
		if err != nil {
			return LocalPluginDoctorResponse{}, err
		}
		rep := m.doctorOne(ctx, it)
		resp.Reports = append(resp.Reports, rep)
		resp.Healthy = rep.Healthy
		return resp, nil
	}

	items, errs := m.discover()
	if len(errs) > 0 {
		resp.Errors = errs
		resp.Healthy = false
	}
	if len(items) == 0 {
		return resp, nil
	}
	reports := make([]LocalPluginDoctorReport, len(items))
	if len(items) == 1 {
		reports[0] = m.doctorOne(ctx, items[0])
	} else {
		conc := localPluginProbeConcurrency
		if conc < 1 {
			conc = 1
		}
		if conc > len(items) {
			conc = len(items)
		}
		sem := make(chan struct{}, conc)
		var wg sync.WaitGroup
		for i, it := range items {
			wg.Add(1)
			go func(idx int, item *discoveredLocalPlugin) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				reports[idx] = m.doctorOne(ctx, item)
			}(i, it)
		}
		wg.Wait()
	}
	resp.Reports = reports
	for _, rep := range reports {
		if !rep.Healthy {
			resp.Healthy = false
		}
	}
	return resp, nil
}

func knownLocalPluginJSONKeys(t reflect.Type) map[string]bool {
	keys := make(map[string]bool, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if name != "" && name != "-" {
			keys[name] = true
		}
	}
	return keys
}

func validateOnePluginDir(dir, calicoDir, home string, strict bool) LocalPluginValidateResult {
	cleanDir := filepath.Clean(dir)
	if abs, err := filepath.Abs(cleanDir); err == nil {
		cleanDir = abs
	}
	mfPath := filepath.Join(cleanDir, "plugin.json")
	res := LocalPluginValidateResult{
		Dir:          displayPathInHome(home, cleanDir),
		ManifestPath: displayPathInHome(home, mfPath),
		Valid:        true,
		Strict:       strict,
	}
	add := func(name, status, msg string) {
		res.Checks = append(res.Checks, LocalPluginCheckItem{Name: name, Status: status, Message: msg})
		if status == "fail" {
			res.Valid = false
		}
	}

	fi, err := os.Stat(mfPath)
	if err != nil {
		add("manifest_file", "fail", fmt.Sprintf("cannot read plugin.json: %v", err))
		return res
	}
	if !fi.Mode().IsRegular() {
		add("manifest_file", "fail", "plugin.json is not a regular file")
		return res
	}
	if fi.Size() > localPluginMaxManifestBytes {
		add("manifest_file", "fail", fmt.Sprintf("plugin.json too large (%d bytes; max %d)", fi.Size(), localPluginMaxManifestBytes))
		return res
	}
	if fi.Mode().Perm()&0o022 != 0 {
		add("manifest_perms", "fail", fmt.Sprintf("plugin.json has insecure permissions (%#o); run chmod go-w", fi.Mode().Perm()))
	} else {
		add("manifest_perms", "ok", fmt.Sprintf("mode %#o", fi.Mode().Perm()))
	}

	raw, err := os.ReadFile(mfPath)
	if err != nil {
		add("manifest_file", "fail", err.Error())
		return res
	}

	// Check unknown manifest and action JSON keys (warn normally, fail under --strict).
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		add("json_syntax", "fail", "invalid JSON: "+err.Error())
		return res
	}
	known := knownLocalPluginJSONKeys(reflect.TypeOf(LocalPluginManifest{}))
	var unknownKeys []string
	for k := range rawMap {
		if !known[k] {
			unknownKeys = append(unknownKeys, k)
		}
	}
	var rawActions []map[string]json.RawMessage
	if raw := rawMap["message_actions"]; len(raw) > 0 && json.Unmarshal(raw, &rawActions) == nil {
		knownActionKeys := knownLocalPluginJSONKeys(reflect.TypeOf(LocalPluginMessageAction{}))
		for i, action := range rawActions {
			for k := range action {
				if !knownActionKeys[k] {
					unknownKeys = append(unknownKeys, fmt.Sprintf("message_actions[%d].%s", i, k))
				}
			}
		}
	}
	sort.Strings(unknownKeys)
	if len(unknownKeys) > 0 {
		st := "warn"
		if strict {
			st = "fail"
		}
		add("unknown_fields", st, "unrecognized manifest fields: "+strings.Join(unknownKeys, ", "))
	}

	var mf LocalPluginManifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		add("manifest_schema", "fail", "parse plugin.json: "+err.Error())
		return res
	}
	if err := validateLocalPluginManifest(&mf, ""); err != nil {
		add("manifest_schema", "fail", err.Error())
		return res
	}

	sv := mf.SchemaVersion
	if sv == 0 {
		sv = 1
	}
	res.ID = mf.ID
	res.Name = mf.Name
	res.Kind = mf.Kind
	res.Version = mf.Version
	res.SchemaVersion = sv
	add("manifest_schema", "ok", fmt.Sprintf("id=%s kind=%s version=%s schema=v%d", mf.ID, mf.Kind, mf.Version, sv))

	// Manifest v2 recommendations / strict checks.
	if sv >= 2 {
		if mf.Permissions == nil || mf.Permissions.Access == "" {
			st := "warn"
			if strict {
				st = "fail"
			}
			add("permissions", st, "schema_version 2 should declare permissions.access (read_only | read_write)")
		} else {
			add("permissions", "ok", "access="+mf.Permissions.Access)
		}
		if mf.MinCalicoVersion == "" {
			add("min_calico_version", "warn", "min_calico_version is recommended for schema_version 2")
		}
	} else if mf.Permissions != nil {
		add("permissions", "ok", "access="+orStr(mf.Permissions.Access, "(unspecified)"))
	}

	// Validate referenced sub-files (provider_file / agent_file).
	mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
	if mf.ProviderFile != "" {
		p, err := mgr.resolveSubSpecPath(mf.ProviderFile, cleanDir)
		if err != nil {
			add("provider_file", "fail", err.Error())
		} else if _, err := gitforge.LoadCLIProvider(p, thisComputer); err != nil {
			add("provider_file", "fail", err.Error())
		} else {
			add("provider_file", "ok", displayPathInHome(home, p))
		}
	}
	if mf.AgentFile != "" {
		p, err := mgr.resolveSubSpecPath(mf.AgentFile, cleanDir)
		if err != nil {
			add("agent_file", "fail", err.Error())
		} else if _, err := loadAgentPluginFile(p); err != nil {
			add("agent_file", "fail", err.Error())
		} else {
			add("agent_file", "ok", displayPathInHome(home, p))
		}
	}

	// Compatibility and prerequisite checks (min_calico_version, requires.os, requires.bins, requires.min_versions).
	compat := evaluatePluginCompat(&mf, home, strict)
	for _, c := range compat.Checks {
		add(c.Name, c.Status, c.Message)
	}

	// Check local command executables referenced by the manifest.
	cfgPath := filepath.Join(cleanDir, "config.json")
	if mf.ConfigFile != "" {
		cfgPath = mgr.resolvePlaceholderPath(mf.ConfigFile, cleanDir, cfgPath)
	}
	cmds := mgr.collectPreviewCommands(&mf)
	cmdNames := make([]string, 0, len(cmds))
	for k := range cmds {
		cmdNames = append(cmdNames, k)
	}
	sort.Strings(cmdNames)
	for _, k := range cmdNames {
		addItem := mgr.checkCommandExecutable(k, cmds[k], cleanDir, cfgPath, false)
		add(addItem.Name, addItem.Status, addItem.Message)
	}

	return res
}

// ValidatePluginDir validates a single local plugin directory (plugin.json) or
// a multi-plugin pack directory (calico-plugins.json).
func ValidatePluginDir(dir, calicoDir, home string, strict bool) ([]LocalPluginValidateResult, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	if (dir == "~" || strings.HasPrefix(dir, "~/")) && home != "" {
		dir = expandIn(home, dir)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(absDir)
	if err != nil {
		return nil, fmt.Errorf("cannot access %s: %w", dir, err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}

	if _, err := os.Stat(filepath.Join(absDir, "plugin.json")); err == nil {
		return []LocalPluginValidateResult{validateOnePluginDir(absDir, calicoDir, home, strict)}, nil
	}

	packPath := filepath.Join(absDir, "calico-plugins.json")
	raw, err := os.ReadFile(packPath)
	if err != nil {
		return []LocalPluginValidateResult{validateOnePluginDir(absDir, calicoDir, home, strict)}, nil
	}
	if len(raw) > localPluginMaxManifestBytes {
		return nil, errors.New("calico-plugins.json is too large")
	}
	var pack localPluginPackManifest
	if err := json.Unmarshal(raw, &pack); err != nil {
		return nil, fmt.Errorf("parse calico-plugins.json: %w", err)
	}
	if len(pack.Plugins) == 0 {
		return nil, errors.New("calico-plugins.json lists no plugins")
	}
	if len(pack.Plugins) > localPluginMaxPackCount {
		return nil, fmt.Errorf("too many plugins in pack (max %d)", localPluginMaxPackCount)
	}
	results := make([]LocalPluginValidateResult, 0, len(pack.Plugins))
	for _, rel := range pack.Plugins {
		rel = strings.TrimSpace(rel)
		if rel == "" || filepath.IsAbs(rel) || hasPathTraversalSegment(rel) {
			return nil, fmt.Errorf("invalid plugin path %q in calico-plugins.json", rel)
		}
		full := filepath.Clean(filepath.Join(absDir, rel))
		if !isWithinDir(full, absDir) {
			return nil, fmt.Errorf("plugin path %q escapes pack root", rel)
		}
		results = append(results, validateOnePluginDir(filepath.Dir(full), calicoDir, home, strict))
	}
	return results, nil
}

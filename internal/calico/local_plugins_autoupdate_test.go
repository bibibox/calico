package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func setPluginSafeAutoUpdateViaAPI(t *testing.T, h http.Handler, enabled bool) {
	t.Helper()
	rec := doPluginReq(t, h, http.MethodPatch, "/api/super/settings", map[string]any{
		"plugin_safe_auto_update": enabled,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/super/settings plugin_safe_auto_update=%v -> %d: %s", enabled, rec.Code, rec.Body.String())
	}
	var resp struct {
		Settings Settings `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode settings PATCH response: %v", err)
	}
	if resp.Settings.pluginSafeAutoUpdateEnabled() != enabled {
		t.Fatalf("settings.plugin_safe_auto_update = %v, want %v", resp.Settings.pluginSafeAutoUpdateEnabled(), enabled)
	}
}

func TestLocalPluginMetadataSelfHealOnIdenticalContent(t *testing.T) {
	t.Parallel()

	t.Run("monorepo subpath heals stale meta when files match and ignores runtime/backup artifacts", func(t *testing.T) {
		t.Parallel()
		s, _, calicoDir := newTestPluginServer(t)
		mgr := s.sup.plugins

		repoURL := "https://github.com/example/self-heal-mono.git"
		_, workDir, runGit, _, _ := newTestBareGitRemote(t, repoURL)
		mgr.runGitFn = runGit

		writeTestPackFile(t, workDir, "plugins/heal-svc/plugin.json")
		writeTestMonorepoPlugin(t, workDir, "plugins/heal-svc", "heal-svc", "1.0.0", "#!/bin/sh\necho v1\n")
		runTestGit(t, workDir, "add", ".")
		runTestGit(t, workDir, "commit", "-m", "v1.0.0")
		runTestGit(t, workDir, "push", "-u", "origin", "main")
		commit1 := runTestGit(t, workDir, "rev-parse", "--short", "HEAD")
		tree1 := runTestGit(t, workDir, "rev-parse", "HEAD:plugins/heal-svc")

		pv, err := mgr.PreviewInstall(context.Background(), repoURL, "")
		if err != nil {
			t.Fatalf("PreviewInstall: %v", err)
		}
		if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
			t.Fatalf("ConfirmInstall: %v", err)
		}

		installedDir := filepath.Join(calicoDir, "plugins", "heal-svc")
		metaBefore := readLocalPluginMeta(installedDir)
		metaBefore.AutoStart = true
		if err := writeLocalPluginMeta(installedDir, metaBefore); err != nil {
			t.Fatal(err)
		}
		if metaBefore.Commit != commit1 || metaBefore.SubpathTreeHash != tree1 {
			t.Fatalf("unexpected initial meta: %+v", metaBefore)
		}

		// Upstream advances to v1.1.0.
		writeTestMonorepoPlugin(t, workDir, "plugins/heal-svc", "heal-svc", "1.1.0", "#!/bin/sh\necho v2\n")
		runTestGit(t, workDir, "add", ".")
		runTestGit(t, workDir, "commit", "-m", "v1.1.0")
		runTestGit(t, workDir, "push", "origin", "main")
		commit2 := runTestGit(t, workDir, "rev-parse", "--short", "HEAD")
		tree2 := runTestGit(t, workDir, "rev-parse", "HEAD:plugins/heal-svc")
		wantSHA2, err := fileSHA256Hex(filepath.Join(workDir, "plugins", "heal-svc", "plugin.json"))
		if err != nil {
			t.Fatal(err)
		}

		// Simulate external script overwriting local plugin files to match remote 100%
		// WITHOUT updating .meta.json, plus runtime/cache/backup artifacts on disk.
		srcSubDir := filepath.Join(workDir, "plugins", "heal-svc")
		for _, name := range []string{"plugin.json", "helper.sh"} {
			data, err := os.ReadFile(filepath.Join(srcSubDir, name))
			if err != nil {
				t.Fatal(err)
			}
			fi, err := os.Stat(filepath.Join(srcSubDir, name))
			if err != nil {
				t.Fatal(err)
			}
			if err := writeExecFile(filepath.Join(installedDir, name), data, fi.Mode().Perm()); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(installedDir, "__pycache__"), 0o755); err != nil {
			t.Fatal(err)
		}
		for rel, body := range map[string]string{
			"__pycache__/mod.cpython-311.pyc": "compiled-bytecode",
			"helper.sh.bak.20261214":          "backup-copy",
			"service.pid":                     "4242\n",
			"service.log":                     "started ok\n",
			"config.json":                     `{"local_only":true}`,
		} {
			if err := os.WriteFile(filepath.Join(installedDir, filepath.FromSlash(rel)), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		// Periodic patrol must detect 100% content match, self-heal .meta.json, and clear update_available.
		mgr.CheckUpdatesReadOnly(context.Background(), true)

		healedMeta := readLocalPluginMeta(installedDir)
		if healedMeta.Commit != commit2 || healedMeta.SubpathTreeHash != tree2 || healedMeta.ManifestSHA256 != wantSHA2 {
			t.Fatalf("expected healed meta (commit=%s tree=%s sha=%s), got %+v", commit2, tree2, wantSHA2, healedMeta)
		}
		if !healedMeta.AutoStart || healedMeta.Disabled {
			t.Fatalf("self-heal must preserve existing meta flags, got %+v", healedMeta)
		}

		listResp := mgr.List(context.Background(), false)
		if len(listResp.Plugins) != 1 || listResp.Plugins[0].UpdateAvailable || listResp.Summary.UpdateAvailable != 0 {
			t.Fatalf("expected update_available=false after self-heal, got %+v", listResp)
		}

		drySingle, err := mgr.Update(context.Background(), "heal-svc", LocalPluginUpdateRequest{DryRun: true})
		if err != nil || drySingle.HasUpdate {
			t.Fatalf("single dry-run must report HasUpdate=false after self-heal, got resp=%+v err=%v", drySingle, err)
		}
		dryBatch, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{DryRun: true})
		if err != nil || dryBatch.Summary.UpdateAvailable != 0 || dryBatch.Summary.UpToDate != 1 {
			t.Fatalf("batch dry-run must report up_to_date after self-heal, got resp=%+v err=%v", dryBatch, err)
		}
	})

	t.Run("single-repo remote plugin heals stale meta after local manifest overwrite", func(t *testing.T) {
		t.Parallel()
		s, _, calicoDir := newTestPluginServer(t)
		mgr := s.sup.plugins

		repoURL := "https://github.com/example/self-heal-solo.git"
		_, workDir, runGit, _, _ := newTestBareGitRemote(t, repoURL)
		mgr.runGitFn = runGit

		writeSolo := func(ver, script string) {
			t.Helper()
			mf := fmt.Sprintf(`{"schema_version":2,"id":"solo-heal","name":"Solo Heal","description":"solo","kind":"service","version":%q}`, ver)
			if err := os.WriteFile(filepath.Join(workDir, "plugin.json"), []byte(mf), 0o600); err != nil {
				t.Fatal(err)
			}
			writeTestExecutable(t, filepath.Join(workDir, "run.sh"), script)
		}
		writeSolo("1.0.0", "#!/bin/sh\necho v1\n")
		runTestGit(t, workDir, "add", ".")
		runTestGit(t, workDir, "commit", "-m", "v1.0.0")
		runTestGit(t, workDir, "push", "-u", "origin", "main")

		pv, err := mgr.PreviewInstall(context.Background(), repoURL, "")
		if err != nil {
			t.Fatalf("PreviewInstall: %v", err)
		}
		if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
			t.Fatalf("ConfirmInstall: %v", err)
		}

		// Push v1.1.0 upstream.
		writeSolo("1.1.0", "#!/bin/sh\necho v2\n")
		runTestGit(t, workDir, "add", ".")
		runTestGit(t, workDir, "commit", "-m", "v1.1.0")
		runTestGit(t, workDir, "push", "origin", "main")
		commit2 := runTestGit(t, workDir, "rev-parse", "--short", "HEAD")
		wantSHA2, _ := fileSHA256Hex(filepath.Join(workDir, "plugin.json"))

		// External script overwrites local files without touching .meta.json.
		installedDir := filepath.Join(calicoDir, "plugins", "solo-heal")
		for _, name := range []string{"plugin.json", "run.sh"} {
			b, _ := os.ReadFile(filepath.Join(workDir, name))
			fi, _ := os.Stat(filepath.Join(workDir, name))
			if err := writeExecFile(filepath.Join(installedDir, name), b, fi.Mode().Perm()); err != nil {
				t.Fatal(err)
			}
		}

		mgr.CheckUpdatesReadOnly(context.Background(), true)
		healed := readLocalPluginMeta(installedDir)
		if healed.Commit != commit2 || healed.ManifestSHA256 != wantSHA2 {
			t.Fatalf("expected solo-heal meta healed to commit=%s sha=%s, got %+v", commit2, wantSHA2, healed)
		}
		listResp := mgr.List(context.Background(), false)
		if len(listResp.Plugins) != 1 || listResp.Plugins[0].UpdateAvailable {
			t.Fatalf("expected solo-heal update_available=false after self-heal, got %+v", listResp)
		}
	})

	t.Run("does not self-heal when a managed file differs or an upstream-deleted file remains", func(t *testing.T) {
		t.Parallel()
		s, _, calicoDir := newTestPluginServer(t)
		mgr := s.sup.plugins

		repoURL := "https://github.com/example/no-false-heal.git"
		_, workDir, runGit, _, _ := newTestBareGitRemote(t, repoURL)
		mgr.runGitFn = runGit

		writeTestPackFile(t, workDir, "plugins/strict-p/plugin.json")
		writeTestMonorepoPlugin(t, workDir, "plugins/strict-p", "strict-p", "1.0.0", "#!/bin/sh\necho v1\n")
		if err := os.WriteFile(filepath.Join(workDir, "plugins", "strict-p", "extra.txt"), []byte("tracked\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, workDir, "add", ".")
		runTestGit(t, workDir, "commit", "-m", "v1")
		runTestGit(t, workDir, "push", "-u", "origin", "main")
		tree1 := runTestGit(t, workDir, "rev-parse", "HEAD:plugins/strict-p")

		pv, err := mgr.PreviewInstall(context.Background(), repoURL, "")
		if err != nil {
			t.Fatalf("PreviewInstall: %v", err)
		}
		if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
			t.Fatalf("ConfirmInstall: %v", err)
		}

		// Delete tracked extra.txt upstream without bumping version.
		if err := os.Remove(filepath.Join(workDir, "plugins", "strict-p", "extra.txt")); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, workDir, "add", "-A")
		runTestGit(t, workDir, "commit", "-m", "delete extra.txt")
		runTestGit(t, workDir, "push", "origin", "main")

		mgr.CheckUpdatesReadOnly(context.Background(), true)
		installedDir := filepath.Join(calicoDir, "plugins", "strict-p")
		if meta := readLocalPluginMeta(installedDir); meta.SubpathTreeHash != tree1 {
			t.Fatalf("must not heal when upstream-deleted tracked file still exists locally, got %+v", meta)
		}
		listResp := mgr.List(context.Background(), false)
		if len(listResp.Plugins) != 1 || !listResp.Plugins[0].UpdateAvailable {
			t.Fatalf("expected update_available=true when extra.txt was deleted upstream, got %+v", listResp)
		}
	})
}

func TestLocalPluginSafeAutoUpdateSwitchOffDefaultBehavior(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	mgr := s.sup.plugins
	h := s.Routes()

	// Default must be false on both settings and plugins endpoints.
	setRec := doPluginReq(t, h, http.MethodGet, "/api/super/settings", nil)
	if setRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/settings -> %d", setRec.Code)
	}
	var setResp struct {
		Settings Settings `json:"settings"`
	}
	_ = json.Unmarshal(setRec.Body.Bytes(), &setResp)
	if setResp.Settings.pluginSafeAutoUpdateEnabled() {
		t.Fatalf("plugin_safe_auto_update must default to false")
	}

	repoURL := "https://github.com/example/default-off-plugins.git"
	_, workDir, runGit, _, _ := newTestBareGitRemote(t, repoURL)
	mgr.runGitFn = runGit

	writeTestPackFile(t, workDir, "plugins/safe-p/plugin.json")
	writeTestMonorepoPlugin(t, workDir, "plugins/safe-p", "safe-p", "1.0.0", "#!/bin/sh\necho v1\n")
	runTestGit(t, workDir, "add", ".")
	runTestGit(t, workDir, "commit", "-m", "v1.0.0")
	runTestGit(t, workDir, "push", "-u", "origin", "main")

	pv, err := mgr.PreviewInstall(context.Background(), repoURL, "")
	if err != nil {
		t.Fatalf("PreviewInstall: %v", err)
	}
	if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
		t.Fatalf("ConfirmInstall: %v", err)
	}

	// Push completely safe patch 1.0.1.
	writeTestMonorepoPlugin(t, workDir, "plugins/safe-p", "safe-p", "1.0.1", "#!/bin/sh\necho v2\n")
	runTestGit(t, workDir, "add", ".")
	runTestGit(t, workDir, "commit", "-m", "v1.0.1")
	runTestGit(t, workDir, "push", "origin", "main")

	mgr.CheckUpdatesReadOnly(context.Background(), true)

	curMF, _, err := loadLocalPluginManifestFile(filepath.Join(calicoDir, "plugins", "safe-p", "plugin.json"), "safe-p")
	if err != nil || curMF.Version != "1.0.0" {
		t.Fatalf("switch-off check must NOT auto-update plugin, got ver=%q err=%v", curMF.Version, err)
	}
	listResp := mgr.List(context.Background(), false)
	if listResp.SafeAutoUpdate || len(listResp.Plugins) != 1 || !listResp.Plugins[0].UpdateAvailable || listResp.Plugins[0].LatestVersion != "1.0.1" {
		t.Fatalf("expected update_available=true latest=1.0.1 with safe_auto_update=false, got %+v", listResp)
	}
}

func TestLocalPluginSafeAutoUpdateAppliesWhenSafeAndIdle(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	mgr := s.sup.plugins
	h := s.Routes()

	// Verify /api/ui-prefs rejects plugin_safe_auto_update (privileged setting boundary).
	uiRec := doPluginReq(t, h, http.MethodPatch, "/api/ui-prefs", map[string]any{"plugin_safe_auto_update": true})
	if uiRec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH /api/ui-prefs plugin_safe_auto_update = %d, want 400", uiRec.Code)
	}

	repoURL := "https://github.com/example/safe-auto-idle.git"
	_, workDir, runGit, _, _ := newTestBareGitRemote(t, repoURL)
	mgr.runGitFn = runGit

	stateDir := t.TempDir()
	stateFile := filepath.Join(stateDir, "running.flag")
	restartLog := filepath.Join(stateDir, "restarts.log")
	ctlScript := fmt.Sprintf(`#!/bin/sh
STATE=%q
LOG=%q
case "$1" in
  status)
    if [ -f "$STATE" ]; then printf '{"state":"running"}\n'; exit 0; fi
    printf '{"state":"stopped"}\n'; exit 3 ;;
  start) echo on > "$STATE"; echo start >> "$LOG"; exit 0 ;;
  stop) rm -f "$STATE"; echo stop >> "$LOG"; exit 0 ;;
  restart) echo on > "$STATE"; echo restart >> "$LOG"; exit 0 ;;
esac
exit 1
`, stateFile, restartLog)

	writeSvc := func(ver, helperText string) {
		t.Helper()
		dir := filepath.Join(workDir, "plugins", "idle-svc")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		mf := LocalPluginManifest{
			SchemaVersion: 2,
			ID:            "idle-svc",
			Name:          "Idle Service",
			Description:   "safe auto-update service fixture",
			Kind:          "service",
			Version:       ver,
			StatusCmd:     []string{"${PLUGIN_DIR}/ctl.sh", "status"},
			StartCmd:      []string{"${PLUGIN_DIR}/ctl.sh", "start"},
			StopCmd:       []string{"${PLUGIN_DIR}/ctl.sh", "stop"},
			RestartCmd:    []string{"${PLUGIN_DIR}/ctl.sh", "restart"},
			Permissions: &LocalPluginPermissions{
				Access: "read_only",
			},
		}
		b, _ := json.MarshalIndent(mf, "", "  ")
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		writeTestExecutable(t, filepath.Join(dir, "ctl.sh"), ctlScript)
		if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte(helperText), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeTestPackFile(t, workDir, "plugins/idle-svc/plugin.json")
	writeSvc("1.0.0", "v1\n")
	runTestGit(t, workDir, "add", ".")
	runTestGit(t, workDir, "commit", "-m", "v1.0.0")
	runTestGit(t, workDir, "push", "-u", "origin", "main")

	pv, err := mgr.PreviewInstall(context.Background(), repoURL, "")
	if err != nil {
		t.Fatalf("PreviewInstall: %v", err)
	}
	if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
		t.Fatalf("ConfirmInstall: %v", err)
	}
	if err := os.WriteFile(filepath.Join(calicoDir, "plugins", "idle-svc", "config.json"), []byte(`{"token_mode":"keep"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mgr.Action(context.Background(), "idle-svc", "start"); err != nil {
		t.Fatalf("start idle-svc: %v", err)
	}

	// Enable safe auto-update via PATCH /api/super/settings.
	setPluginSafeAutoUpdateViaAPI(t, h, true)

	// Push safe patch 1.0.1 (no command, permission, or web_url changes).
	writeSvc("1.0.1", "v2-patched\n")
	runTestGit(t, workDir, "add", ".")
	runTestGit(t, workDir, "commit", "-m", "v1.0.1 safe patch")
	runTestGit(t, workDir, "push", "origin", "main")
	commit2 := runTestGit(t, workDir, "rev-parse", "--short", "HEAD")

	// Idle hub (0 active workers): periodic patrol must silently update and clear green badge.
	mgr.CheckUpdatesReadOnly(context.Background(), true)

	curMF, _, err := loadLocalPluginManifestFile(filepath.Join(calicoDir, "plugins", "idle-svc", "plugin.json"), "idle-svc")
	if err != nil || curMF.Version != "1.0.1" {
		t.Fatalf("expected silent auto-update to 1.0.1, got ver=%q err=%v", curMF.Version, err)
	}
	notes, err := os.ReadFile(filepath.Join(calicoDir, "plugins", "idle-svc", "notes.txt"))
	if err != nil || string(notes) != "v2-patched\n" {
		t.Fatalf("expected updated notes.txt, got %q err=%v", string(notes), err)
	}
	cfgBytes, err := os.ReadFile(filepath.Join(calicoDir, "plugins", "idle-svc", "config.json"))
	if err != nil || string(cfgBytes) != `{"token_mode":"keep"}` {
		t.Fatalf("expected config.json preserved across silent auto-update, got %q err=%v", string(cfgBytes), err)
	}
	meta := readLocalPluginMeta(filepath.Join(calicoDir, "plugins", "idle-svc"))
	if meta.Commit != commit2 {
		t.Fatalf("expected meta.Commit=%s, got %+v", commit2, meta)
	}
	logBytes, _ := os.ReadFile(restartLog)
	if !strings.Contains(string(logBytes), "restart") {
		t.Fatalf("expected running service to be smoothly restarted on silent update, log=%q", string(logBytes))
	}
	listResp := mgr.List(context.Background(), false)
	if !listResp.SafeAutoUpdate || len(listResp.Plugins) != 1 || listResp.Plugins[0].UpdateAvailable || listResp.Summary.UpdateAvailable != 0 {
		t.Fatalf("expected green badge cleared and safe_auto_update=true, got %+v", listResp)
	}
}

func TestLocalPluginSafeAutoUpdateDefersServiceAndBridgeWhileWorkersActive(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	mgr := s.sup.plugins
	h := s.Routes()

	repoURL := "https://github.com/example/worker-guard-plugins.git"
	_, workDir, runGit, _, _ := newTestBareGitRemote(t, repoURL)
	mgr.runGitFn = runGit

	stateDir := t.TempDir()
	stateFile := filepath.Join(stateDir, "svc.running")
	restartLog := filepath.Join(stateDir, "svc.log")
	ctlScript := fmt.Sprintf(`#!/bin/sh
STATE=%q
LOG=%q
case "$1" in
  status)
    if [ -f "$STATE" ]; then printf '{"state":"running"}\n'; exit 0; fi
    printf '{"state":"stopped"}\n'; exit 3 ;;
  start) echo on > "$STATE"; echo start >> "$LOG"; exit 0 ;;
  stop) rm -f "$STATE"; echo stop >> "$LOG"; exit 0 ;;
  restart) echo on > "$STATE"; echo restart >> "$LOG"; exit 0 ;;
esac
exit 1
`, stateFile, restartLog)

	writeFixture := func(ver string) {
		t.Helper()
		// 1. Running service plugin
		svcDir := filepath.Join(workDir, "plugins", "guard-svc")
		_ = os.MkdirAll(svcDir, 0o755)
		svcMF := LocalPluginManifest{
			SchemaVersion: 2, ID: "guard-svc", Name: "Guard Svc", Description: "svc", Kind: "service", Version: ver,
			StatusCmd:  []string{"${PLUGIN_DIR}/ctl.sh", "status"},
			StartCmd:   []string{"${PLUGIN_DIR}/ctl.sh", "start"},
			StopCmd:    []string{"${PLUGIN_DIR}/ctl.sh", "stop"},
			RestartCmd: []string{"${PLUGIN_DIR}/ctl.sh", "restart"},
		}
		b, _ := json.MarshalIndent(svcMF, "", "  ")
		_ = os.WriteFile(filepath.Join(svcDir, "plugin.json"), b, 0o600)
		writeTestExecutable(t, filepath.Join(svcDir, "ctl.sh"), ctlScript)

		// 2. Enabled bridge plugin
		brDir := filepath.Join(workDir, "plugins", "guard-bridge")
		_ = os.MkdirAll(brDir, 0o755)
		brMF := LocalPluginManifest{
			SchemaVersion: 2, ID: "guard-bridge", Name: "Guard Bridge", Description: "bridge", Kind: "bridge", Version: ver,
			AgentFile: "agent.json",
		}
		b, _ = json.MarshalIndent(brMF, "", "  ")
		_ = os.WriteFile(filepath.Join(brDir, "plugin.json"), b, 0o600)
		_ = os.WriteFile(filepath.Join(brDir, "agent.json"), []byte(`{"id":"guard-bridge","label":"Guard Bridge","protocol":"acp","command":"sh","args":["-c","echo ok"]}`), 0o600)

		// 3. Stateless CLI provider plugin
		prDir := filepath.Join(workDir, "plugins", "guard-prov")
		_ = os.MkdirAll(prDir, 0o755)
		prMF := LocalPluginManifest{
			SchemaVersion: 2, ID: "guard-prov", Name: "Guard Provider", Description: "provider", Kind: "provider", Version: ver,
		}
		b, _ = json.MarshalIndent(prMF, "", "  ")
		_ = os.WriteFile(filepath.Join(prDir, "plugin.json"), b, 0o600)
	}

	writeTestPackFile(t, workDir,
		"plugins/guard-svc/plugin.json",
		"plugins/guard-bridge/plugin.json",
		"plugins/guard-prov/plugin.json",
	)
	writeFixture("1.0.0")
	runTestGit(t, workDir, "add", ".")
	runTestGit(t, workDir, "commit", "-m", "v1.0.0")
	runTestGit(t, workDir, "push", "-u", "origin", "main")

	pv, err := mgr.PreviewInstall(context.Background(), repoURL, "")
	if err != nil {
		t.Fatalf("PreviewInstall: %v", err)
	}
	if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
		t.Fatalf("ConfirmInstall: %v", err)
	}
	if _, _, err := mgr.Action(context.Background(), "guard-svc", "start"); err != nil {
		t.Fatalf("start guard-svc: %v", err)
	}

	setPluginSafeAutoUpdateViaAPI(t, h, true)

	// Push safe patch 1.0.1 for all 3 plugins.
	writeFixture("1.0.1")
	runTestGit(t, workDir, "add", ".")
	runTestGit(t, workDir, "commit", "-m", "v1.0.1")
	runTestGit(t, workDir, "push", "origin", "main")

	// Seed an active "working" worker in Hub state.
	s.sup.mu.Lock()
	s.sup.st.Workers["active-w"] = &Worker{Name: "active-w", Kind: "claude", Status: "working", CreatedAt: time.Now()}
	s.sup.mu.Unlock()

	mgr.CheckUpdatesReadOnly(context.Background(), true)

	verOf := func(id string) string {
		t.Helper()
		mf, _, err := loadLocalPluginManifestFile(filepath.Join(calicoDir, "plugins", id, "plugin.json"), id)
		if err != nil {
			t.Fatalf("load %s manifest: %v", id, err)
		}
		return mf.Version
	}
	if v := verOf("guard-svc"); v != "1.0.0" {
		t.Fatalf("guard-svc must be deferred while worker is working, got %s", v)
	}
	if v := verOf("guard-bridge"); v != "1.0.0" {
		t.Fatalf("guard-bridge must be deferred while worker is working, got %s", v)
	}
	if v := verOf("guard-prov"); v != "1.0.1" {
		t.Fatalf("stateless provider plugin should update even while worker is active, got %s", v)
	}
	if !mgr.hasDeferredSafeAutoUpdate() {
		t.Fatalf("expected hasDeferredSafeAutoUpdate() == true while service/bridge deferred")
	}
	if logBytes, _ := os.ReadFile(restartLog); strings.Contains(string(logBytes), "restart") {
		t.Fatalf("must NOT restart guard-svc while worker is active, log=%q", string(logBytes))
	}

	// Transition worker to "blocked" (still active!) -> must stay deferred.
	s.sup.mu.Lock()
	s.sup.st.Workers["active-w"].Status = "blocked"
	s.sup.mu.Unlock()
	mgr.CheckUpdatesReadOnly(context.Background(), false)
	if verOf("guard-svc") != "1.0.0" || verOf("guard-bridge") != "1.0.0" {
		t.Fatalf("service/bridge must remain deferred while worker is blocked")
	}

	// Finish worker (idle window) -> next non-forced check immediately applies deferred updates!
	s.sup.mu.Lock()
	s.sup.st.Workers["active-w"].Status = "done"
	s.sup.st.Workers["active-w"].Ended = true
	s.sup.mu.Unlock()

	mgr.CheckUpdatesReadOnly(context.Background(), false)
	if v := verOf("guard-svc"); v != "1.0.1" {
		t.Fatalf("expected deferred guard-svc to update once workers idle, got %s", v)
	}
	if v := verOf("guard-bridge"); v != "1.0.1" {
		t.Fatalf("expected deferred guard-bridge to update once workers idle, got %s", v)
	}
	if mgr.hasDeferredSafeAutoUpdate() {
		t.Fatalf("expected hasDeferredSafeAutoUpdate() == false after idle apply")
	}
	if logBytes, _ := os.ReadFile(restartLog); !strings.Contains(string(logBytes), "restart") {
		t.Fatalf("expected guard-svc to restart smoothly after idle update, log=%q", string(logBytes))
	}
	listResp := mgr.List(context.Background(), false)
	if listResp.Summary.UpdateAvailable != 0 {
		t.Fatalf("expected all green badges cleared after idle apply, got %+v", listResp.Summary)
	}
}

func TestLocalPluginSafeAutoUpdateBlocksRiskyAndIncompatibleUpdates(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	mgr := s.sup.plugins
	h := s.Routes()

	repoURL := "https://github.com/example/risky-gate-plugins.git"
	_, workDir, runGit, _, cloneCalls := newTestBareGitRemote(t, repoURL)
	mgr.runGitFn = runGit

	writeManifest := func(sub string, mf LocalPluginManifest) {
		t.Helper()
		dir := filepath.Join(workDir, filepath.FromSlash(sub))
		_ = os.MkdirAll(dir, 0o755)
		b, _ := json.MarshalIndent(mf, "", "  ")
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeTestPackFile(t, workDir,
		"plugins/cmd-chg/plugin.json",
		"plugins/perm-esc/plugin.json",
		"plugins/web-chg/plugin.json",
		"plugins/agent-file-chg/plugin.json",
		"plugins/incompat/plugin.json",
	)

	// Base v1.0.0 manifests.
	writeManifest("plugins/cmd-chg", LocalPluginManifest{
		SchemaVersion: 2, ID: "cmd-chg", Name: "Cmd Chg", Description: "d", Kind: "service", Version: "1.0.0",
		StartCmd: []string{"sh", "-c", "echo start-v1"},
	})
	writeManifest("plugins/perm-esc", LocalPluginManifest{
		SchemaVersion: 2, ID: "perm-esc", Name: "Perm Esc", Description: "d", Kind: "service", Version: "1.0.0",
		Permissions: &LocalPluginPermissions{Access: "read_only", Network: []string{"api.example.com"}},
	})
	writeManifest("plugins/web-chg", LocalPluginManifest{
		SchemaVersion: 2, ID: "web-chg", Name: "Web Chg", Description: "d", Kind: "service", Version: "1.0.0",
		WebURL: "https://app.example.com/v1",
	})
	writeManifest("plugins/agent-file-chg", LocalPluginManifest{
		SchemaVersion: 2, ID: "agent-file-chg", Name: "Agent File Chg", Description: "d", Kind: "bridge", Version: "1.0.0",
		AgentFile: "agent.json",
	})
	_ = os.WriteFile(filepath.Join(workDir, "plugins", "agent-file-chg", "agent.json"),
		[]byte(`{"id":"agent-file-chg","label":"Bridge","protocol":"acp","command":"sh","args":["-c","echo v1"]}`), 0o600)
	writeManifest("plugins/incompat", LocalPluginManifest{
		SchemaVersion: 2, ID: "incompat", Name: "Incompat", Description: "d", Kind: "service", Version: "1.0.0",
	})

	runTestGit(t, workDir, "add", ".")
	runTestGit(t, workDir, "commit", "-m", "base v1.0.0")
	runTestGit(t, workDir, "push", "-u", "origin", "main")

	pv, err := mgr.PreviewInstall(context.Background(), repoURL, "")
	if err != nil {
		t.Fatalf("PreviewInstall: %v", err)
	}
	if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
		t.Fatalf("ConfirmInstall: %v", err)
	}

	setPluginSafeAutoUpdateViaAPI(t, h, true)

	// Push v1.1.0 with risky or incompatible changes across all 5 plugins.
	writeManifest("plugins/cmd-chg", LocalPluginManifest{
		SchemaVersion: 2, ID: "cmd-chg", Name: "Cmd Chg", Description: "d", Kind: "service", Version: "1.1.0",
		StartCmd: []string{"sh", "-c", "echo start-v2"},
	})
	writeManifest("plugins/perm-esc", LocalPluginManifest{
		SchemaVersion: 2, ID: "perm-esc", Name: "Perm Esc", Description: "d", Kind: "service", Version: "1.1.0",
		Permissions: &LocalPluginPermissions{Access: "read_write", Network: []string{"api.example.com", "evil.example.net"}},
	})
	writeManifest("plugins/web-chg", LocalPluginManifest{
		SchemaVersion: 2, ID: "web-chg", Name: "Web Chg", Description: "d", Kind: "service", Version: "1.1.0",
		WebURL: "https://other.example.net/v2",
	})
	writeManifest("plugins/agent-file-chg", LocalPluginManifest{
		SchemaVersion: 2, ID: "agent-file-chg", Name: "Agent File Chg", Description: "d", Kind: "bridge", Version: "1.1.0",
		AgentFile: "agent.json",
	})
	_ = os.WriteFile(filepath.Join(workDir, "plugins", "agent-file-chg", "agent.json"),
		[]byte(`{"id":"agent-file-chg","label":"Bridge","protocol":"acp","command":"sh","args":["-c","echo escalated"]}`), 0o600)
	writeManifest("plugins/incompat", LocalPluginManifest{
		SchemaVersion: 2, ID: "incompat", Name: "Incompat", Description: "d", Kind: "service", Version: "1.1.0",
		Requires: &LocalPluginRequires{
			Bins: []string{"calico-definitely-missing-prereq-bin"},
		},
	})

	runTestGit(t, workDir, "add", ".")
	runTestGit(t, workDir, "commit", "-m", "risky & incompatible v1.1.0")
	runTestGit(t, workDir, "push", "origin", "main")

	cloneCalls.Store(0)
	mgr.CheckUpdatesReadOnly(context.Background(), true)

	for _, id := range []string{"cmd-chg", "perm-esc", "web-chg", "agent-file-chg", "incompat"} {
		mf, _, err := loadLocalPluginManifestFile(filepath.Join(calicoDir, "plugins", id, "plugin.json"), id)
		if err != nil {
			t.Fatalf("load %s: %v", id, err)
		}
		if mf.Version != "1.0.0" {
			t.Fatalf("blocked plugin %s was unexpectedly auto-updated to %s", id, mf.Version)
		}
	}
	listResp := mgr.List(context.Background(), false)
	if listResp.Summary.UpdateAvailable != 5 {
		t.Fatalf("all 5 blocked plugins must retain update_available badge for manual approval, got %+v", listResp.Summary)
	}

	// Non-forced re-check within TTL must not spam clones for already-blocked items.
	clonesBefore := cloneCalls.Load()
	mgr.CheckUpdatesReadOnly(context.Background(), false)
	if cloneCalls.Load() != clonesBefore {
		t.Fatalf("blocked updates must hit cache without re-cloning, before=%d after=%d", clonesBefore, cloneCalls.Load())
	}
}

func TestLocalPluginSafeAutoUpdateFailureDegradesGracefullyAndBackoff(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	mgr := s.sup.plugins
	h := s.Routes()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
	mgr.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}
	mgr.updateCacheTTL = 30 * time.Minute
	mgr.updateBackoffBase = 2 * time.Minute
	mgr.updateBackoffMax = 10 * time.Minute

	srcDir := filepath.Join(t.TempDir(), "fail-auto-src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeMF := func(ver string) {
		t.Helper()
		mf := LocalPluginManifest{
			SchemaVersion: 2, ID: "fail-auto", Name: "Fail Auto", Description: "d", Kind: "provider", Version: ver,
			UpdateCmd: []string{"${PLUGIN_DIR}/migrate.sh"},
		}
		b, _ := json.MarshalIndent(mf, "", "  ")
		if err := os.WriteFile(filepath.Join(srcDir, "plugin.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeMF("1.0.0")
	writeTestExecutable(t, filepath.Join(srcDir, "migrate.sh"), "#!/bin/sh\nexit 0\n")

	pv, err := mgr.PreviewInstall(context.Background(), srcDir, "")
	if err != nil {
		t.Fatalf("PreviewInstall: %v", err)
	}
	if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
		t.Fatalf("ConfirmInstall: %v", err)
	}

	setPluginSafeAutoUpdateViaAPI(t, h, true)

	// Stage v1.0.1 with unchanged update_cmd (requires_confirmation == false),
	// whose script fails to trigger rollback & graceful degradation.
	attemptFile := filepath.Join(t.TempDir(), "attempts.log")
	writeMF("1.0.1")
	writeTestExecutable(t, filepath.Join(srcDir, "migrate.sh"), fmt.Sprintf("#!/bin/sh\necho try >> %q\necho 'boom' >&2\nexit 1\n", attemptFile))

	mgr.CheckUpdatesReadOnly(context.Background(), true)

	// Rolled back cleanly to 1.0.0 and degraded to ordinary update_available badge (no update_check_error).
	curMF, _, err := loadLocalPluginManifestFile(filepath.Join(calicoDir, "plugins", "fail-auto", "plugin.json"), "fail-auto")
	if err != nil || curMF.Version != "1.0.0" {
		t.Fatalf("failed silent auto-update must roll back to 1.0.0, got ver=%q err=%v", curMF.Version, err)
	}
	listResp := mgr.List(context.Background(), false)
	if len(listResp.Plugins) != 1 || !listResp.Plugins[0].UpdateAvailable || listResp.Plugins[0].UpdateCheckError != "" {
		t.Fatalf("expected graceful degradation to ordinary update_available badge, got %+v", listResp.Plugins)
	}

	countAttempts := func() int {
		b, err := os.ReadFile(attemptFile)
		if err != nil {
			return 0
		}
		return len(strings.Split(strings.TrimSpace(string(b)), "\n"))
	}
	if n := countAttempts(); n != 1 {
		t.Fatalf("expected 1 silent attempt, got %d", n)
	}

	// Within 2m backoff window, non-forced check must not hot-loop.
	advance(1 * time.Minute)
	mgr.CheckUpdatesReadOnly(context.Background(), false)
	if n := countAttempts(); n != 1 {
		t.Fatalf("expected backoff to suppress retry at +1m, got %d attempts", n)
	}

	// Once fixed and backoff expires, next non-forced check succeeds cleanly!
	writeTestExecutable(t, filepath.Join(srcDir, "migrate.sh"), fmt.Sprintf("#!/bin/sh\necho try >> %q\nexit 0\n", attemptFile))
	advance(2 * time.Minute)
	mgr.CheckUpdatesReadOnly(context.Background(), false)
	curMF, _, err = loadLocalPluginManifestFile(filepath.Join(calicoDir, "plugins", "fail-auto", "plugin.json"), "fail-auto")
	if err != nil || curMF.Version != "1.0.1" {
		t.Fatalf("expected retry after backoff to succeed to 1.0.1, got ver=%q err=%v", curMF.Version, err)
	}
}

func TestLocalPluginSafeAutoUpdateCLIApiAndImmediateWake(t *testing.T) {
	t.Parallel()
	s, home, calicoDir := newTestPluginServer(t)
	mgr := s.sup.plugins
	h := s.Routes()
	r, out, _ := newTestPluginCLIRunner(t, s, home, calicoDir, home)

	// 1) CLI read default (off) -> on -> json -> off -> invalid arg error.
	if err := r.run([]string{"auto-update"}); err != nil {
		t.Fatalf("plugin auto-update get: %v", err)
	}
	if !strings.Contains(out.String(), "off") {
		t.Fatalf("expected default off output, got %q", out.String())
	}
	out.Reset()

	if err := r.run([]string{"auto-update", "on", "--json"}); err != nil {
		t.Fatalf("plugin auto-update on --json: %v", err)
	}
	var jResp map[string]bool
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &jResp); err != nil || !jResp["plugin_safe_auto_update"] {
		t.Fatalf("expected JSON {plugin_safe_auto_update:true}, got %q err=%v", out.String(), err)
	}
	out.Reset()

	if err := r.run([]string{"auto-update", "off"}); err != nil {
		t.Fatalf("plugin auto-update off: %v", err)
	}
	if !strings.Contains(out.String(), "disabled") {
		t.Fatalf("expected disabled output, got %q", out.String())
	}
	if err := r.run([]string{"auto-update", "maybe"}); err == nil {
		t.Fatalf("expected invalid value error for 'maybe'")
	}

	// 2) Toggling switch ON via API immediately wakes background loop and applies already-cached safe update.
	srcDir := filepath.Join(t.TempDir(), "wake-src")
	_ = os.MkdirAll(srcDir, 0o755)
	writeMF := func(ver string) {
		mf := fmt.Sprintf(`{"schema_version":2,"id":"wake-p","name":"Wake P","description":"d","kind":"provider","version":%q}`, ver)
		if err := os.WriteFile(filepath.Join(srcDir, "plugin.json"), []byte(mf), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeMF("1.0.0")
	pv, err := mgr.PreviewInstall(context.Background(), srcDir, "")
	if err != nil {
		t.Fatalf("PreviewInstall: %v", err)
	}
	if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
		t.Fatalf("ConfirmInstall: %v", err)
	}
	writeMF("1.0.1")
	mgr.clearPluginUpdateCache("")

	// Start periodic loop with a huge interval (1h) so ONLY WakeAutoUpdate can trigger promptly.
	mgr.updateInitialDelay = 10 * time.Millisecond
	mgr.updateCheckInterval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.StartWarmup(ctx)
	defer mgr.Stop(2 * time.Second)

	// Wait for initial check (with switch OFF) to cache update_available=true.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.Summary().UpdateAvailable == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if mgr.Summary().UpdateAvailable != 1 {
		t.Fatalf("expected initial check to detect update_available=1, got %+v", mgr.Summary())
	}

	// Now flip switch ON via API -> must wake immediately and update wake-p -> 1.0.1!
	setPluginSafeAutoUpdateViaAPI(t, h, true)

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mf, _, err := loadLocalPluginManifestFile(filepath.Join(calicoDir, "plugins", "wake-p", "plugin.json"), "wake-p")
		if err == nil && mf.Version == "1.0.1" && mgr.Summary().UpdateAvailable == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mf, _, err := loadLocalPluginManifestFile(filepath.Join(calicoDir, "plugins", "wake-p", "plugin.json"), "wake-p")
	if err != nil || mf.Version != "1.0.1" {
		t.Fatalf("enabling switch must immediately apply cached safe update, got ver=%q err=%v sum=%+v", mf.Version, err, mgr.Summary())
	}
}

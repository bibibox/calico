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
	"sync/atomic"
	"testing"
	"time"
)

func TestResolvePluginUpdateSourceFallbackToRepoURL(t *testing.T) {
	t.Parallel()
	s, home, calicoDir := newTestPluginServer(t)
	h := s.Routes()

	// 1) Direct unit checks on resolvePluginUpdateSource / resolvePluginUpdateSourceInHome.
	existingDir := t.TempDir()
	missingDir := filepath.Join(t.TempDir(), "deleted-temp-clone")
	missingHomeRel := "~/tmp/deleted-plugin-clone"
	repoURL := "https://github.com/example/calico-plugins.git"

	cases := []struct {
		name     string
		it       *discoveredLocalPlugin
		wantSrc  string
		wantRef  string
		wantOK   bool
		wantSkip string
	}{
		{
			name: "existing local dir stays local",
			it: &discoveredLocalPlugin{
				id:  "p-exist",
				dir: filepath.Join(calicoDir, "plugins", "p-exist"),
				meta: LocalPluginMeta{
					Managed:    true,
					Source:     existingDir,
					SourceType: "local",
					RepoURL:    repoURL,
					Ref:        "main",
				},
			},
			wantSrc: existingDir,
			wantRef: "main",
			wantOK:  true,
		},
		{
			name: "missing local dir falls back to RepoURL",
			it: &discoveredLocalPlugin{
				id:  "p-gone",
				dir: filepath.Join(calicoDir, "plugins", "p-gone"),
				meta: LocalPluginMeta{
					Managed:    true,
					Source:     missingDir,
					SourceType: "local",
					RepoURL:    "https://token_secret_xyz@github.com/example/calico-plugins.git",
					Ref:        "main",
					Subpath:    "plugins/p-gone",
				},
			},
			wantSrc: repoURL,
			wantRef: "main",
			wantOK:  true,
		},
		{
			name: "missing tilde local dir falls back to RepoURL",
			it: &discoveredLocalPlugin{
				id:  "p-tilde",
				dir: filepath.Join(calicoDir, "plugins", "p-tilde"),
				meta: LocalPluginMeta{
					Managed:    true,
					Source:     missingHomeRel,
					SourceType: "local",
					RepoURL:    repoURL,
					Ref:        "HEAD",
				},
			},
			wantSrc: repoURL,
			wantRef: "",
			wantOK:  true,
		},
		{
			name: "missing local dir without RepoURL keeps original path so error surfaces",
			it: &discoveredLocalPlugin{
				id:  "p-norepo",
				dir: filepath.Join(calicoDir, "plugins", "p-norepo"),
				meta: LocalPluginMeta{
					Managed:    true,
					Source:     missingDir,
					SourceType: "local",
				},
			},
			wantSrc: missingDir,
			wantRef: "",
			wantOK:  true,
		},
		{
			name: "managed with empty Source but valid RepoURL uses RepoURL",
			it: &discoveredLocalPlugin{
				id:  "p-repo-only",
				dir: filepath.Join(calicoDir, "plugins", "p-repo-only"),
				meta: LocalPluginMeta{
					Managed: true,
					RepoURL: repoURL,
					Ref:     "release",
				},
			},
			wantSrc: repoURL,
			wantRef: "release",
			wantOK:  true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			src, ref, skip, ok := resolvePluginUpdateSourceInHome(tc.it, home)
			if ok != tc.wantOK || src != tc.wantSrc || ref != tc.wantRef {
				t.Fatalf("got (src=%q ref=%q skip=%q ok=%v), want (src=%q ref=%q ok=%v)",
					src, ref, skip, ok, tc.wantSrc, tc.wantRef, tc.wantOK)
			}
			if tc.wantSkip != "" && !strings.Contains(skip, tc.wantSkip) {
				t.Fatalf("skip=%q missing %q", skip, tc.wantSkip)
			}
		})
	}

	// 2) End-to-end install from temp local git subdir -> delete temp dir ->
	//    check & update seamlessly fall back to RepoURL + Subpath and self-heal .meta.json!
	tempCloneRoot := filepath.Join(t.TempDir(), "temp-install-clone")
	tempPluginSub := filepath.Join(tempCloneRoot, "plugins", "alpha-svc")
	remoteMirrorDir := t.TempDir()

	writeMF := func(dir, ver string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		raw := fmt.Sprintf(`{"schema_version":2,"id":"alpha-svc","name":"Alpha Service","description":"Fallback test plugin","kind":"service","version":%q}`, ver)
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeMF(tempPluginSub, "1.0.0")
	writeMF(filepath.Join(remoteMirrorDir, "plugins", "alpha-svc"), "1.3.0")

	var mu sync.Mutex
	cloneCount := 0
	s.sup.plugins.runGitFn = func(_ context.Context, cwd string, args ...string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if len(args) >= 2 && args[0] == "rev-parse" {
			switch args[1] {
			case "--is-inside-work-tree":
				return "true\n", nil
			case "--short":
				if cwd == tempPluginSub {
					return "aaa1111\n", nil
				}
				return "bbb2222\n", nil
			case "--abbrev-ref":
				return "main\n", nil
			case "--show-prefix":
				if cwd == tempPluginSub {
					return "plugins/alpha-svc/\n", nil
				}
				return "\n", nil
			}
		}
		if len(args) >= 3 && args[0] == "remote" && args[1] == "get-url" {
			return repoURL + "\n", nil
		}
		if len(args) >= 3 && args[0] == "clone" {
			srcURL := args[len(args)-2]
			dstDir := args[len(args)-1]
			if srcURL != repoURL {
				return "", fmt.Errorf("unexpected clone URL %q, want %q", srcURL, repoURL)
			}
			cloneCount++
			if err := copyPluginDirSafely(remoteMirrorDir, dstDir); err != nil {
				return "", err
			}
			return "", nil
		}
		return "", fmt.Errorf("unexpected git command: %v", args)
	}

	// Install from temp clone subdirectory.
	pv, err := s.sup.plugins.PreviewInstall(context.Background(), tempPluginSub, "")
	if err != nil {
		t.Fatalf("PreviewInstall temp subdir: %v", err)
	}
	if _, _, err := s.sup.plugins.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
		t.Fatalf("ConfirmInstall temp subdir: %v", err)
	}

	installedDir := filepath.Join(calicoDir, "plugins", "alpha-svc")
	metaBefore := readLocalPluginMeta(installedDir)
	if metaBefore.Source != tempPluginSub || metaBefore.RepoURL != repoURL || metaBefore.Subpath != "plugins/alpha-svc" {
		t.Fatalf("expected recorded temp source + RepoURL + Subpath, got %+v", metaBefore)
	}

	// Delete the historical temporary clone directory!
	if err := os.RemoveAll(tempCloneRoot); err != nil {
		t.Fatal(err)
	}

	// Batch dry-run update must fall back to RepoURL + Subpath and detect 1.0.0 -> 1.3.0.
	dryRec := doPluginReq(t, h, "POST", "/api/super/plugins/update", map[string]any{"dry_run": true})
	if dryRec.Code != http.StatusOK {
		t.Fatalf("POST /api/super/plugins/update dry_run -> %d: %s", dryRec.Code, dryRec.Body.String())
	}
	var dryResp LocalPluginBatchUpdateResponse
	if err := json.Unmarshal(dryRec.Body.Bytes(), &dryResp); err != nil {
		t.Fatalf("decode dryResp: %v", err)
	}
	if dryResp.PreviewToken == "" || dryResp.Summary.UpdateAvailable != 1 || dryResp.Summary.Failed != 0 {
		t.Fatalf("expected fallback dry-run to find 1 update, got %+v", dryResp)
	}
	if dryResp.Items[0].LatestVersion != "1.3.0" || dryResp.Items[0].Source != repoURL {
		t.Fatalf("unexpected fallback dry-run item: %+v", dryResp.Items[0])
	}

	// GET /api/super/plugins must reflect cached latest_version & update_available and display fallback repo URL.
	listRec := doPluginReq(t, h, "GET", "/api/super/plugins", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/plugins -> %d: %s", listRec.Code, listRec.Body.String())
	}
	var listResp LocalPluginsListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode listResp: %v", err)
	}
	if len(listResp.Plugins) != 1 || !listResp.Plugins[0].UpdateAvailable || listResp.Plugins[0].LatestVersion != "1.3.0" || listResp.Summary.UpdateAvailable != 1 {
		t.Fatalf("expected GET /api/super/plugins to expose update_available & latest_version=1.3.0, got %+v", listResp)
	}
	if !strings.Contains(listResp.Plugins[0].Source, repoURL) {
		t.Fatalf("expected view.Source to show fallback RepoURL %q, got %q", repoURL, listResp.Plugins[0].Source)
	}

	// Apply confirmed update -> self-heals .meta.json and clears update_available.
	applyRec := doPluginReq(t, h, "POST", "/api/super/plugins/update", map[string]any{
		"preview_token": dryResp.PreviewToken,
	})
	if applyRec.Code != http.StatusOK {
		t.Fatalf("POST /api/super/plugins/update apply -> %d: %s", applyRec.Code, applyRec.Body.String())
	}
	metaAfter := readLocalPluginMeta(installedDir)
	if metaAfter.Source != repoURL || metaAfter.SourceType != "git_https" || metaAfter.Subpath != "plugins/alpha-svc" || metaAfter.Commit != "bbb2222" {
		t.Fatalf("expected healed .meta.json after fallback update, got %+v", metaAfter)
	}
	listAfter := s.sup.plugins.List(context.Background(), false)
	if len(listAfter.Plugins) != 1 || listAfter.Plugins[0].UpdateAvailable || listAfter.Plugins[0].Version != "1.3.0" || listAfter.Summary.UpdateAvailable != 0 {
		t.Fatalf("expected update_available cleared after apply, got %+v", listAfter)
	}
	mu.Lock()
	gotClones := cloneCount
	mu.Unlock()
	if gotClones != 1 {
		t.Fatalf("expected exactly 1 clone across dry-run + apply, got %d", gotClones)
	}
}

func TestLocalPluginPeriodicUpdateCheckCacheBackoffAndViewFields(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	mgr := s.sup.plugins
	h := s.Routes()

	// Seed 3 managed plugins:
	// - solo-git: single-plugin repo, tag v1.2.0 ahead of 1.0.0
	// - pack-b: monorepo plugin with subpath, plugin-scoped tag pack-b/v2.1.0
	// - cat-plug: answered by configurable remote catalog URL
	writeInstalled := func(id, ver string, meta LocalPluginMeta) {
		t.Helper()
		dir := filepath.Join(calicoDir, "plugins", id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		mf := fmt.Sprintf(`{"schema_version":2,"id":%q,"name":%q,"description":"periodic test","kind":"service","version":%q}`, id, id, ver)
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(mf), 0o600); err != nil {
			t.Fatal(err)
		}
		sha, _ := fileSHA256Hex(filepath.Join(dir, "plugin.json"))
		meta.Managed = true
		meta.ManifestSHA256 = sha
		if err := writeLocalPluginMeta(dir, meta); err != nil {
			t.Fatal(err)
		}
	}

	soloURL := "https://github.com/example/solo-plugin.git"
	packURL := "https://github.com/example/pack-plugins.git"
	catURL := "https://github.com/example/cat-plugin.git"

	writeInstalled("solo-git", "1.0.0", LocalPluginMeta{
		Source: soloURL, SourceType: "git_https", RepoURL: soloURL, Ref: "main", Commit: "1111111",
	})
	writeInstalled("pack-b", "2.0.0", LocalPluginMeta{
		Source: packURL, SourceType: "git_https", RepoURL: packURL, Ref: "main", Subpath: "plugins/pack-b", Commit: "2222222",
	})
	writeInstalled("cat-plug", "0.5.0", LocalPluginMeta{
		Source: catURL, SourceType: "git_https", RepoURL: catURL, Ref: "main", Commit: "3333333",
	})

	// Controlled clock & mocks.
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	mgr.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}
	mgr.updateCacheTTL = 10 * time.Minute
	mgr.updateBackoffBase = 2 * time.Minute
	mgr.updateBackoffMax = 10 * time.Minute

	var lsCalls atomic.Int32
	var failSolo atomic.Bool
	mgr.runGitFn = func(_ context.Context, _ string, args ...string) (string, error) {
		if len(args) == 0 || args[0] != "ls-remote" {
			return "", fmt.Errorf("periodic check must only run ls-remote, got %v", args)
		}
		lsCalls.Add(1)
		target := args[len(args)-1]
		switch target {
		case soloURL:
			if failSolo.Load() {
				return "", fmt.Errorf("fatal: unable to access https://secret_tok_999@github.com/example/solo-plugin.git: 403")
			}
			return strings.Join([]string{
				"aaaaaaa111111111111111111111111111111111\tHEAD",
				"aaaaaaa111111111111111111111111111111111\trefs/heads/main",
				"bbbbbbb111111111111111111111111111111111\trefs/tags/v1.0.0",
				"aaaaaaa111111111111111111111111111111111\trefs/tags/v1.2.0^{}",
				"ccccccc111111111111111111111111111111111\trefs/tags/v2.0.0-alpha.1",
			}, "\n") + "\n", nil
		case packURL:
			return strings.Join([]string{
				"ddddddd222222222222222222222222222222222\tHEAD",
				"ddddddd222222222222222222222222222222222\trefs/heads/main",
				"eeeeeee222222222222222222222222222222222\trefs/tags/v9.9.9",
				"ddddddd222222222222222222222222222222222\trefs/tags/pack-b/v2.1.0",
			}, "\n") + "\n", nil
		default:
			return "", fmt.Errorf("unexpected ls-remote target %q (cat-plug should be served by catalog)", target)
		}
	}

	var catCalls atomic.Int32
	mgr.updateCatalogURL = "https://catalog.example.test/plugins.json"
	mgr.fetchCatalogFn = func(_ context.Context, u string) (map[string]pluginCatalogEntry, error) {
		catCalls.Add(1)
		return parsePluginCatalogJSON([]byte(`{
			"plugins": [
				{"id": "cat-plug", "version": "0.8.0", "commit": "4444444"}
			]
		}`))
	}

	// Validate catalog URL guard & parser variants.
	if _, err := validatePluginCatalogURL("http://insecure.example.com/catalog.json"); err == nil {
		t.Fatal("expected http:// catalog URL to be rejected")
	}
	if _, err := validatePluginCatalogURL("https://user:pass@example.com/catalog.json"); err == nil {
		t.Fatal("expected catalog URL with embedded credentials to be rejected")
	}
	if parsedMap, err := parsePluginCatalogJSON([]byte(`{"plugins":{"a":{"latest_version":"1.2.3"}}}`)); err != nil || parsedMap["a"].effectiveVersion() != "1.2.3" {
		t.Fatalf("expected map catalog parse to succeed, got %+v err=%v", parsedMap, err)
	}

	// 1) First read-only check populates cache without mutating installed versions.
	mgr.CheckUpdatesReadOnly(context.Background(), false)
	if got := lsCalls.Load(); got != 2 {
		t.Fatalf("expected 2 ls-remote calls (solo + pack, excluding catalog-matched cat-plug), got %d", got)
	}
	if got := catCalls.Load(); got != 1 {
		t.Fatalf("expected 1 catalog fetch, got %d", got)
	}

	// 2) GET /api/super/plugins returns immediately from cache (0 extra ls-remote calls).
	rec := doPluginReq(t, h, "GET", "/api/super/plugins", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/plugins -> %d: %s", rec.Code, rec.Body.String())
	}
	var listResp LocalPluginsListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	byID := map[string]LocalPluginView{}
	for _, p := range listResp.Plugins {
		byID[p.ID] = p
	}
	if !byID["solo-git"].UpdateAvailable || byID["solo-git"].LatestVersion != "1.2.0" {
		t.Fatalf("solo-git view = %+v, want update_available=true latest_version=1.2.0 (ignoring prerelease v2.0.0-alpha.1)", byID["solo-git"])
	}
	if !byID["pack-b"].UpdateAvailable || byID["pack-b"].LatestVersion != "2.1.0" {
		t.Fatalf("pack-b view = %+v, want update_available=true latest_version=2.1.0 (ignoring root tag v9.9.9)", byID["pack-b"])
	}
	if !byID["cat-plug"].UpdateAvailable || byID["cat-plug"].LatestVersion != "0.8.0" {
		t.Fatalf("cat-plug view = %+v, want update_available=true latest_version=0.8.0", byID["cat-plug"])
	}
	if listResp.Summary.UpdateAvailable != 3 {
		t.Fatalf("summary.update_available = %d, want 3", listResp.Summary.UpdateAvailable)
	}
	if lsCalls.Load() != 2 {
		t.Fatalf("GET /api/super/plugins must not run ls-remote synchronously")
	}

	// 3) Repeat non-forced check within TTL -> 0 new calls (memory cache hit).
	mgr.CheckUpdatesReadOnly(context.Background(), false)
	if lsCalls.Load() != 2 || catCalls.Load() != 1 {
		t.Fatalf("within TTL must hit memory cache: ls=%d cat=%d", lsCalls.Load(), catCalls.Load())
	}

	// 4) Advance past TTL & inject auth error with secret -> verify redaction + backoff!
	advanceClock(11 * time.Minute)
	failSolo.Store(true)
	mgr.CheckUpdatesReadOnly(context.Background(), false)
	if lsCalls.Load() != 4 {
		t.Fatalf("after TTL expected 2 more ls-remote calls (total 4), got %d", lsCalls.Load())
	}
	recErr := doPluginReq(t, h, "GET", "/api/super/plugins", nil)
	if strings.Contains(recErr.Body.String(), "secret_tok_999") {
		t.Fatalf("update_check_error leaked secret token:\n%s", recErr.Body.String())
	}
	var listErr LocalPluginsListResponse
	_ = json.Unmarshal(recErr.Body.Bytes(), &listErr)
	var soloErrView LocalPluginView
	for _, p := range listErr.Plugins {
		if p.ID == "solo-git" {
			soloErrView = p
		}
	}
	if soloErrView.UpdateCheckError == "" {
		t.Fatalf("expected non-empty redacted update_check_error for solo-git")
	}

	// Within backoff (1m < 2m), non-forced check must skip solo-git.
	advanceClock(1 * time.Minute)
	mgr.CheckUpdatesReadOnly(context.Background(), false)
	if lsCalls.Load() != 4 {
		t.Fatalf("expected backoff to skip retry at +1m, got ls=%d", lsCalls.Load())
	}

	// Past first backoff (+2m more -> +3m total), retries once; second failure sets 4m backoff.
	advanceClock(2 * time.Minute)
	mgr.CheckUpdatesReadOnly(context.Background(), false)
	if lsCalls.Load() != 5 {
		t.Fatalf("expected single retry after 2m backoff (total 5), got %d", lsCalls.Load())
	}
	advanceClock(3 * time.Minute) // still < 4m doubled backoff
	mgr.CheckUpdatesReadOnly(context.Background(), false)
	if lsCalls.Load() != 5 {
		t.Fatalf("expected doubled 4m backoff to suppress retry at +3m, got %d", lsCalls.Load())
	}

	// Forced check bypasses backoff and clears update_check_error on recovery.
	failSolo.Store(false)
	mgr.CheckUpdatesReadOnly(context.Background(), true)
	afterRecover := mgr.List(context.Background(), false)
	for _, p := range afterRecover.Plugins {
		if p.ID == "solo-git" && p.UpdateCheckError != "" {
			t.Fatalf("expected update_check_error cleared after recovery, got %q", p.UpdateCheckError)
		}
	}

	// 5) Background StartWarmup loop runs asynchronously and Stop exits cleanly.
	mgr.clearPluginUpdateCache("")
	mgr.updateInitialDelay = 15 * time.Millisecond
	mgr.updateCheckInterval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startAt := time.Now()
	mgr.StartWarmup(ctx)
	if time.Since(startAt) > 200*time.Millisecond {
		t.Fatalf("StartWarmup must not block startup")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.Summary().UpdateAvailable == 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if mgr.Summary().UpdateAvailable != 3 {
		t.Fatalf("expected background periodic warmup to populate UpdateAvailable=3, got %+v", mgr.Summary())
	}
	mgr.Stop(2 * time.Second)
}

func TestLocalPluginUpdateSecurityDiffGateAndRollback(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	mgr := s.sup.plugins
	h := s.Routes()

	// 1) Security diff gate: command, permission, and web_url additions/changes MUST set RequiresConfirmation=true.
	base := LocalPluginManifest{
		SchemaVersion: 2,
		ID:            "gate-svc",
		Name:          "Gate Service",
		Description:   "diff gate fixture",
		Kind:          "service",
		Version:       "1.0.0",
		StatusCmd:     []string{"${PLUGIN_DIR}/ctl.sh", "status"},
		WebURL:        "https://app.example.com/v1",
		Permissions: &LocalPluginPermissions{
			Access:            "read_only",
			HubScopes:         []string{"channel:reply"},
			Network:           []string{"api.example.com"},
			WriteConfirmation: "owner_only",
		},
	}

	webChanged := base
	webChanged.WebURL = "https://other.example.net/v2"
	dWebChg := mgr.computePluginManifestDiff(&base, &webChanged)
	if !dWebChg.HasChanges || !dWebChg.RequiresConfirmation {
		t.Fatalf("web_url change must require explicit confirmation, got %+v", dWebChg)
	}

	noWeb := base
	noWeb.WebURL = ""
	dWebAdd := mgr.computePluginManifestDiff(&noWeb, &base)
	if !dWebAdd.HasChanges || !dWebAdd.RequiresConfirmation {
		t.Fatalf("web_url addition must require explicit confirmation, got %+v", dWebAdd)
	}
	dWebRem := mgr.computePluginManifestDiff(&base, &noWeb)
	if !dWebRem.HasChanges || dWebRem.RequiresConfirmation {
		t.Fatalf("web_url removal should not require confirmation, got %+v", dWebRem)
	}

	// 2) Two-phase dry-run (no auto-apply) + web_url RequiresConfirmation propagation + failure rollback.
	srcDir := filepath.Join(t.TempDir(), "gate-src")
	stateDir := t.TempDir()
	stateFile := filepath.Join(stateDir, "running.flag")
	ctlScript := fmt.Sprintf(`#!/bin/sh
STATE="%s"
case "$1" in
  status)
    if [ -f "$STATE" ]; then printf '{"state":"running"}\n'; exit 0; fi
    printf '{"state":"stopped"}\n'; exit 3 ;;
  start) echo on > "$STATE"; exit 0 ;;
  stop) rm -f "$STATE"; exit 0 ;;
esac
exit 1
`, stateFile)
	writeTestExecutable(t, filepath.Join(srcDir, "ctl.sh"), ctlScript)
	writeMF := func(ver, webURL string, updateCmd []string) {
		t.Helper()
		mf := LocalPluginManifest{
			SchemaVersion: 2,
			ID:            "gate-svc",
			Name:          "Gate Service",
			Description:   "rollback test",
			Kind:          "service",
			Version:       ver,
			WebURL:        webURL,
			StatusCmd:     []string{"${PLUGIN_DIR}/ctl.sh", "status"},
			StartCmd:      []string{"${PLUGIN_DIR}/ctl.sh", "start"},
			StopCmd:       []string{"${PLUGIN_DIR}/ctl.sh", "stop"},
			UpdateCmd:     updateCmd,
		}
		b, _ := json.MarshalIndent(mf, "", "  ")
		if err := os.WriteFile(filepath.Join(srcDir, "plugin.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeMF("1.0.0", "https://app.example.com/v1", nil)

	pv, err := mgr.PreviewInstall(context.Background(), srcDir, "")
	if err != nil {
		t.Fatalf("PreviewInstall: %v", err)
	}
	if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
		t.Fatalf("ConfirmInstall: %v", err)
	}
	if _, _, err := mgr.Action(context.Background(), "gate-svc", "start"); err != nil {
		t.Fatalf("start gate-svc: %v", err)
	}

	// Stage v1.1.0 with changed web_url AND a failing update_cmd!
	writeTestExecutable(t, filepath.Join(srcDir, "bad_update.sh"), "#!/bin/sh\necho 'migration failed' >&2\nexit 1\n")
	writeMF("1.1.0", "https://new-host.example.com/v2", []string{"${PLUGIN_DIR}/bad_update.sh"})

	// Calling POST /api/super/plugins/update with empty body MUST default to dry_run (never auto-apply).
	dryRec := doPluginReq(t, h, "POST", "/api/super/plugins/update", map[string]any{})
	if dryRec.Code != http.StatusOK {
		t.Fatalf("dry-run -> %d: %s", dryRec.Code, dryRec.Body.String())
	}
	var dryResp LocalPluginBatchUpdateResponse
	if err := json.Unmarshal(dryRec.Body.Bytes(), &dryResp); err != nil {
		t.Fatal(err)
	}
	if !dryResp.DryRun || !dryResp.RequiresConfirmation || dryResp.PreviewToken == "" {
		t.Fatalf("expected dry_run=true requires_confirmation=true preview_token!=empty, got %+v", dryResp)
	}
	// Verify installed version is STILL 1.0.0 (dry-run never mutates).
	curMF, _, err := loadLocalPluginManifestFile(filepath.Join(calicoDir, "plugins", "gate-svc", "plugin.json"), "gate-svc")
	if err != nil || curMF.Version != "1.0.0" {
		t.Fatalf("dry-run mutated installed plugin: ver=%q err=%v", curMF.Version, err)
	}

	// Apply with preview_token -> update_cmd fails -> MUST roll back to v1.0.0 AND restart running service!
	applyRec := doPluginReq(t, h, "POST", "/api/super/plugins/update", map[string]any{
		"preview_token": dryResp.PreviewToken,
	})
	if applyRec.Code != http.StatusOK {
		t.Fatalf("apply -> %d: %s", applyRec.Code, applyRec.Body.String())
	}
	var applyResp LocalPluginBatchUpdateResponse
	if err := json.Unmarshal(applyRec.Body.Bytes(), &applyResp); err != nil {
		t.Fatal(err)
	}
	if applyResp.Summary.Failed != 1 || applyResp.Summary.Updated != 0 {
		t.Fatalf("expected 1 failed update, got %+v", applyResp.Summary)
	}

	rolledBackMF, _, err := loadLocalPluginManifestFile(filepath.Join(calicoDir, "plugins", "gate-svc", "plugin.json"), "gate-svc")
	if err != nil || rolledBackMF.Version != "1.0.0" || rolledBackMF.WebURL != "https://app.example.com/v1" {
		t.Fatalf("expected rollback to v1.0.0 on update_cmd failure, got mf=%+v err=%v", rolledBackMF, err)
	}
	if _, err := os.Stat(stateFile); err != nil {
		t.Fatalf("expected previously running service to be restarted during rollback, stat err=%v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(calicoDir, "plugins"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".old-") || strings.HasPrefix(e.Name(), ".failed-") {
			t.Fatalf("leftover rollback temp dir %q", e.Name())
		}
	}
}

func TestLocalPluginUpdatesWebUIVMAndSyncContract(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	read := func(rel string) string {
		t.Helper()
		b, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}

	// 1) Sync contract across web/**.
	for _, dir := range []string{"web"} {
		b, err := readWebAllAppJS(filepath.Join(root, dir))
		if err != nil {
			t.Fatalf("read %s app bundles: %v", dir, err)
		}
		src := string(b)
		p := dir + "/app.js+app-panels.js"
		for _, want := range []string{
			`function pluginUpdateBadgeInfo(p)`,
			`function pluginSafeAutoUpdateEnabled(`,
			`function pluginTopBarActionsHTML(`,
			`function pluginDiffListHTML(diff)`,
			`async function togglePluginSafeAutoUpdate(`,
			`async function checkAllPluginUpdates()`,
			`function openPluginBatchUpdateModal()`,
			`function renderPluginBatchUpdateModal(`,
			`data-plugin-safe-auto-update`,
			`data-plugin-check-updates`,
			`data-plugin-update-all`,
			`data-modal-kind", "plugin-update-all"`,
			`class="plg-upd-pill"`,
		} {
			if !strings.Contains(src, want) {
				t.Errorf("%s missing %q", p, want)
			}
		}
		for _, fn := range []string{"pluginUpdateBadgeInfo", "pluginSafeAutoUpdateEnabled", "pluginTopBarActionsHTML", "pluginDiffListHTML", "openPluginBatchUpdateModal", "togglePluginSafeAutoUpdate"} {
			if strings.Contains(src, "const "+fn) || strings.Contains(src, "let "+fn) {
				t.Errorf("%s must declare %s as hoisted function to avoid TDZ", p, fn)
			}
		}
	}
	css := read("web/app.css")
	for _, want := range []string{
		`.plg-upd-pill`,
		`.plg-auto-upd`,
		`.plg-auto-upd-sw`,
		`.plg-diff-list`,
		`.plg-diff-warn-banner`,
		`.plg-batch-upd-btn`,
		`dialog.int-sheet[data-modal-kind="plugin-update-all"]`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("web/app.css missing %q", want)
		}
	}

	// 2) Behavioral Node VM test against assembled web/app.js.
	requireNode(t)
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const webBundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const source = webBundle.readWebAsset(path.join(rootDir, "web/app.js"));
const panelsSource = webBundle.readWebAsset(path.join(rootDir, "web/app-panels.js"));
const marker = "  boot();\n})();";
assert.ok(source.includes(marker), "boot marker not found");

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map();
  const attrs = new Map();
  const styles = new Map();
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", open: false, tabIndex: 0,
    textContent: "", innerHTML: "", className: "", title: "", href: "",
    scrollTop: 0, scrollHeight: 800, clientHeight: 600, scrollWidth: 800, clientWidth: 1140,
    offsetWidth: 300, offsetHeight: 60, offsetParent: {}, isConnected: true, children: [], dataset: {},
    classList: makeClassList(),
    style: {
      transform: "", opacity: "", transition: "", width: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    _qs: {}, _qsa: {},
    showModal() { this.open = true; },
    close() { this.open = false; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((f) => f !== fn)); },
    querySelector(sel) {
      if (sel.includes("[open]")) return null;
      if (!el._qs[sel]) el._qs[sel] = makeEl(sel);
      return el._qs[sel];
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    closest() { return null; },
    contains(n) { return n === el; },
    matches() { return false; },
    focus() {}, blur() {},
    append() {}, appendChild(c) { return c; }, removeChild(c) { return c; }, remove() {},
    getBoundingClientRect() { return { top: 0, left: 0, right: 300, bottom: 600, width: 300, height: 600 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, { value: null, writable: true, enumerable: false, configurable: true });
  return el;
}

const storage = new Map();
const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const id = sel.startsWith("#") ? sel.slice(1) : sel;
    const el = makeEl(id);
    el.parentElement = makeEl(id + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}
const doc = {
  documentElement: makeEl("html", "HTML"),
  body: makeEl("body", "BODY"),
  hidden: false, activeElement: null, hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener() {}, removeEventListener() {},
};

const apiCalls = [];
let currentPlugins = {
  plugins: [
    { id: "alpha", name: "Alpha Svc", kind: "service", version: "1.0.0", latest_version: "1.2.0", update_available: true, state: "connected", enabled: true, summary: "ok", capabilities: { toggle: true, update: true } },
    { id: "beta", name: "Beta Bridge", kind: "bridge", version: "2.0.0", update_available: false, state: "connected", enabled: true, summary: "ok", capabilities: { toggle: true, update: true } },
    { id: "legacy", name: "Legacy RO", kind: "provider", version: "legacy", latest_version: "9.0.0", update_available: true, readonly: true, state: "connected", enabled: true, summary: "ro", capabilities: { toggle: false, update: false } },
  ],
  errors: [],
  summary: { total: 3, running: 3, stopped: 0, error: 0, update_available: 1, safe_auto_update: false },
  safe_auto_update: false,
};
let serverSafeAutoUpdate = false;
let failNextSettingsPatch = false;
const dryRunPayload = {
  dry_run: true,
  preview_token: "tok-batch-123",
  requires_confirmation: true,
  items: [
    {
      id: "alpha",
      name: "Alpha Svc",
      kind: "service",
      status: "update_available",
      has_update: true,
      current_version: "1.0.0",
      latest_version: "1.2.0",
      source: "https://github.com/example/alpha.git",
      ref: "main",
      diff: {
        has_changes: true,
        requires_confirmation: true,
        changes: [
          { category: "command_changed", field: "start_cmd", severity: "high", summary: "modified command start_cmd", before: ["./ctl", "start"], after: ["./ctl", "start", "--v2"] },
          { category: "web_url_changed", field: "web_url", severity: "medium", summary: "modified web_url", before: ["https://old.example.com"], after: ["https://new.example.com"] },
        ],
      },
    },
    { id: "beta", name: "Beta Bridge", kind: "bridge", status: "up_to_date", current_version: "2.0.0", latest_version: "2.0.0" },
  ],
  errors: [],
  summary: { total: 2, update_available: 1, updated: 0, up_to_date: 1, skipped: 0, failed: 0 },
};

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, TypeError, ReferenceError, Promise, URL, URLSearchParams,
  Object, Array, Number, String, Boolean, Symbol, BigInt,
  setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: () => 1, cancelAnimationFrame() {},
  structuredClone: (v) => JSON.parse(JSON.stringify(v)),
  document: doc,
  location: { hash: "#/auto", origin: "http://127.0.0.1:18788", href: "http://127.0.0.1:18788/#/auto", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "Linux", userAgent: "NodeTest", language: "zh-CN", languages: ["zh-CN"], maxTouchPoints: 0, clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  scrollY: 0, scrollX: 0, scrollTo() {},
  visualViewport: { width: 1440, height: 900, offsetTop: 0, scale: 1, addEventListener() {}, removeEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, Uint16Array, Uint32Array, TextEncoder, TextDecoder, atob, btoa, AbortController,
  crypto: { randomUUID: () => "plg-upd-test-uuid" },
  performance: { now: () => 0 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
  MouseEvent: class MouseEvent extends Event { constructor(t, d) { super(t); Object.assign(this, d || {}); } },
  ResizeObserver: class { observe() {} disconnect() {} unobserve() {} },
  MutationObserver: class { observe() {} disconnect() {} takeRecords() { return []; } },
  IntersectionObserver: class { observe() {} disconnect() {} unobserve() {} },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  fetch: async (url, init = {}) => {
    const method = (init.method || "GET").toUpperCase();
    const body = init.body ? JSON.parse(init.body) : null;
    apiCalls.push({ url, method, body });
    const makeRes = (data) => ({
      ok: true, status: 200,
      headers: { get: (k) => (String(k).toLowerCase() === "content-type" ? "application/json" : "") },
      json: async () => data,
      text: async () => JSON.stringify(data),
    });
    if (String(url).startsWith("/api/super/settings")) {
      if (failNextSettingsPatch) {
        failNextSettingsPatch = false;
        return {
          ok: false, status: 500,
          headers: { get: (k) => (String(k).toLowerCase() === "content-type" ? "application/json" : "") },
          json: async () => ({ error: "save failed" }),
          text: async () => JSON.stringify({ error: "save failed" }),
        };
      }
      if (method === "PATCH" && body && typeof body.plugin_safe_auto_update === "boolean") {
        serverSafeAutoUpdate = body.plugin_safe_auto_update;
        currentPlugins.safe_auto_update = serverSafeAutoUpdate;
        currentPlugins.summary.safe_auto_update = serverSafeAutoUpdate;
      }
      return makeRes({ settings: { plugin_safe_auto_update: serverSafeAutoUpdate } });
    }
    if (String(url).startsWith("/api/super/plugins/update")) {
      if (body && body.preview_token === "tok-batch-123") {
        currentPlugins.plugins[0].version = "1.2.0";
        currentPlugins.plugins[0].update_available = false;
        currentPlugins.summary.update_available = 0;
        return makeRes({
          dry_run: false,
          items: [{ id: "alpha", name: "Alpha Svc", status: "updated", current_version: "1.0.0", latest_version: "1.2.0" }],
          errors: [],
          summary: { total: 1, update_available: 0, updated: 1, up_to_date: 0, skipped: 0, failed: 0 },
        });
      }
      return makeRes(dryRunPayload);
    }
    if (String(url).startsWith("/api/super/plugins")) return makeRes(currentPlugins);
    return makeRes({ ok: true });
  },
  addEventListener() {}, removeEventListener() {}, dispatchEvent() { return true; },
};
ctx.window = ctx;
ctx.self = ctx;
ctx.globalThis = ctx;

const probe =
  "  globalThis.__T = {\n" +
  "    localPluginsSectionHTML,\n" +
  "    pluginSafeAutoUpdateEnabled,\n" +
  "    pluginTopBarActionsHTML,\n" +
  "    pluginDiffListHTML,\n" +
  "    togglePluginSafeAutoUpdate,\n" +
  "    checkAllPluginUpdates,\n" +
  "    openPluginBatchUpdateModal,\n" +
  "    setPluginsPayload: (p) => { pluginsPayload = p; },\n" +
  "    setViewAutoInt: () => { view = 'auto'; autoTab = 'integrations'; },\n" +
  "  };\n";

vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx);
vm.runInContext(source.replace(marker, probe + "\n})();"), ctx);
vm.runInContext(panelsSource, ctx);

(async () => {
  const T = ctx.__T;
  T.setViewAutoInt();
  T.setPluginsPayload(currentPlugins);

  // 1) Card badge renders restrained pill only for non-readonly plugins with update_available,
  //    and section header renders restrained borderless safe auto-update switch (default off).
  const secHTML = T.localPluginsSectionHTML(currentPlugins, false);
  assert.ok(secHTML.includes('class="plg-upd-pill"'), "card with update_available must show update badge");
  assert.ok(secHTML.includes("v1.2.0 可更新"), "badge must display target latest version");
  assert.ok(!secHTML.includes("v9.0.0 可更新"), "readonly plugin must not show update badge");
  assert.ok(secHTML.includes('data-plugin-safe-auto-update'), "section header must include safe auto-update switch");
  assert.ok(secHTML.includes('for="btn-plugin-safe-auto-update"') && secHTML.includes('aria-labelledby="plg-auto-upd-lbl"'), "switch must link label via for/id and aria-labelledby");
  assert.ok(secHTML.includes('aria-checked="false"'), "safe auto-update switch must default to false");
  assert.ok(secHTML.includes("安全补丁自动更新"), "switch label must match restrained Chinese copy");

  // 1b) Toggle safe auto-update ON -> PATCH /api/super/settings -> aria-checked=true, then OFF, then error revert.
  const swBtn = makeEl("btn-plugin-safe-auto-update", "BUTTON");
  swBtn.setAttribute("aria-checked", "false");
  await T.togglePluginSafeAutoUpdate(swBtn);
  assert.equal(serverSafeAutoUpdate, true, "toggling on must persist plugin_safe_auto_update=true");
  assert.equal(swBtn.getAttribute("aria-checked"), "true", "switch aria-checked must become true");
  assert.equal(T.pluginSafeAutoUpdateEnabled(), true, "in-memory helper must reflect enabled state");
  const settingsPatches = apiCalls.filter((c) => c.url === "/api/super/settings" && c.method === "PATCH");
  assert.equal(settingsPatches.length, 1, "toggle must send PATCH /api/super/settings");
  assert.deepEqual(settingsPatches[0].body, { plugin_safe_auto_update: true });
  const secHTMLOn = T.localPluginsSectionHTML(currentPlugins, false);
  assert.ok(secHTMLOn.includes('id="btn-plugin-safe-auto-update" role="switch" aria-checked="true"'), "re-rendered section must keep switch on");

  failNextSettingsPatch = true;
  await T.togglePluginSafeAutoUpdate(swBtn);
  assert.equal(swBtn.getAttribute("aria-checked"), "true", "failed PATCH must revert switch to previous state");
  assert.equal(T.pluginSafeAutoUpdateEnabled(), true, "failed PATCH must preserve enabled state");

  await T.togglePluginSafeAutoUpdate(swBtn);
  assert.equal(serverSafeAutoUpdate, false, "toggling off must persist plugin_safe_auto_update=false");
  assert.equal(swBtn.getAttribute("aria-checked"), "false", "switch aria-checked must return to false");

  // 2) Top bar renders Check updates + highlighted Update all (1), and disabled state when 0 available.
  const barReady = T.pluginTopBarActionsHTML(currentPlugins, false);
  assert.ok(barReady.includes('data-plugin-check-updates'), "top bar must have Check updates button");
  assert.ok(barReady.includes('data-plugin-update-all') && barReady.includes('is-ready') && barReady.includes('一键更新 (1)'), "top bar must highlight Update all (1)");

  const zeroPlg = { plugins: [currentPlugins.plugins[1]], errors: [], summary: { total: 1, running: 1, update_available: 0 } };
  const barIdle = T.pluginTopBarActionsHTML(zeroPlg, false);
  assert.ok(barIdle.includes('aria-disabled="true"') && !barIdle.includes('is-ready'), "Update all must be quiet/disabled when 0 updates available");

  // 3) Check updates triggers dry_run ONLY (never auto-applies!).
  await T.checkAllPluginUpdates();
  assert.equal(apiCalls.filter((c) => c.url === "/api/super/plugins/update" && c.body?.dry_run === true).length, 1, "Check updates must call batch dry_run");
  assert.equal(apiCalls.filter((c) => c.url === "/api/super/plugins/update" && c.body?.preview_token).length, 0, "Check updates must never auto-apply");

  // 4) Open batch update modal -> shows diff & warning & requires explicit click on #plg-upd-confirm.
  T.openPluginBatchUpdateModal();
  await new Promise((r) => setTimeout(r, 10));
  const modal = getEl("#int-modal");
  assert.equal(modal.open, true, "batch update modal must open via showModal");
  assert.equal(modal.getAttribute("data-modal-kind"), "plugin-update-all");
  const modalBody = getEl("#int-modal-body").innerHTML;
  const modalFoot = getEl("#int-modal-foot").innerHTML;
  assert.ok(modalBody.includes("plg-diff-warn-banner"), "risky update must render warning banner");
  assert.ok(modalBody.includes("start_cmd") && modalBody.includes("web_url"), "modal must display command and web_url diffs");
  assert.ok(modalBody.includes("v1.0.0 → v1.2.0"), "modal must display version delta");
  assert.ok(modalFoot.includes("接受变更并更新 (1)"), "confirm button must reflect risk confirmation wording");
  assert.equal(apiCalls.filter((c) => c.url === "/api/super/plugins/update" && c.body?.preview_token).length, 0, "opening modal must not apply before user confirms");

  // 5) User clicks confirm -> sends preview_token + selected_ids!
  await getEl("#plg-upd-confirm").onclick();
  const applyCalls = apiCalls.filter((c) => c.url === "/api/super/plugins/update" && c.body?.preview_token === "tok-batch-123");
  assert.equal(applyCalls.length, 1, "confirm click must send preview_token apply request");
  assert.deepEqual(applyCalls[0].body.selected_ids, ["alpha"]);

  console.log("ALL PLUGIN UPDATE WEB UI VM CONTRACTS PASSED");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, root, jsTest, ".")
	if err != nil {
		t.Fatalf("node plugin update UI VM test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL PLUGIN UPDATE WEB UI VM CONTRACTS PASSED") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}

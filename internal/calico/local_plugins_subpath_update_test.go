package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPluginHasUpdateSubpathMatrix(t *testing.T) {
	t.Parallel()

	mkInstalled := func(ver, commit, sha, subpath, treeHash string) *discoveredLocalPlugin {
		return &discoveredLocalPlugin{
			id:       "plug-x",
			manifest: LocalPluginManifest{ID: "plug-x", Version: ver},
			meta: LocalPluginMeta{
				Managed:         true,
				Commit:          commit,
				ManifestSHA256:  sha,
				Subpath:         subpath,
				SubpathTreeHash: treeHash,
			},
		}
	}
	mkMF := func(ver, sha string) *LocalPluginPreviewManifest {
		return &LocalPluginPreviewManifest{
			ID:             "plug-x",
			Version:        ver,
			ManifestSHA256: sha,
		}
	}

	cases := []struct {
		name         string
		it           *discoveredLocalPlugin
		mf           *LocalPluginPreviewManifest
		latestCommit string
		diff         *LocalPluginUpdateDiff
		sub          pluginSubpathCompare
		want         bool
	}{
		{
			name:         "single-repo commit move flags update",
			it:           mkInstalled("1.0.0", "aaa1111", "sha1", "", ""),
			mf:           mkMF("1.0.0", "sha1"),
			latestCommit: "bbb2222",
			want:         true,
		},
		{
			name:         "single-repo short commit matching full sha is up_to_date",
			it:           mkInstalled("1.0.0", "aaa1111", "sha1", "", ""),
			mf:           mkMF("1.0.0", "sha1"),
			latestCommit: "aaa1111222233334444555566667777888899990",
			want:         false,
		},
		{
			name:         "monorepo subpath same tree hash stays up_to_date despite repo commit move",
			it:           mkInstalled("1.0.0", "aaa1111", "sha1", "plugins/plugin-b", "1111111111111111111111111111111111111111"),
			mf:           mkMF("1.0.0", "sha1"),
			latestCommit: "bbb2222",
			sub: pluginSubpathCompare{
				subpath:           "plugins/plugin-b",
				installedTreeHash: "1111111111111111111111111111111111111111",
				latestTreeHash:    "1111111111111111111111111111111111111111",
			},
			want: false,
		},
		{
			name:         "monorepo subpath different tree hash flags update even without version bump",
			it:           mkInstalled("1.0.0", "aaa1111", "sha1", "plugins/plugin-b", "1111111111111111111111111111111111111111"),
			mf:           mkMF("1.0.0", "sha1"),
			latestCommit: "bbb2222",
			sub: pluginSubpathCompare{
				subpath:           "plugins/plugin-b",
				installedTreeHash: "1111111111111111111111111111111111111111",
				latestTreeHash:    "2222222222222222222222222222222222222222",
			},
			want: true,
		},
		{
			name:         "monorepo subpath version bump flags update without tree hash",
			it:           mkInstalled("1.0.0", "aaa1111", "sha1", "plugins/plugin-a", ""),
			mf:           mkMF("1.1.0", "sha2"),
			latestCommit: "bbb2222",
			sub:          pluginSubpathCompare{subpath: "plugins/plugin-a"},
			want:         true,
		},
		{
			name:         "legacy subpath git diff unchanged stays up_to_date",
			it:           mkInstalled("1.0.0", "aaa1111", "sha1", "plugins/plugin-b", ""),
			mf:           mkMF("1.0.0", "sha1"),
			latestCommit: "bbb2222",
			sub: pluginSubpathCompare{
				subpath:          "plugins/plugin-b",
				hasGitDiffResult: true,
				gitDiffChanged:   false,
			},
			want: false,
		},
		{
			name:         "legacy subpath git diff changed flags update",
			it:           mkInstalled("1.0.0", "aaa1111", "sha1", "plugins/plugin-b", ""),
			mf:           mkMF("1.0.0", "sha1"),
			latestCommit: "bbb2222",
			sub: pluginSubpathCompare{
				subpath:          "plugins/plugin-b",
				hasGitDiffResult: true,
				gitDiffChanged:   true,
			},
			want: true,
		},
		{
			name:         "legacy subpath shallow file diff unchanged stays up_to_date",
			it:           mkInstalled("1.0.0", "aaa1111", "sha1", "plugins/plugin-b", ""),
			mf:           mkMF("1.0.0", "sha1"),
			latestCommit: "bbb2222",
			sub: pluginSubpathCompare{
				subpath:           "plugins/plugin-b",
				hasFileDiffResult: true,
				fileDiffChanged:   false,
			},
			want: false,
		},
		{
			name:         "legacy subpath shallow file diff changed flags update",
			it:           mkInstalled("1.0.0", "aaa1111", "sha1", "plugins/plugin-b", ""),
			mf:           mkMF("1.0.0", "sha1"),
			latestCommit: "bbb2222",
			sub: pluginSubpathCompare{
				subpath:           "plugins/plugin-b",
				hasFileDiffResult: true,
				fileDiffChanged:   true,
			},
			want: true,
		},
		{
			name:         "monorepo subpath dirty local working tree change detected",
			it:           mkInstalled("1.0.0", "aaa1111", "sha1", "plugins/plugin-b", "1111111111111111111111111111111111111111"),
			mf:           mkMF("1.0.0", "sha1"),
			latestCommit: "aaa1111",
			sub: pluginSubpathCompare{
				subpath:           "plugins/plugin-b",
				installedTreeHash: "1111111111111111111111111111111111111111",
				latestTreeHash:    "1111111111111111111111111111111111111111",
				workingTreeDirty:  true,
				hasFileDiffResult: true,
				fileDiffChanged:   true,
			},
			want: true,
		},
		{
			name:         "monorepo subpath without tree or file diff does not collaterally flag on repo commit",
			it:           mkInstalled("1.0.0", "aaa1111", "sha1", "plugins/plugin-b", ""),
			mf:           mkMF("1.0.0", "sha1"),
			latestCommit: "bbb2222",
			sub:          pluginSubpathCompare{subpath: "plugins/plugin-b"},
			want:         false,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if got := pluginHasUpdate(tc.it, tc.mf, tc.latestCommit, tc.diff, tc.sub); got != tc.want {
				t.Fatalf("pluginHasUpdate() = %v, want %v", got, tc.want)
			}
		})
	}

	subpathNormCases := map[string]string{
		"":                   "",
		".":                  "",
		"./":                 "",
		"plugins/plugin-a/":  "plugins/plugin-a",
		"./plugins/plugin-a": "plugins/plugin-a",
		`plugins\plugin-a`:   "plugins/plugin-a",
		"../escape":          "",
		"/abs/path":          "",
	}
	for raw, want := range subpathNormCases {
		if got := normalizePluginSubpath(raw); got != want {
			t.Fatalf("normalizePluginSubpath(%q) = %q, want %q", raw, got, want)
		}
	}
}

// newTestBareGitRemote creates a real bare Git repository on disk plus a writable
// working clone so tests exercise real git ls-remote, shallow clone (--depth=1),
// rev-parse <rev>:<subpath>, and git diff without touching the network.
func newTestBareGitRemote(t *testing.T, fakeURL string) (bareDir, workDir string, runGit func(ctx context.Context, cwd string, args ...string) (string, error), lsCalls, cloneCalls *atomic.Int32) {
	t.Helper()
	bareDir = filepath.Join(t.TempDir(), "remote.git")
	workDir = filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(bareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, bareDir, "init", "--bare", "-b", "main")
	runTestGit(t, workDir, "init", "-b", "main")
	runTestGit(t, workDir, "remote", "add", "origin", bareDir)

	lsCalls = &atomic.Int32{}
	cloneCalls = &atomic.Int32{}
	runGit = func(ctx context.Context, cwd string, args ...string) (string, error) {
		if len(args) > 0 {
			switch args[0] {
			case "ls-remote":
				lsCalls.Add(1)
			case "clone":
				cloneCalls.Add(1)
			}
		}
		rewritten := make([]string, len(args))
		for i, a := range args {
			if a == fakeURL {
				rewritten[i] = bareDir
			} else {
				rewritten[i] = a
			}
		}
		cmd := exec.CommandContext(ctx, "git", rewritten...)
		if cwd != "" {
			cmd.Dir = cwd
		}
		cmd.Env = append(os.Environ(),
			"GIT_TERMINAL_PROMPT=0",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
		)
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(errBuf.String())
			if msg == "" {
				msg = err.Error()
			}
			return "", errors.New(msg)
		}
		return outBuf.String(), nil
	}
	return bareDir, workDir, runGit, lsCalls, cloneCalls
}

func writeTestMonorepoPlugin(t *testing.T, repoRoot, subpath, id, ver, helperBody string) {
	t.Helper()
	dir := filepath.Join(repoRoot, filepath.FromSlash(subpath))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mf := fmt.Sprintf(`{"schema_version":2,"id":%q,"name":%q,"description":"monorepo test plugin","kind":"service","version":%q}`, id, id, ver)
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(mf), 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestExecutable(t, filepath.Join(dir, "helper.sh"), helperBody)
}

func writeTestPackFile(t *testing.T, repoRoot string, manifestRels ...string) {
	t.Helper()
	b, err := json.MarshalIndent(localPluginPackManifest{Plugins: manifestRels}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, "calico-plugins.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMonorepoRemoteSubpathUpdateIsolationAndDetection(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	mgr := s.sup.plugins
	h := s.Routes()

	repoURL := "https://github.com/example/monorepo-plugins.git"
	_, workDir, runGit, lsCalls, cloneCalls := newTestBareGitRemote(t, repoURL)
	mgr.runGitFn = runGit

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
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

	// Initial commit with plugin-a and plugin-b (plus an extra file inside plugin-b for deletion check).
	writeTestPackFile(t, workDir, "plugins/plugin-a/plugin.json", "plugins/plugin-b/plugin.json")
	writeTestMonorepoPlugin(t, workDir, "plugins/plugin-a", "plugin-a", "1.0.0", "#!/bin/sh\necho a-v1\n")
	writeTestMonorepoPlugin(t, workDir, "plugins/plugin-b", "plugin-b", "1.0.0", "#!/bin/sh\necho b-v1\n")
	if err := os.WriteFile(filepath.Join(workDir, "plugins", "plugin-b", "extra.txt"), []byte("keep-me\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, workDir, "add", ".")
	runTestGit(t, workDir, "commit", "-m", "initial monorepo plugins")
	runTestGit(t, workDir, "push", "-u", "origin", "main")
	treeA1 := runTestGit(t, workDir, "rev-parse", "HEAD:plugins/plugin-a")
	treeB1 := runTestGit(t, workDir, "rev-parse", "HEAD:plugins/plugin-b")

	// Install both plugins from the monorepo.
	pv, err := mgr.PreviewInstall(context.Background(), repoURL, "")
	if err != nil {
		t.Fatalf("PreviewInstall: %v", err)
	}
	if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
		t.Fatalf("ConfirmInstall: %v", err)
	}
	metaA := readLocalPluginMeta(filepath.Join(calicoDir, "plugins", "plugin-a"))
	metaB := readLocalPluginMeta(filepath.Join(calicoDir, "plugins", "plugin-b"))
	if metaA.Subpath != "plugins/plugin-a" || metaA.SubpathTreeHash != treeA1 {
		t.Fatalf("plugin-a meta = %+v, want subpath=plugins/plugin-a tree=%s", metaA, treeA1)
	}
	if metaB.Subpath != "plugins/plugin-b" || metaB.SubpathTreeHash != treeB1 {
		t.Fatalf("plugin-b meta = %+v, want subpath=plugins/plugin-b tree=%s", metaB, treeB1)
	}

	// 1) Modify ONLY plugin-a (bump version 1.0.0 -> 1.1.0), leaving plugin-b untouched.
	writeTestMonorepoPlugin(t, workDir, "plugins/plugin-a", "plugin-a", "1.1.0", "#!/bin/sh\necho a-v2\n")
	runTestGit(t, workDir, "add", ".")
	runTestGit(t, workDir, "commit", "-m", "bump plugin-a only")
	runTestGit(t, workDir, "push", "origin", "main")
	treeA2 := runTestGit(t, workDir, "rev-parse", "HEAD:plugins/plugin-a")

	lsCalls.Store(0)
	cloneCalls.Store(0)

	// Periodic read-only check must flag ONLY plugin-a, NOT plugin-b, using a single shallow clone.
	mgr.CheckUpdatesReadOnly(context.Background(), true)
	if gotLS, gotClone := lsCalls.Load(), cloneCalls.Load(); gotLS != 1 || gotClone != 1 {
		t.Fatalf("expected 1 ls-remote + 1 shallow clone for monorepo check, got ls=%d clone=%d", gotLS, gotClone)
	}
	listRec := doPluginReq(t, h, "GET", "/api/super/plugins", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/plugins -> %d: %s", listRec.Code, listRec.Body.String())
	}
	var listResp LocalPluginsListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	viewsByID := map[string]LocalPluginView{}
	for _, p := range listResp.Plugins {
		viewsByID[p.ID] = p
	}
	if !viewsByID["plugin-a"].UpdateAvailable || viewsByID["plugin-a"].LatestVersion != "1.1.0" {
		t.Fatalf("plugin-a view = %+v, want update_available=true latest_version=1.1.0", viewsByID["plugin-a"])
	}
	if viewsByID["plugin-b"].UpdateAvailable || viewsByID["plugin-b"].LatestVersion != "1.0.0" {
		t.Fatalf("plugin-b must NOT be collaterally flagged, got %+v", viewsByID["plugin-b"])
	}
	if listResp.Summary.UpdateAvailable != 1 {
		t.Fatalf("summary.update_available = %d, want 1", listResp.Summary.UpdateAvailable)
	}

	// Non-forced check after TTL expires while remote HEAD has not moved must reuse inspected subpath cache without re-cloning.
	advanceClock(15 * time.Minute)
	mgr.CheckUpdatesReadOnly(context.Background(), false)
	if gotLS, gotClone := lsCalls.Load(), cloneCalls.Load(); gotLS != 2 || gotClone != 1 {
		t.Fatalf("expected second periodic check at same remote commit to avoid re-cloning, got ls=%d clone=%d", gotLS, gotClone)
	}

	// Single-plugin dry-run check on untouched plugin-b must report HasUpdate=false.
	updB, err := mgr.Update(context.Background(), "plugin-b", LocalPluginUpdateRequest{DryRun: true})
	if err != nil {
		t.Fatalf("Update(plugin-b, dry_run): %v", err)
	}
	if updB.HasUpdate {
		t.Fatalf("plugin-b single dry-run must report HasUpdate=false, got %+v", updB)
	}

	// Batch dry-run UpdateAll must mark plugin-a update_available and plugin-b up_to_date.
	dryAll, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{DryRun: true})
	if err != nil {
		t.Fatalf("UpdateAll dry_run: %v", err)
	}
	if dryAll.Summary.UpdateAvailable != 1 || dryAll.Summary.UpToDate != 1 || dryAll.PreviewToken == "" {
		t.Fatalf("unexpected UpdateAll summary: %+v", dryAll.Summary)
	}
	itemByID := map[string]LocalPluginBatchUpdateItem{}
	for _, it := range dryAll.Items {
		itemByID[it.ID] = it
	}
	if itemByID["plugin-a"].Status != "update_available" || !itemByID["plugin-a"].HasUpdate {
		t.Fatalf("plugin-a batch item = %+v, want update_available", itemByID["plugin-a"])
	}
	if itemByID["plugin-b"].Status != "up_to_date" || itemByID["plugin-b"].HasUpdate {
		t.Fatalf("plugin-b batch item = %+v, want up_to_date", itemByID["plugin-b"])
	}

	// Apply batch update -> only plugin-a updates and persists new SubpathTreeHash.
	applyAll, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{PreviewToken: dryAll.PreviewToken})
	if err != nil {
		t.Fatalf("UpdateAll apply: %v", err)
	}
	if applyAll.Summary.Updated != 1 || applyAll.Summary.UpToDate != 1 {
		t.Fatalf("unexpected apply summary: %+v", applyAll.Summary)
	}
	metaAAfter := readLocalPluginMeta(filepath.Join(calicoDir, "plugins", "plugin-a"))
	if metaAAfter.SubpathTreeHash != treeA2 {
		t.Fatalf("plugin-a subpath_tree_hash = %q, want %q", metaAAfter.SubpathTreeHash, treeA2)
	}

	// 2) Modify ONLY a file inside plugin-b (WITHOUT bumping plugin-b's version!).
	writeTestMonorepoPlugin(t, workDir, "plugins/plugin-b", "plugin-b", "1.0.0", "#!/bin/sh\necho b-v1-hotfix\n")
	runTestGit(t, workDir, "add", ".")
	runTestGit(t, workDir, "commit", "-m", "patch plugin-b helper without version bump")
	runTestGit(t, workDir, "push", "origin", "main")
	treeB2 := runTestGit(t, workDir, "rev-parse", "HEAD:plugins/plugin-b")
	if treeB2 == treeB1 {
		t.Fatalf("expected plugin-b tree hash to change after editing helper.sh")
	}

	mgr.CheckUpdatesReadOnly(context.Background(), true)
	afterBEdit := mgr.List(context.Background(), false)
	viewsByID = map[string]LocalPluginView{}
	for _, p := range afterBEdit.Plugins {
		viewsByID[p.ID] = p
	}
	if viewsByID["plugin-a"].UpdateAvailable {
		t.Fatalf("plugin-a must stay up_to_date when only plugin-b changed, got %+v", viewsByID["plugin-a"])
	}
	if !viewsByID["plugin-b"].UpdateAvailable {
		t.Fatalf("plugin-b must detect subpath file change without version bump, got %+v", viewsByID["plugin-b"])
	}

	dryB, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{DryRun: true})
	if err != nil {
		t.Fatalf("UpdateAll dry_run after plugin-b edit: %v", err)
	}
	if dryB.Summary.UpdateAvailable != 1 || dryB.Summary.UpToDate != 1 {
		t.Fatalf("expected 1 update_available (plugin-b) and 1 up_to_date (plugin-a), got %+v", dryB.Summary)
	}
	if _, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{PreviewToken: dryB.PreviewToken}); err != nil {
		t.Fatalf("UpdateAll apply plugin-b: %v", err)
	}
	metaBAfter := readLocalPluginMeta(filepath.Join(calicoDir, "plugins", "plugin-b"))
	if metaBAfter.SubpathTreeHash != treeB2 {
		t.Fatalf("plugin-b subpath_tree_hash = %q, want %q", metaBAfter.SubpathTreeHash, treeB2)
	}

	// 3) Delete a tracked file inside plugin-b (without version bump) -> tree hash catches deletion too.
	if err := os.Remove(filepath.Join(workDir, "plugins", "plugin-b", "extra.txt")); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, workDir, "add", "-A")
	runTestGit(t, workDir, "commit", "-m", "remove extra.txt from plugin-b")
	runTestGit(t, workDir, "push", "origin", "main")

	dryDel, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{DryRun: true})
	if err != nil {
		t.Fatalf("UpdateAll dry_run after file deletion: %v", err)
	}
	itemByID = map[string]LocalPluginBatchUpdateItem{}
	for _, it := range dryDel.Items {
		itemByID[it.ID] = it
	}
	if itemByID["plugin-b"].Status != "update_available" || itemByID["plugin-a"].Status != "up_to_date" {
		t.Fatalf("expected plugin-b update_available and plugin-a up_to_date after deletion, got a=%+v b=%+v",
			itemByID["plugin-a"], itemByID["plugin-b"])
	}
}

func TestMonorepoLegacyMetaWithoutTreeHashCompatibility(t *testing.T) {
	t.Parallel()

	stripTreeHash := func(t *testing.T, pluginDir string) {
		t.Helper()
		meta := readLocalPluginMeta(pluginDir)
		meta.SubpathTreeHash = ""
		if err := writeLocalPluginMeta(pluginDir, meta); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("local git monorepo resolves installedCommit subpath tree hash", func(t *testing.T) {
		t.Parallel()
		s, _, calicoDir := newTestPluginServer(t)
		mgr := s.sup.plugins

		repoDir := filepath.Join(t.TempDir(), "local-monorepo")
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, repoDir, "init", "-b", "main")
		writeTestPackFile(t, repoDir, "plugins/plugin-a/plugin.json", "plugins/plugin-b/plugin.json")
		writeTestMonorepoPlugin(t, repoDir, "plugins/plugin-a", "plugin-a", "1.0.0", "#!/bin/sh\necho a1\n")
		writeTestMonorepoPlugin(t, repoDir, "plugins/plugin-b", "plugin-b", "1.0.0", "#!/bin/sh\necho b1\n")
		runTestGit(t, repoDir, "add", ".")
		runTestGit(t, repoDir, "commit", "-m", "v1")

		pv, err := mgr.PreviewInstall(context.Background(), repoDir, "")
		if err != nil {
			t.Fatalf("PreviewInstall: %v", err)
		}
		if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
			t.Fatalf("ConfirmInstall: %v", err)
		}

		// Simulate legacy .meta.json created before subpath_tree_hash existed.
		stripTreeHash(t, filepath.Join(calicoDir, "plugins", "plugin-a"))
		stripTreeHash(t, filepath.Join(calicoDir, "plugins", "plugin-b"))

		// Commit change ONLY to plugin-a.
		writeTestMonorepoPlugin(t, repoDir, "plugins/plugin-a", "plugin-a", "1.2.0", "#!/bin/sh\necho a2\n")
		runTestGit(t, repoDir, "add", ".")
		runTestGit(t, repoDir, "commit", "-m", "update plugin-a only")

		mgr.CheckUpdatesReadOnly(context.Background(), true)
		listResp := mgr.List(context.Background(), false)
		byID := map[string]LocalPluginView{}
		for _, p := range listResp.Plugins {
			byID[p.ID] = p
		}
		if !byID["plugin-a"].UpdateAvailable || byID["plugin-b"].UpdateAvailable {
			t.Fatalf("legacy local git check got a=%v b=%v, want a=true b=false",
				byID["plugin-a"].UpdateAvailable, byID["plugin-b"].UpdateAvailable)
		}

		// Now commit a file edit inside plugin-b (without bumping plugin-b version).
		writeTestMonorepoPlugin(t, repoDir, "plugins/plugin-b", "plugin-b", "1.0.0", "#!/bin/sh\necho b2\n")
		runTestGit(t, repoDir, "add", ".")
		runTestGit(t, repoDir, "commit", "-m", "patch plugin-b script")

		dryResp, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{DryRun: true})
		if err != nil {
			t.Fatalf("UpdateAll dry_run: %v", err)
		}
		if dryResp.Summary.UpdateAvailable != 2 {
			t.Fatalf("expected both plugin-a and plugin-b update_available after plugin-b edit, got %+v", dryResp.Summary)
		}
		if _, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{PreviewToken: dryResp.PreviewToken}); err != nil {
			t.Fatalf("UpdateAll apply: %v", err)
		}

		// Uncommitted local edit in plugin-b must also be detected without affecting plugin-a.
		writeTestExecutable(t, filepath.Join(repoDir, "plugins", "plugin-b", "helper.sh"), "#!/bin/sh\necho b3-dirty\n")
		dryDirty, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{DryRun: true})
		if err != nil {
			t.Fatalf("UpdateAll dry_run dirty: %v", err)
		}
		itemsByID := map[string]LocalPluginBatchUpdateItem{}
		for _, it := range dryDirty.Items {
			itemsByID[it.ID] = it
		}
		if itemsByID["plugin-b"].Status != "update_available" || itemsByID["plugin-a"].Status != "up_to_date" {
			t.Fatalf("dirty local subpath check got a=%s b=%s, want a=up_to_date b=update_available",
				itemsByID["plugin-a"].Status, itemsByID["plugin-b"].Status)
		}
	})

	t.Run("remote shallow clone falls back safely for legacy meta without tree hash", func(t *testing.T) {
		t.Parallel()
		s, _, calicoDir := newTestPluginServer(t)
		mgr := s.sup.plugins

		repoURL := "https://github.com/example/legacy-monorepo.git"
		_, workDir, runGit, _, _ := newTestBareGitRemote(t, repoURL)
		mgr.runGitFn = runGit

		writeTestPackFile(t, workDir, "plugins/plugin-a/plugin.json", "plugins/plugin-b/plugin.json")
		writeTestMonorepoPlugin(t, workDir, "plugins/plugin-a", "plugin-a", "1.0.0", "#!/bin/sh\necho a1\n")
		writeTestMonorepoPlugin(t, workDir, "plugins/plugin-b", "plugin-b", "1.0.0", "#!/bin/sh\necho b1\n")
		runTestGit(t, workDir, "add", ".")
		runTestGit(t, workDir, "commit", "-m", "v1")
		runTestGit(t, workDir, "push", "-u", "origin", "main")

		pv, err := mgr.PreviewInstall(context.Background(), repoURL, "")
		if err != nil {
			t.Fatalf("PreviewInstall: %v", err)
		}
		if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
			t.Fatalf("ConfirmInstall: %v", err)
		}

		// Simulate legacy .meta.json (no subpath_tree_hash) plus user config.json and runtime files in plugin-b.
		dirA := filepath.Join(calicoDir, "plugins", "plugin-a")
		dirB := filepath.Join(calicoDir, "plugins", "plugin-b")
		stripTreeHash(t, dirA)
		stripTreeHash(t, dirB)
		if err := os.WriteFile(filepath.Join(dirB, "config.json"), []byte(`{"user_setting":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dirB, "runtime.pid"), []byte("12345\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Push two commits modifying ONLY plugin-a so the installed commit is absent from --depth=1 shallow clones.
		writeTestMonorepoPlugin(t, workDir, "plugins/plugin-a", "plugin-a", "1.1.0", "#!/bin/sh\necho a2\n")
		runTestGit(t, workDir, "add", ".")
		runTestGit(t, workDir, "commit", "-m", "plugin-a v1.1.0")
		writeTestMonorepoPlugin(t, workDir, "plugins/plugin-a", "plugin-a", "1.2.0", "#!/bin/sh\necho a3\n")
		runTestGit(t, workDir, "add", ".")
		runTestGit(t, workDir, "commit", "-m", "plugin-a v1.2.0")
		runTestGit(t, workDir, "push", "origin", "main")

		mgr.CheckUpdatesReadOnly(context.Background(), true)
		listResp := mgr.List(context.Background(), false)
		byID := map[string]LocalPluginView{}
		for _, p := range listResp.Plugins {
			byID[p.ID] = p
		}
		if !byID["plugin-a"].UpdateAvailable || byID["plugin-a"].LatestVersion != "1.2.0" {
			t.Fatalf("legacy remote plugin-a view = %+v, want update_available=true latest_version=1.2.0", byID["plugin-a"])
		}
		if byID["plugin-b"].UpdateAvailable {
			t.Fatalf("legacy remote plugin-b must stay up_to_date despite user config/runtime files, got %+v", byID["plugin-b"])
		}

		// Now edit a script inside plugin-b (same version 1.0.0) and push -> legacy shallow fallback MUST catch it.
		writeTestMonorepoPlugin(t, workDir, "plugins/plugin-b", "plugin-b", "1.0.0", "#!/bin/sh\necho b2-remote-patch\n")
		runTestGit(t, workDir, "add", ".")
		runTestGit(t, workDir, "commit", "-m", "patch plugin-b helper")
		runTestGit(t, workDir, "push", "origin", "main")
		wantTreeB := runTestGit(t, workDir, "rev-parse", "HEAD:plugins/plugin-b")

		dryResp, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{DryRun: true})
		if err != nil {
			t.Fatalf("UpdateAll dry_run: %v", err)
		}
		itemsByID := map[string]LocalPluginBatchUpdateItem{}
		for _, it := range dryResp.Items {
			itemsByID[it.ID] = it
		}
		if itemsByID["plugin-b"].Status != "update_available" {
			t.Fatalf("legacy remote plugin-b must detect helper.sh change, got %+v", itemsByID["plugin-b"])
		}

		// Applying update to plugin-b self-heals subpath_tree_hash in .meta.json.
		if _, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{
			PreviewToken: dryResp.PreviewToken,
			SelectedIDs:  []string{"plugin-b"},
		}); err != nil {
			t.Fatalf("UpdateAll apply plugin-b: %v", err)
		}
		healedMeta := readLocalPluginMeta(dirB)
		if healedMeta.SubpathTreeHash != wantTreeB {
			t.Fatalf("expected updated plugin-b to persist subpath_tree_hash=%s, got %+v", wantTreeB, healedMeta)
		}
	})
}

func TestSingleRepoPluginWithoutSubpathUnaffected(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	mgr := s.sup.plugins

	repoURL := "https://github.com/example/solo-root-plugin.git"
	_, workDir, runGit, lsCalls, cloneCalls := newTestBareGitRemote(t, repoURL)
	mgr.runGitFn = runGit

	// Root plugin (no subpath).
	mf := `{"schema_version":2,"id":"solo-root","name":"Solo Root","description":"single repo plugin","kind":"service","version":"1.0.0"}`
	if err := os.WriteFile(filepath.Join(workDir, "plugin.json"), []byte(mf), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "README.md"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, workDir, "add", ".")
	runTestGit(t, workDir, "commit", "-m", "initial solo")
	runTestGit(t, workDir, "push", "-u", "origin", "main")
	commit1 := runTestGit(t, workDir, "rev-parse", "--short", "HEAD")

	pv, err := mgr.PreviewInstall(context.Background(), repoURL, "")
	if err != nil {
		t.Fatalf("PreviewInstall: %v", err)
	}
	if _, _, err := mgr.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: pv.PreviewToken}); err != nil {
		t.Fatalf("ConfirmInstall: %v", err)
	}
	meta := readLocalPluginMeta(filepath.Join(calicoDir, "plugins", "solo-root"))
	if meta.Subpath != "" || meta.SubpathTreeHash != "" || meta.Commit != commit1 {
		t.Fatalf("unexpected solo-root meta: %+v", meta)
	}

	// Commit-only change at repo root (same version 1.0.0) MUST still be detected via HEAD commit.
	if err := os.WriteFile(filepath.Join(workDir, "README.md"), []byte("v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, workDir, "add", ".")
	runTestGit(t, workDir, "commit", "-m", "update readme only")
	runTestGit(t, workDir, "push", "origin", "main")
	commit2 := runTestGit(t, workDir, "rev-parse", "--short", "HEAD")

	lsCalls.Store(0)
	cloneCalls.Store(0)
	mgr.CheckUpdatesReadOnly(context.Background(), true)
	if gotLS, gotClone := lsCalls.Load(), cloneCalls.Load(); gotLS != 1 || gotClone != 0 {
		t.Fatalf("single-repo periodic check must only run ls-remote (0 clones), got ls=%d clone=%d", gotLS, gotClone)
	}
	listResp := mgr.List(context.Background(), false)
	if len(listResp.Plugins) != 1 || !listResp.Plugins[0].UpdateAvailable {
		t.Fatalf("single-repo plugin must still report update_available on HEAD commit move, got %+v", listResp)
	}

	dryResp, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{DryRun: true})
	if err != nil {
		t.Fatalf("UpdateAll dry_run: %v", err)
	}
	if dryResp.Summary.UpdateAvailable != 1 || dryResp.Items[0].LatestCommit != commit2 {
		t.Fatalf("expected single-repo dry-run update_available commit=%s, got %+v", commit2, dryResp)
	}
	if _, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{PreviewToken: dryResp.PreviewToken}); err != nil {
		t.Fatalf("UpdateAll apply: %v", err)
	}

	// After updating to commit2, both periodic check and dry-run must report up_to_date.
	mgr.CheckUpdatesReadOnly(context.Background(), true)
	afterList := mgr.List(context.Background(), false)
	if len(afterList.Plugins) != 1 || afterList.Plugins[0].UpdateAvailable {
		t.Fatalf("expected single-repo plugin up_to_date after update, got %+v", afterList)
	}
	dryAfter, err := mgr.UpdateAll(context.Background(), LocalPluginBatchUpdateRequest{DryRun: true})
	if err != nil {
		t.Fatalf("UpdateAll dry_run after update: %v", err)
	}
	if dryAfter.Summary.UpToDate != 1 || dryAfter.Summary.UpdateAvailable != 0 {
		t.Fatalf("expected single-repo plugin up_to_date in dry-run, got %+v", dryAfter.Summary)
	}
}

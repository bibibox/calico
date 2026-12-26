package calico

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// ---------------------------------------------------------------- Install preview & confirm (2-step)

func validateSourceURLOrPath(raw, home string) (sourceType string, normalized string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", &localPluginBadRequestError{"source path or Git URL is required"}
	}
	if strings.ContainsAny(s, "\x00\r\n") {
		return "", "", &localPluginBadRequestError{"source contains forbidden control characters"}
	}
	if strings.HasPrefix(s, "-") {
		return "", "", &localPluginBadRequestError{"source cannot start with '-'"}
	}
	low := strings.ToLower(s)
	for _, bad := range []string{"http://", "file://", "ext::", "ftp://", "git://"} {
		if strings.HasPrefix(low, bad) {
			return "", "", &localPluginBadRequestError{fmt.Sprintf("unsupported or insecure source protocol (%s); only local paths, https://, ssh://, or git@ are allowed", bad)}
		}
	}
	if strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "ssh://") {
		if strings.ContainsAny(s, " \t") {
			return "", "", &localPluginBadRequestError{"Git URL cannot contain whitespace"}
		}
		u, uerr := url.Parse(s)
		if uerr != nil || u.Host == "" {
			return "", "", &localPluginBadRequestError{"invalid Git URL"}
		}
		if strings.HasPrefix(low, "https://") {
			return "git_https", s, nil
		}
		return "git_ssh", s, nil
	}
	if localPluginGitAtRe.MatchString(s) {
		return "git_ssh", s, nil
	}
	if strings.Contains(s, "://") {
		return "", "", &localPluginBadRequestError{"unsupported URL scheme; only local paths, https://, ssh://, or git@ are allowed"}
	}
	// Local path: must be absolute or ~/...
	if s == "~" || strings.HasPrefix(s, "~/") {
		if home == "" {
			return "", "", &localPluginBadRequestError{"cannot expand '~': home directory unavailable"}
		}
		s = expandIn(home, s)
	} else if !filepath.IsAbs(s) {
		return "", "", &localPluginBadRequestError{"local plugin source must be an absolute path or start with ~/"}
	}
	clean := filepath.Clean(s)
	fi, serr := os.Stat(clean)
	if serr != nil {
		return "", "", &localPluginBadRequestError{"source path does not exist: " + serr.Error()}
	}
	if !fi.IsDir() {
		return "", "", &localPluginBadRequestError{"local plugin source must be a directory"}
	}
	return "local", clean, nil
}

func validateGitRef(ref string) error {
	if ref == "" {
		return nil
	}
	if strings.HasPrefix(ref, "-") || strings.Contains(ref, "..") || !localPluginRefRe.MatchString(ref) {
		return &localPluginBadRequestError{fmt.Sprintf("invalid git ref %q", ref)}
	}
	return nil
}

func inferPluginSourceType(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	switch {
	case strings.HasPrefix(low, "https://"):
		return "git_https"
	case strings.HasPrefix(low, "ssh://"), localPluginGitAtRe.MatchString(s):
		return "git_ssh"
	default:
		return "local"
	}
}

func sanitizePluginRepoURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "\x00\r\n \t") {
		return ""
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "ssh://") {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" {
			return ""
		}
		if u.User != nil {
			if strings.HasPrefix(low, "https://") {
				u.User = nil
			} else if _, hasPass := u.User.Password(); hasPass {
				u.User = url.User(u.User.Username())
			}
		}
		return u.String()
	}
	if localPluginGitAtRe.MatchString(s) {
		return s
	}
	return ""
}

func (m *LocalPluginManager) displaySource(source, sourceType string) string {
	s := strings.TrimSpace(source)
	if s == "" {
		return ""
	}
	if sourceType == "" {
		sourceType = inferPluginSourceType(s)
	}
	if sourceType == "local" {
		return m.displayPath(s)
	}
	if clean := sanitizePluginRepoURL(s); clean != "" {
		return clean
	}
	return redactPluginText(m.secrets, s)
}

func inferHomeForPluginDir(it *discoveredLocalPlugin) string {
	if it == nil || strings.TrimSpace(it.dir) == "" {
		return ""
	}
	// it.dir is <calicoDir>/plugins/<id>
	calicoDir := filepath.Dir(filepath.Dir(filepath.Clean(it.dir)))
	return inferHomeForCalicoDir(calicoDir)
}

func resolvePluginUpdateSource(it *discoveredLocalPlugin) (source, ref, skipReason string, ok bool) {
	return resolvePluginUpdateSourceInHome(it, inferHomeForPluginDir(it))
}

func (m *LocalPluginManager) resolvePluginUpdateSource(it *discoveredLocalPlugin) (source, ref, skipReason string, ok bool) {
	home := ""
	if m != nil {
		home = m.home
	}
	if home == "" {
		home = inferHomeForPluginDir(it)
	}
	return resolvePluginUpdateSourceInHome(it, home)
}

func resolvePluginUpdateSourceInHome(it *discoveredLocalPlugin, home string) (source, ref, skipReason string, ok bool) {
	if it == nil {
		return "", "", "plugin not found", false
	}
	if it.readOnly {
		return "", "", fmt.Sprintf("read-only legacy projection (%s)", it.legacySource), false
	}
	src := strings.TrimSpace(it.meta.Source)
	repoFallback := sanitizePluginRepoURL(it.meta.RepoURL)
	if !it.meta.Managed || (src == "" && repoFallback == "") {
		if it.isSymlink {
			return "", "", "local symlink without recorded installation source (manage manually)", false
		}
		return "", "", "no installation source recorded (local/manual plugin; reinstall via `calico plugin add <source>` to track updates)", false
	}
	ref = strings.TrimSpace(it.meta.Ref)
	if ref == "HEAD" {
		ref = ""
	}
	if src == "" && repoFallback != "" {
		return repoFallback, ref, "", true
	}
	srcType := strings.TrimSpace(it.meta.SourceType)
	if srcType == "" {
		srcType = inferPluginSourceType(src)
	}
	// When a plugin was installed from a local directory (such as a temporary
	// clone) that no longer exists on disk, transparently fall back to its
	// persistent remote RepoURL (paired with Meta.Subpath during staging).
	if srcType == "local" && repoFallback != "" {
		localPath := src
		if localPath == "~" || strings.HasPrefix(localPath, "~/") {
			if home != "" {
				localPath = expandIn(home, localPath)
			}
		}
		if fi, err := os.Stat(filepath.Clean(localPath)); err != nil || !fi.IsDir() {
			return repoFallback, ref, "", true
		}
	}
	return src, ref, "", true
}

type pluginSubpathCompare struct {
	subpath           string
	latestTreeHash    string
	installedTreeHash string
	hasGitDiffResult  bool
	gitDiffChanged    bool
	hasFileDiffResult bool
	fileDiffChanged   bool
	workingTreeDirty  bool
}

var errStagedPluginDiff = errors.New("staged plugin file differs")

func normalizePluginSubpath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	if strings.HasPrefix(s, "/") || filepath.IsAbs(s) {
		return ""
	}
	s = strings.TrimRight(s, "/")
	if s == "" || s == "." {
		return ""
	}
	cleaned := filepath.ToSlash(filepath.Clean(s))
	if cleaned == "." || cleaned == "/" || strings.HasPrefix(cleaned, "/") || filepath.IsAbs(cleaned) || hasPathTraversalSegment(cleaned) {
		return ""
	}
	return cleaned
}

func isGitTreeHash(raw string) bool {
	s := strings.TrimSpace(raw)
	if len(s) < 7 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func normalizeGitTreeHash(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if !isGitTreeHash(s) {
		return ""
	}
	return s
}

func pluginCommitsEqual(installedCommit, latestCommit string) bool {
	a := strings.TrimSpace(installedCommit)
	b := strings.TrimSpace(latestCommit)
	if a == "" || b == "" {
		return false
	}
	if isHexCommitHash(a) && isHexCommitHash(b) {
		return gitCommitMatches(a, b)
	}
	return a == b
}

func (m *LocalPluginManager) gitRunner() func(ctx context.Context, cwd string, args ...string) (string, error) {
	if m != nil && m.runGitFn != nil {
		return m.runGitFn
	}
	return pluginRunGitReadOnlyFn
}

func (m *LocalPluginManager) gitSubpathTreeHash(ctx context.Context, repoDir, rev, subpath string) (string, bool) {
	sub := normalizePluginSubpath(subpath)
	rev = strings.TrimSpace(rev)
	if repoDir == "" || sub == "" || (rev != "HEAD" && !isHexCommitHash(rev)) {
		return "", false
	}
	out, err := m.gitRunner()(ctx, repoDir, "rev-parse", rev+":"+sub)
	if err != nil {
		return "", false
	}
	h := normalizeGitTreeHash(out)
	if h == "" {
		return "", false
	}
	return h, true
}

func (m *LocalPluginManager) gitSubpathWorkingTreeDirty(ctx context.Context, repoDir, subpath string) bool {
	sub := normalizePluginSubpath(subpath)
	if repoDir == "" || sub == "" {
		return false
	}
	out, err := m.gitRunner()(ctx, repoDir, "status", "--porcelain", "--", ":(top)"+sub)
	if err != nil {
		return false
	}
	return strings.TrimSpace(out) != ""
}

func (m *LocalPluginManager) gitSubpathDiffChanged(ctx context.Context, repoDir, installedCommit, subpath string) (changed bool, ok bool) {
	sub := normalizePluginSubpath(subpath)
	commit := strings.TrimSpace(installedCommit)
	if repoDir == "" || sub == "" || !isHexCommitHash(commit) {
		return false, false
	}
	out, err := m.gitRunner()(ctx, repoDir, "diff", "--name-only", commit, "HEAD", "--", ":(top)"+sub)
	if err != nil {
		return false, false
	}
	return strings.TrimSpace(out) != "", true
}

func (m *LocalPluginManager) populateStagedSubpathState(ctx context.Context, stagedSrc stagedSourceResult, st *stagedPreviewItem) {
	if st == nil {
		return
	}
	sub := normalizePluginSubpath(st.subpath)
	st.subpath = sub
	if sub == "" || !stagedSrc.isGitRepo || stagedSrc.resolvedDir == "" {
		return
	}
	if h, ok := m.gitSubpathTreeHash(ctx, stagedSrc.resolvedDir, "HEAD", sub); ok {
		st.subpathTreeHash = h
		if stagedSrc.sourceType == "local" {
			st.subpathDirty = m.gitSubpathWorkingTreeDirty(ctx, stagedSrc.resolvedDir, sub)
		}
	}
}

func filesByteEqual(pathA, pathB string) (bool, error) {
	fa, err := os.Open(pathA)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(pathB)
	if err != nil {
		return false, err
	}
	defer fb.Close()

	bufA := make([]byte, 32*1024)
	bufB := make([]byte, 32*1024)
	for {
		nA, errA := io.ReadFull(fa, bufA)
		nB, errB := io.ReadFull(fb, bufB)
		if errA != nil && !errors.Is(errA, io.EOF) && !errors.Is(errA, io.ErrUnexpectedEOF) {
			return false, errA
		}
		if errB != nil && !errors.Is(errB, io.EOF) && !errors.Is(errB, io.ErrUnexpectedEOF) {
			return false, errB
		}
		if nA != nB || !bytes.Equal(bufA[:nA], bufB[:nB]) {
			return false, nil
		}
		eofA := errors.Is(errA, io.EOF) || errors.Is(errA, io.ErrUnexpectedEOF)
		eofB := errors.Is(errB, io.EOF) || errors.Is(errB, io.ErrUnexpectedEOF)
		if eofA || eofB {
			return eofA && eofB, nil
		}
	}
}

func isIgnoredPluginCompareDir(base string) bool {
	switch base {
	case ".git", "__pycache__", ".pytest_cache", ".mypy_cache", ".venv":
		return true
	}
	return false
}

func isIgnoredPluginCompareFile(base string) bool {
	if base == ".meta.json" || base == ".DS_Store" {
		return true
	}
	low := strings.ToLower(base)
	for _, suf := range []string{".pyc", ".pyo", ".bak", ".pid", ".sock", ".lock", ".log", ".tmp", ".swp", ".swo"} {
		if strings.HasSuffix(low, suf) {
			return true
		}
	}
	if strings.Contains(low, ".bak.") || strings.Contains(low, ".log.") {
		return true
	}
	return false
}

func (m *LocalPluginManager) stagedPluginFilesDiffer(stagedDir string, it *discoveredLocalPlugin) (differ bool, ok bool) {
	if strings.TrimSpace(stagedDir) == "" || it == nil || strings.TrimSpace(it.resolvedDir) == "" {
		return false, false
	}
	srcEval, err := filepath.EvalSymlinks(stagedDir)
	if err != nil {
		return false, false
	}
	dstEval, err := filepath.EvalSymlinks(it.resolvedDir)
	if err != nil {
		return false, false
	}
	srcFI, err := os.Stat(srcEval)
	if err != nil || !srcFI.IsDir() {
		return false, false
	}
	dstFI, err := os.Stat(dstEval)
	if err != nil || !dstFI.IsDir() {
		return false, false
	}
	if srcEval == dstEval {
		return false, true
	}

	var cfgSkipRel string
	var logSkipRel string
	if m != nil {
		if cfgPath, cerr := m.resolveConfigPath(it); cerr == nil && isWithinDir(cfgPath, dstEval) {
			if rel, rerr := filepath.Rel(dstEval, cfgPath); rerr == nil && rel != "." && !hasPathTraversalSegment(rel) {
				cfgSkipRel = filepath.ToSlash(rel)
			}
		}
		if _, _, _, _, logsSpec := m.effectiveCommands(&it.manifest); logsSpec != nil && logsSpec.Type == "file" && strings.TrimSpace(logsSpec.Path) != "" {
			cfgPath, _ := m.resolveConfigPath(it)
			if logPath, lerr := m.resolveLogFilePath(logsSpec.Path, it, cfgPath); lerr == nil && isWithinDir(logPath, dstEval) {
				if rel, rerr := filepath.Rel(dstEval, logPath); rerr == nil && rel != "." && !hasPathTraversalSegment(rel) {
					logSkipRel = filepath.ToSlash(rel)
				}
			}
		}
	}
	isSkippedRel := func(relSlash string) bool {
		return relSlash == "config.json" ||
			(cfgSkipRel != "" && relSlash == cfgSkipRel) ||
			(logSkipRel != "" && relSlash == logSkipRel)
	}

	srcFiles := map[string]bool{}
	walkErr := filepath.WalkDir(srcEval, func(path string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		rel, err := filepath.Rel(srcEval, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		base := filepath.Base(path)
		if d.IsDir() {
			if isIgnoredPluginCompareDir(base) {
				return filepath.SkipDir
			}
		} else if isIgnoredPluginCompareFile(base) {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if isSkippedRel(relSlash) {
			return nil
		}

		srcInfo, err := d.Info()
		if err != nil {
			return err
		}
		dstPath := filepath.Join(dstEval, rel)
		dstInfo, err := os.Lstat(dstPath)
		if err != nil {
			if os.IsNotExist(err) {
				return errStagedPluginDiff
			}
			return err
		}

		if srcInfo.Mode()&os.ModeSymlink != 0 {
			if dstInfo.Mode()&os.ModeSymlink == 0 {
				return errStagedPluginDiff
			}
			srcTarget, err := os.Readlink(path)
			if err != nil {
				return err
			}
			dstTarget, err := os.Readlink(dstPath)
			if err != nil {
				return err
			}
			if srcTarget != dstTarget {
				return errStagedPluginDiff
			}
			srcFiles[relSlash] = true
			return nil
		}
		if d.IsDir() {
			if dstInfo.Mode()&os.ModeSymlink != 0 || !dstInfo.IsDir() {
				return errStagedPluginDiff
			}
			return nil
		}
		if !srcInfo.Mode().IsRegular() {
			return nil
		}
		if !dstInfo.Mode().IsRegular() {
			return errStagedPluginDiff
		}
		if (srcInfo.Mode().Perm() & 0o100) != (dstInfo.Mode().Perm() & 0o100) {
			return errStagedPluginDiff
		}
		if srcInfo.Size() != dstInfo.Size() {
			return errStagedPluginDiff
		}
		eq, err := filesByteEqual(path, dstPath)
		if err != nil {
			return err
		}
		if !eq {
			return errStagedPluginDiff
		}
		srcFiles[relSlash] = true
		return nil
	})
	if errors.Is(walkErr, errStagedPluginDiff) {
		return true, true
	}
	if walkErr != nil {
		return false, false
	}

	// Reverse pass: detect tracked plugin files deleted upstream while ignoring
	// runtime, user config, and backup artifacts inside the installed directory.
	revErr := filepath.WalkDir(dstEval, func(path string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		rel, err := filepath.Rel(dstEval, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		base := filepath.Base(path)
		if d.IsDir() {
			if isIgnoredPluginCompareDir(base) {
				return filepath.SkipDir
			}
			return nil
		}
		if isIgnoredPluginCompareFile(base) {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if isSkippedRel(relSlash) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink == 0 && !info.Mode().IsRegular() {
			return nil
		}
		if !srcFiles[relSlash] {
			return errStagedPluginDiff
		}
		return nil
	})
	if errors.Is(revErr, errStagedPluginDiff) {
		return true, true
	}
	if revErr != nil {
		return false, false
	}
	return false, true
}

func (m *LocalPluginManager) localManifestDrifted(it *discoveredLocalPlugin) bool {
	if it == nil || it.readOnly || !it.meta.Managed || it.manifestPath == "" {
		return false
	}
	recorded := strings.TrimSpace(it.meta.ManifestSHA256)
	if recorded == "" {
		return false
	}
	actual, err := fileSHA256Hex(it.manifestPath)
	if err != nil || actual == "" {
		return false
	}
	return !strings.EqualFold(actual, recorded)
}

func (m *LocalPluginManager) healPluginMetaIfContentMatches(
	it *discoveredLocalPlugin,
	st *stagedPreviewItem,
	stagedSrc stagedSourceResult,
	subCmp pluginSubpathCompare,
	latestCommit string,
) bool {
	if m == nil || it == nil || it.readOnly || !it.meta.Managed || it.isSymlink || strings.TrimSpace(it.resolvedDir) == "" {
		return false
	}
	lk := m.lockFor(it.id)
	lk.Lock()
	defer lk.Unlock()

	curMeta := readLocalPluginMeta(it.resolvedDir)
	if !curMeta.Managed {
		return false
	}
	before := curMeta

	commitCand := strings.TrimSpace(latestCommit)
	if commitCand == "" {
		commitCand = strings.TrimSpace(stagedSrc.commit)
	}
	if commitCand != "" && commitCand != "local directory" && isHexCommitHash(commitCand) {
		short := shortCommitHash(commitCand)
		if !pluginCommitsEqual(curMeta.Commit, short) {
			curMeta.Commit = short
		}
	}
	if st != nil {
		if curMeta.Subpath == "" {
			if normSub := normalizePluginSubpath(st.subpath); normSub != "" {
				curMeta.Subpath = normSub
			}
		}
		if !st.subpathDirty {
			wantTree := normalizeGitTreeHash(st.subpathTreeHash)
			if wantTree == "" {
				wantTree = normalizeGitTreeHash(subCmp.latestTreeHash)
			}
			if wantTree != "" && curMeta.SubpathTreeHash != wantTree {
				curMeta.SubpathTreeHash = wantTree
			}
		}
		if st.manifestSHA256 != "" && curMeta.ManifestSHA256 != st.manifestSHA256 {
			curMeta.ManifestSHA256 = st.manifestSHA256
		}
	}

	if curMeta == before {
		it.meta = curMeta
		return false
	}
	if err := writeLocalPluginMeta(it.resolvedDir, curMeta); err != nil {
		log.Printf("plugin meta self-heal write failed id=%s err=%s", it.id, redactPluginText(m.secrets, err.Error()))
		return false
	}
	it.meta = curMeta
	log.Printf("plugin meta self-healed id=%s commit=%s tree=%s", it.id, curMeta.Commit, shortCommitHash(curMeta.SubpathTreeHash))
	return true
}

func (m *LocalPluginManager) evaluateStagedUpdateAndHeal(
	ctx context.Context,
	it *discoveredLocalPlugin,
	st *stagedPreviewItem,
	stagedSrc stagedSourceResult,
	mf *LocalPluginPreviewManifest,
	latestCommit string,
	allowHeal bool,
) (hasUpdate bool, subCmp pluginSubpathCompare, healed bool) {
	subCmp = m.buildPluginSubpathCompare(ctx, it, st, stagedSrc)
	hasUpdate = pluginHasUpdate(it, mf, latestCommit, mf.Diff, subCmp)
	if !hasUpdate {
		return false, subCmp, false
	}
	if it == nil || it.readOnly || !it.meta.Managed || it.permError != "" || st == nil || strings.TrimSpace(st.srcDir) == "" || mf == nil {
		return true, subCmp, false
	}
	if mf.Version != it.manifest.Version || (mf.Diff != nil && mf.Diff.HasChanges) {
		return true, subCmp, false
	}
	differed := true
	ok := false
	if subCmp.hasFileDiffResult {
		differed = subCmp.fileDiffChanged
		ok = true
	} else {
		differed, ok = m.stagedPluginFilesDiffer(st.srcDir, it)
	}
	if !ok || differed {
		return true, subCmp, false
	}
	if allowHeal {
		healed = m.healPluginMetaIfContentMatches(it, st, stagedSrc, subCmp, latestCommit)
	}
	return false, subCmp, healed
}

func (m *LocalPluginManager) buildPluginSubpathCompare(ctx context.Context, it *discoveredLocalPlugin, st *stagedPreviewItem, stagedSrc stagedSourceResult) pluginSubpathCompare {
	var sub string
	if it != nil {
		sub = normalizePluginSubpath(it.meta.Subpath)
	}
	if sub == "" && st != nil {
		sub = normalizePluginSubpath(st.subpath)
	}
	if sub == "" {
		return pluginSubpathCompare{}
	}

	cmp := pluginSubpathCompare{
		subpath: sub,
	}
	if it != nil {
		cmp.installedTreeHash = normalizeGitTreeHash(it.meta.SubpathTreeHash)
	}
	if st != nil {
		cmp.latestTreeHash = normalizeGitTreeHash(st.subpathTreeHash)
		cmp.workingTreeDirty = st.subpathDirty
	}

	if cmp.latestTreeHash == "" && stagedSrc.isGitRepo && stagedSrc.resolvedDir != "" {
		if h, ok := m.gitSubpathTreeHash(ctx, stagedSrc.resolvedDir, "HEAD", sub); ok {
			cmp.latestTreeHash = h
			if stagedSrc.sourceType == "local" && !cmp.workingTreeDirty {
				cmp.workingTreeDirty = m.gitSubpathWorkingTreeDirty(ctx, stagedSrc.resolvedDir, sub)
			}
		}
	}

	// Priority 1: Both installed and candidate subpath git tree hashes are known.
	if cmp.installedTreeHash != "" && cmp.latestTreeHash != "" {
		if cmp.workingTreeDirty && st != nil && st.srcDir != "" && it != nil && it.resolvedDir != "" {
			if differed, ok := m.stagedPluginFilesDiffer(st.srcDir, it); ok {
				cmp.hasFileDiffResult = true
				cmp.fileDiffChanged = differed
			}
		}
		return cmp
	}

	// Priority 2 (legacy installs without recorded subpath_tree_hash):
	// Compare <installedCommit>:<subpath> against HEAD:<subpath> (or git diff fallback)
	// when the staged git repository has history for installedCommit.
	if cmp.installedTreeHash == "" && stagedSrc.isGitRepo && stagedSrc.resolvedDir != "" && it != nil && isHexCommitHash(it.meta.Commit) {
		installedCommit := strings.TrimSpace(it.meta.Commit)
		if stagedSrc.commit != "" && pluginCommitsEqual(installedCommit, stagedSrc.commit) {
			if !cmp.workingTreeDirty && cmp.latestTreeHash != "" {
				cmp.installedTreeHash = cmp.latestTreeHash
				return cmp
			}
		} else {
			if h, ok := m.gitSubpathTreeHash(ctx, stagedSrc.resolvedDir, installedCommit, sub); ok {
				cmp.installedTreeHash = h
			} else if changed, ok := m.gitSubpathDiffChanged(ctx, stagedSrc.resolvedDir, installedCommit, sub); ok {
				cmp.hasGitDiffResult = true
				cmp.gitDiffChanged = changed
			}
		}
	}

	if ((cmp.installedTreeHash != "" && cmp.latestTreeHash != "") || cmp.hasGitDiffResult) && !cmp.workingTreeDirty {
		return cmp
	}

	// Priority 3 (fallback for legacy shallow remote clones, dirty local git subpaths,
	// or non-git local packs): compare candidate subpath files against installed files.
	if st != nil && st.srcDir != "" && it != nil && it.resolvedDir != "" {
		if differed, ok := m.stagedPluginFilesDiffer(st.srcDir, it); ok {
			cmp.hasFileDiffResult = true
			cmp.fileDiffChanged = differed
		}
	}
	return cmp
}

func pluginHasUpdate(it *discoveredLocalPlugin, mf *LocalPluginPreviewManifest, latestCommit string, diff *LocalPluginUpdateDiff, sub pluginSubpathCompare) bool {
	if it == nil || mf == nil {
		return false
	}
	if mf.Version != it.manifest.Version {
		return true
	}
	if mf.ManifestSHA256 != "" && it.meta.ManifestSHA256 != "" && mf.ManifestSHA256 != it.meta.ManifestSHA256 {
		return true
	}
	if diff != nil && diff.HasChanges {
		return true
	}

	// Single-repo plugin (no subpath): keep original HEAD commit comparison.
	if normalizePluginSubpath(sub.subpath) == "" {
		if latestCommit != "" && it.meta.Commit != "" && !pluginCommitsEqual(it.meta.Commit, latestCommit) {
			return true
		}
		return false
	}

	// Monorepo subpath plugin: decide based on real subpath content changes rather
	// than unrelated commits elsewhere in the repository.
	if sub.installedTreeHash != "" && sub.latestTreeHash != "" {
		if sub.installedTreeHash != sub.latestTreeHash {
			return true
		}
		if sub.workingTreeDirty && sub.hasFileDiffResult {
			return sub.fileDiffChanged
		}
		return false
	}
	if sub.hasGitDiffResult {
		if sub.gitDiffChanged {
			return true
		}
		if sub.workingTreeDirty && sub.hasFileDiffResult {
			return sub.fileDiffChanged
		}
		return false
	}
	if sub.hasFileDiffResult {
		return sub.fileDiffChanged
	}
	return false
}

func (m *LocalPluginManager) pruneExpiredPreviewsLocked(now time.Time) {
	for tok, pv := range m.previews {
		if now.Sub(pv.createdAt) > localPluginPreviewTTL {
			if pv.tempDir != "" {
				_ = os.RemoveAll(pv.tempDir)
			}
			delete(m.previews, tok)
		}
	}
	for tok, bpv := range m.batchPreviews {
		if now.Sub(bpv.createdAt) > localPluginPreviewTTL {
			bpv.cleanupTempDirs()
			delete(m.batchPreviews, tok)
		}
	}
}

func (m *LocalPluginManager) cleanupAllPreviewsLocked() {
	for tok, pv := range m.previews {
		if pv.tempDir != "" {
			_ = os.RemoveAll(pv.tempDir)
		}
		delete(m.previews, tok)
	}
	for tok, bpv := range m.batchPreviews {
		bpv.cleanupTempDirs()
		delete(m.batchPreviews, tok)
	}
}

// cleanupStalePluginPreviewDirs removes orphaned calico-plugin-preview-*
// directories under baseDir whose modification time is older than ttl.
// Fresh/active directories and non-directory entries (including symlinks)
// are left untouched.
func cleanupStalePluginPreviewDirs(baseDir string, ttl time.Duration, now time.Time) int {
	if strings.TrimSpace(baseDir) == "" || ttl <= 0 {
		return 0
	}
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, localPluginPreviewDirPrefix) || !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.IsDir() {
			continue
		}
		if now.Sub(info.ModTime()) <= ttl {
			continue
		}
		if err := os.RemoveAll(filepath.Join(baseDir, name)); err == nil {
			removed++
		}
	}
	return removed
}

func (m *LocalPluginManager) collectPreviewCommands(mf *LocalPluginManifest) map[string][]string {
	status, start, stop, restart, logs := m.effectiveCommands(mf)
	cmds := map[string][]string{}
	if len(mf.InstallCmd) > 0 {
		cmds["install_cmd"] = slices.Clone(mf.InstallCmd)
	}
	if len(mf.UpdateCmd) > 0 {
		cmds["update_cmd"] = slices.Clone(mf.UpdateCmd)
	}
	if len(mf.UninstallCmd) > 0 {
		cmds["uninstall_cmd"] = slices.Clone(mf.UninstallCmd)
	}
	if len(status) > 0 {
		cmds["status_cmd"] = slices.Clone(status)
	}
	if len(start) > 0 {
		cmds["start_cmd"] = slices.Clone(start)
	}
	if len(stop) > 0 {
		cmds["stop_cmd"] = slices.Clone(stop)
	}
	if len(restart) > 0 {
		cmds["restart_cmd"] = slices.Clone(restart)
	}
	if logs != nil && logs.Type == "cmd" && len(logs.Cmd) > 0 {
		cmds["logs_cmd"] = slices.Clone(logs.Cmd)
	}
	if len(mf.DoctorCmd) > 0 {
		cmds["doctor_cmd"] = slices.Clone(mf.DoctorCmd)
	}
	return cmds
}

func fileSHA256Hex(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func randomHexToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (m *LocalPluginManager) stageSourceReadOnly(ctx context.Context, source, ref string) (stagedSourceResult, error) {
	sourceType, norm, err := validateSourceURLOrPath(source, m.home)
	if err != nil {
		return stagedSourceResult{}, err
	}
	ref = strings.TrimSpace(ref)
	if ref == "HEAD" {
		ref = ""
	}
	if err := validateGitRef(ref); err != nil {
		return stagedSourceResult{}, err
	}

	runGit := m.runGitFn
	if runGit == nil {
		runGit = pluginRunGitReadOnlyFn
	}

	if sourceType == "local" {
		res := stagedSourceResult{
			source:      norm,
			sourceType:  sourceType,
			resolvedDir: norm,
			commit:      "local directory",
		}
		if inside, gerr := runGit(ctx, norm, "rev-parse", "--is-inside-work-tree"); gerr == nil && strings.TrimSpace(inside) == "true" {
			res.isGitRepo = true
			if out, cerr := runGit(ctx, norm, "rev-parse", "--short", "HEAD"); cerr == nil && strings.TrimSpace(out) != "" {
				res.commit = strings.TrimSpace(out)
			}
			if out, cerr := runGit(ctx, norm, "rev-parse", "--abbrev-ref", "HEAD"); cerr == nil {
				if branch := strings.TrimSpace(out); branch != "" && branch != "HEAD" {
					res.resolvedRef = branch
				}
			}
			if out, cerr := runGit(ctx, norm, "remote", "get-url", "origin"); cerr == nil {
				res.repoURL = sanitizePluginRepoURL(out)
			}
			if out, cerr := runGit(ctx, norm, "rev-parse", "--show-prefix"); cerr == nil {
				pref := strings.Trim(strings.TrimSpace(out), "/")
				if pref != "" && pref != "." && !filepath.IsAbs(pref) && !hasPathTraversalSegment(pref) {
					res.repoSubpath = filepath.ToSlash(filepath.Clean(pref))
				}
			}
		}
		return res, nil
	}

	// Git URL: shallow clone into isolated temp dir with strict protocol restrictions.
	tmp, err := os.MkdirTemp("", localPluginPreviewDirPrefix+"*")
	if err != nil {
		return stagedSourceResult{}, err
	}
	cloneDir := filepath.Join(tmp, "repo")
	args := []string{"clone", "--depth=1", "--single-branch", "--no-recurse-submodules"}
	if ref != "" {
		args = append(args, "--branch", ref)
	}
	args = append(args, "--", norm, cloneDir)
	if _, err := runGit(ctx, tmp, args...); err != nil {
		_ = os.RemoveAll(tmp)
		return stagedSourceResult{}, fmt.Errorf("git clone failed: %s", redactPluginText(m.secrets, err.Error()))
	}
	commit, _ := runGit(ctx, cloneDir, "rev-parse", "--short", "HEAD")
	commit = strings.TrimSpace(commit)
	resolvedRef := ref
	if resolvedRef == "" {
		if b, berr := runGit(ctx, cloneDir, "rev-parse", "--abbrev-ref", "HEAD"); berr == nil {
			if branch := strings.TrimSpace(b); branch != "" && branch != "HEAD" {
				resolvedRef = branch
			}
		}
	}
	return stagedSourceResult{
		source:      norm,
		sourceType:  sourceType,
		repoURL:     sanitizePluginRepoURL(norm),
		resolvedDir: cloneDir,
		tempDir:     tmp,
		resolvedRef: resolvedRef,
		commit:      commit,
		isGitRepo:   true,
	}, nil
}

func runGitReadOnly(ctx context.Context, cwd string, args ...string) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, localPluginInstallTimeout)
	defer cancel()
	cmd := exec.CommandContext(tctx, "git", args...)
	cmd.Dir = cwd
	configureCLIProcGroup(cmd)
	cmd.Env = mergePluginEnv(sanitizePluginBaseEnv(os.Environ()), map[string]string{
		"GIT_PROTOCOL_FROM_USER": "0",
		"GIT_ALLOW_PROTOCOL":     "https:ssh",
		"GIT_TERMINAL_PROMPT":    "0",
		"GIT_CONFIG_NOSYSTEM":    "1",
	})
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &outBuf, max: 64 * 1024}
	cmd.Stderr = &limitedWriter{w: &errBuf, max: 32 * 1024}
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return outBuf.String(), nil
}

func (m *LocalPluginManager) scanStagedManifests(rootDir string) ([]*stagedPreviewItem, error) {
	var manifestPaths []struct {
		rel  string
		full string
	}
	packFile := filepath.Join(rootDir, "calico-plugins.json")
	if raw, err := os.ReadFile(packFile); err == nil {
		if len(raw) > localPluginMaxManifestBytes {
			return nil, &localPluginBadRequestError{"calico-plugins.json is too large"}
		}
		var pack localPluginPackManifest
		if err := json.Unmarshal(raw, &pack); err != nil {
			return nil, &localPluginBadRequestError{"parse calico-plugins.json: " + err.Error()}
		}
		if len(pack.Plugins) == 0 {
			return nil, &localPluginBadRequestError{"calico-plugins.json lists no plugins"}
		}
		if len(pack.Plugins) > localPluginMaxPackCount {
			return nil, &localPluginBadRequestError{fmt.Sprintf("too many plugins in pack (max %d)", localPluginMaxPackCount)}
		}
		for _, rel := range pack.Plugins {
			rel = strings.TrimSpace(rel)
			if rel == "" || filepath.IsAbs(rel) || hasPathTraversalSegment(rel) {
				return nil, &localPluginBadRequestError{fmt.Sprintf("invalid plugin path %q in calico-plugins.json", rel)}
			}
			full := filepath.Clean(filepath.Join(rootDir, rel))
			if !isWithinDir(full, rootDir) {
				return nil, &localPluginBadRequestError{fmt.Sprintf("plugin path %q escapes repository root", rel)}
			}
			manifestPaths = append(manifestPaths, struct{ rel, full string }{rel: rel, full: full})
		}
	} else {
		single := filepath.Join(rootDir, "plugin.json")
		if _, serr := os.Stat(single); serr != nil {
			return nil, &localPluginBadRequestError{"source directory contains neither plugin.json nor calico-plugins.json"}
		}
		manifestPaths = append(manifestPaths, struct{ rel, full string }{rel: "plugin.json", full: single})
	}

	var items []*stagedPreviewItem
	seen := map[string]bool{}
	for _, entry := range manifestPaths {
		mf, _, err := loadLocalPluginManifestFile(entry.full, "")
		if err != nil {
			return nil, &localPluginBadRequestError{fmt.Sprintf("%s: %v", entry.rel, err)}
		}
		if seen[mf.ID] {
			return nil, &localPluginBadRequestError{fmt.Sprintf("duplicate plugin id %q in source", mf.ID)}
		}
		seen[mf.ID] = true
		hash, err := fileSHA256Hex(entry.full)
		if err != nil {
			return nil, err
		}
		subpath := filepath.Dir(entry.rel)
		if subpath == "." {
			subpath = ""
		}
		items = append(items, &stagedPreviewItem{
			id:             mf.ID,
			srcDir:         filepath.Dir(entry.full),
			subpath:        subpath,
			manifestPath:   entry.full,
			manifestSHA256: hash,
			manifest:       mf,
		})
	}
	return items, nil
}

func (m *LocalPluginManager) loadStagedSubpathManifest(rootDir, subpath, expectedID string) (*stagedPreviewItem, error) {
	sub := strings.TrimSpace(subpath)
	if sub == "" || filepath.IsAbs(sub) || hasPathTraversalSegment(sub) {
		return nil, &localPluginBadRequestError{fmt.Sprintf("invalid plugin subpath %q", subpath)}
	}
	full := filepath.Clean(filepath.Join(rootDir, sub, "plugin.json"))
	if !isWithinDir(full, rootDir) {
		return nil, &localPluginBadRequestError{fmt.Sprintf("plugin subpath %q escapes repository root", subpath)}
	}
	mf, _, err := loadLocalPluginManifestFile(full, expectedID)
	if err != nil {
		return nil, err
	}
	hash, err := fileSHA256Hex(full)
	if err != nil {
		return nil, err
	}
	return &stagedPreviewItem{
		id:             mf.ID,
		srcDir:         filepath.Dir(full),
		subpath:        filepath.ToSlash(filepath.Clean(sub)),
		manifestPath:   full,
		manifestSHA256: hash,
		manifest:       mf,
	}, nil
}

func (m *LocalPluginManager) buildPreviewManifest(st *stagedPreviewItem, existing *discoveredLocalPlugin) LocalPluginPreviewManifest {
	already := existing != nil
	exVer := ""
	var diff *LocalPluginUpdateDiff
	if already {
		exVer = existing.manifest.Version
		diff = m.computePluginManifestDiff(&existing.manifest, &st.manifest)
	}
	compat := evaluatePluginCompat(&st.manifest, m.home, true)
	return LocalPluginPreviewManifest{
		SchemaVersion:    st.manifest.SchemaVersion,
		ID:               st.id,
		Name:             st.manifest.Name,
		Subtitle:         st.manifest.Subtitle,
		Description:      st.manifest.Description,
		Kind:             st.manifest.Kind,
		Version:          st.manifest.Version,
		MinCalicoVersion: st.manifest.MinCalicoVersion,
		Icon:             orStr(st.manifest.Icon, defaultIconForKind(st.manifest.Kind)),
		Author:           st.manifest.Author,
		License:          st.manifest.License,
		Repository:       st.manifest.Repository,
		WebURL:           st.manifest.WebURL,
		Sidebar:          cloneLocalPluginSidebar(st.manifest.Sidebar),
		Requires:         st.manifest.Requires,
		Permissions:      st.manifest.Permissions,
		Compat:           &compat,
		Diff:             diff,
		TargetDir:        m.displayPath(filepath.Join(m.pluginsRoot(), st.id)),
		AlreadyInstalled: already,
		ExistingVersion:  exVer,
		ManifestSHA256:   st.manifestSHA256,
		Commands:         m.collectPreviewCommands(&st.manifest),
		ConfigSchema:     st.manifest.ConfigSchema,
	}
}

// PreviewInstall performs Step 1 read-only inspection without executing any scripts.
func (m *LocalPluginManager) PreviewInstall(ctx context.Context, source, ref string) (LocalPluginPreviewResponse, error) {
	return m.createPreview(ctx, source, ref, "", "")
}

func (m *LocalPluginManager) findStagedItemForPlugin(rootDir, pluginID, subpathHint string, scanned []*stagedPreviewItem) *stagedPreviewItem {
	for _, st := range scanned {
		if st != nil && st.id == pluginID {
			return st
		}
	}
	if sub := strings.TrimSpace(subpathHint); sub != "" {
		if subItem, err := m.loadStagedSubpathManifest(rootDir, sub, pluginID); err == nil {
			return subItem
		}
	}
	// Fallback for historical installs from subdirectories of a remote repo
	// without calico-plugins.json or recorded subpath.
	if pluginID != "" && validateLocalPluginID(pluginID) == nil {
		for _, cand := range []string{pluginID, filepath.Join("plugins", pluginID)} {
			if subItem, err := m.loadStagedSubpathManifest(rootDir, cand, pluginID); err == nil {
				return subItem
			}
		}
	}
	return nil
}

func joinRepoSubpath(prefix, sub string) string {
	p := strings.Trim(strings.TrimSpace(prefix), "/")
	s := strings.Trim(strings.TrimSpace(sub), "/")
	switch {
	case p == "" && s == "":
		return ""
	case p == "":
		return filepath.ToSlash(filepath.Clean(s))
	case s == "":
		return filepath.ToSlash(filepath.Clean(p))
	default:
		return filepath.ToSlash(filepath.Clean(filepath.Join(p, s)))
	}
}

func (m *LocalPluginManager) createPreview(ctx context.Context, source, ref, forPlugin, subpathHint string) (LocalPluginPreviewResponse, error) {
	resp, _, _, err := m.createPreviewDetailed(ctx, source, ref, forPlugin, subpathHint)
	return resp, err
}

func (m *LocalPluginManager) createPreviewDetailed(ctx context.Context, source, ref, forPlugin, subpathHint string) (LocalPluginPreviewResponse, *stagedPreviewItem, stagedSourceResult, error) {
	stagedSrc, err := m.stageSourceReadOnly(ctx, source, ref)
	if err != nil {
		return LocalPluginPreviewResponse{}, nil, stagedSourceResult{}, err
	}
	keepTemp := false
	defer func() {
		if !keepTemp && stagedSrc.tempDir != "" {
			_ = os.RemoveAll(stagedSrc.tempDir)
		}
	}()
	staged, scanErr := m.scanStagedManifests(stagedSrc.resolvedDir)
	if scanErr != nil {
		if forPlugin != "" {
			if subItem := m.findStagedItemForPlugin(stagedSrc.resolvedDir, forPlugin, subpathHint, nil); subItem != nil {
				staged = []*stagedPreviewItem{subItem}
				scanErr = nil
			}
		}
		if scanErr != nil {
			return LocalPluginPreviewResponse{}, nil, stagedSourceResult{}, scanErr
		}
	} else if forPlugin != "" {
		foundTarget := false
		for _, st := range staged {
			if st.id == forPlugin {
				foundTarget = true
				break
			}
		}
		if !foundTarget {
			if subItem := m.findStagedItemForPlugin(stagedSrc.resolvedDir, forPlugin, subpathHint, nil); subItem != nil {
				staged = append(staged, subItem)
			}
		}
	}
	if stagedSrc.repoSubpath != "" {
		for _, st := range staged {
			st.subpath = joinRepoSubpath(stagedSrc.repoSubpath, st.subpath)
		}
	}

	// Build existing plugin lookup for UI/CLI "will upgrade" hints & security diffing.
	existingByID := map[string]*discoveredLocalPlugin{}
	existingItems, _ := m.discover()
	for _, ex := range existingItems {
		if !ex.readOnly {
			existingByID[ex.id] = ex
		}
	}

	tok, err := randomHexToken(24)
	if err != nil {
		return LocalPluginPreviewResponse{}, nil, stagedSourceResult{}, err
	}

	pv := &pendingPluginPreview{
		token:      tok,
		source:     stagedSrc.source,
		sourceType: stagedSrc.sourceType,
		repoURL:    stagedSrc.repoURL,
		ref:        stagedSrc.resolvedRef,
		commit:     stagedSrc.commit,
		tempDir:    stagedSrc.tempDir,
		createdAt:  time.Now(),
		forPlugin:  forPlugin,
		items:      map[string]*stagedPreviewItem{},
	}

	respPlugins := make([]LocalPluginPreviewManifest, 0, len(staged))
	var matchedItem *stagedPreviewItem
	for _, st := range staged {
		if forPlugin != "" && st.id != forPlugin {
			continue
		}
		m.populateStagedSubpathState(ctx, stagedSrc, st)
		pv.items[st.id] = st
		if forPlugin != "" && st.id == forPlugin {
			matchedItem = st
		}
		respPlugins = append(respPlugins, m.buildPreviewManifest(st, existingByID[st.id]))
	}
	if len(respPlugins) == 0 {
		return LocalPluginPreviewResponse{}, nil, stagedSourceResult{}, &localPluginNotFoundError{fmt.Sprintf("plugin %q not found in source", forPlugin)}
	}

	cleanupStalePluginPreviewDirs(os.TempDir(), localPluginPreviewStaleTTL, time.Now())
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return LocalPluginPreviewResponse{}, nil, stagedSourceResult{}, errors.New("plugin manager stopped")
	}
	m.pruneExpiredPreviewsLocked(time.Now())
	m.previews[tok] = pv
	keepTemp = true
	m.mu.Unlock()

	return LocalPluginPreviewResponse{
		PreviewToken: tok,
		SourceType:   stagedSrc.sourceType,
		ResolvedRef:  stagedSrc.resolvedRef,
		Commit:       stagedSrc.commit,
		Plugins:      respPlugins,
	}, matchedItem, stagedSrc, nil
}

func (m *LocalPluginManager) takePreview(token string) (*pendingPluginPreview, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, &localPluginBadRequestError{"preview_token is required"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredPreviewsLocked(time.Now())
	pv, ok := m.previews[token]
	if !ok {
		return nil, &localPluginBadRequestError{"preview_token is invalid or expired; please preview again"}
	}
	delete(m.previews, token)
	return pv, nil
}

func (m *LocalPluginManager) takeBatchPreview(token string) (*pendingBatchUpdatePreview, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, &localPluginBadRequestError{"preview_token is required"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredPreviewsLocked(time.Now())
	bpv, ok := m.batchPreviews[token]
	if !ok {
		return nil, &localPluginBadRequestError{"preview_token is invalid or expired; please preview again"}
	}
	delete(m.batchPreviews, token)
	return bpv, nil
}

func copyPluginDirSafely(srcRoot, dstRoot string) error {
	srcEval, err := filepath.EvalSymlinks(srcRoot)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dstRoot, 0o700); err != nil {
		return err
	}
	return filepath.WalkDir(srcEval, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcEval, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		base := filepath.Base(path)
		if base == ".git" || base == ".meta.json" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		dst := filepath.Join(dstRoot, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			// Disallow symlinks that escape the staged plugin directory.
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil || !isWithinDir(resolved, srcEval) {
				return fmt.Errorf("refusing symlink %q escaping plugin root", rel)
			}
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(target, dst)
		}
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		perm := info.Mode().Perm() &^ 0o022 // strip group/world write bits for safety
		if perm&0o400 == 0 {
			perm |= 0o600
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		return os.Chmod(dst, perm)
	})
}

func (m *LocalPluginManager) installStagedItem(ctx context.Context, pv *pendingPluginPreview, st *stagedPreviewItem, isUpdate, allowRestart bool) (LocalPluginView, string, bool, error) {
	// Re-verify manifest digest matches preview to prevent TOCTOU tampering.
	curHash, err := fileSHA256Hex(st.manifestPath)
	if err != nil {
		return LocalPluginView{}, "", false, fmt.Errorf("read staged manifest: %w", err)
	}
	if curHash != st.manifestSHA256 {
		return LocalPluginView{}, "", false, &localPluginConflictError{"manifest changed since preview; please re-run preview"}
	}

	lk := m.lockFor(st.id)
	lk.Lock()
	defer lk.Unlock()

	if err := os.MkdirAll(m.pluginsRoot(), 0o700); err != nil {
		return LocalPluginView{}, "", false, err
	}
	targetDir := filepath.Join(m.pluginsRoot(), st.id)

	// Preserve existing config.json (or restore from uninstall backup if absent).
	var preservedConfig []byte
	existingCfgPath := filepath.Join(targetDir, "config.json")
	if b, err := os.ReadFile(existingCfgPath); err == nil {
		preservedConfig = b
	} else {
		backupPath := filepath.Join(m.configBackupsRoot(), st.id+".config.json")
		if b, err := os.ReadFile(backupPath); err == nil {
			preservedConfig = b
		}
	}

	// Preserve existing installed_at & disabled flags if upgrading.
	oldMeta := readLocalPluginMeta(targetDir)

	// Inspect currently running state before swap so running plugins can be smoothly restarted.
	var existingBefore *discoveredLocalPlugin
	if isUpdate && allowRestart && !oldMeta.Disabled {
		if lfi, lerr := os.Lstat(targetDir); lerr == nil && lfi.Mode()&os.ModeSymlink == 0 && lfi.IsDir() {
			mfPath := filepath.Join(targetDir, "plugin.json")
			if exMF, permErr, mfErr := loadLocalPluginManifestFile(mfPath, st.id); mfErr == nil && permErr == "" {
				existingBefore = &discoveredLocalPlugin{
					id:           st.id,
					dir:          targetDir,
					resolvedDir:  targetDir,
					manifestPath: mfPath,
					manifest:     exMF,
					meta:         oldMeta,
				}
			}
		}
	}
	var wasRunning bool
	var stoppedBeforeSwap bool
	var oldStartCmd []string
	if existingBefore != nil {
		oldStatusCmd, oStart, oldStopCmd, _, _ := m.effectiveCommands(&existingBefore.manifest)
		oldStartCmd = oStart
		_, newStartCmd, newStopCmd, newRestartCmd, _ := m.effectiveCommands(&st.manifest)
		canRestart := len(newRestartCmd) > 0 || (len(newStopCmd) > 0 && len(newStartCmd) > 0) || (len(oldStopCmd) > 0 && len(newStartCmd) > 0)
		if len(oldStatusCmd) > 0 && canRestart {
			preProbe := m.runProbe(ctx, existingBefore)
			if preProbe.state == "connected" {
				wasRunning = true
				// When the new manifest relies on stop+start (no restart_cmd), stop the
				// running instance before swapping targetDir so PID/state files inside
				// PLUGIN_DIR remain visible to stop_cmd.
				if len(newRestartCmd) == 0 && len(oldStopCmd) > 0 && len(newStartCmd) > 0 {
					_, stderr, _, serr := m.runPluginCmd(ctx, existingBefore, oldStopCmd, localPluginActionTimeout, nil)
					if serr != nil {
						errTxt := firstRedactedLine(m.secrets, stderr, 200)
						if errTxt == "" {
							errTxt = redactPluginText(m.secrets, serr.Error())
						}
						return LocalPluginView{}, "", false, fmt.Errorf("stop running plugin before update failed: %s", errTxt)
					}
					stoppedBeforeSwap = true
				}
			}
		}
	}

	// Stage copy into sibling temp dir then atomically swap in.
	stageDir, err := os.MkdirTemp(m.pluginsRoot(), ".stage-"+st.id+"-*")
	if err != nil {
		if stoppedBeforeSwap && len(oldStartCmd) > 0 && existingBefore != nil {
			_, _, _, _ = m.runPluginCmd(ctx, existingBefore, oldStartCmd, localPluginActionTimeout, nil)
		}
		return LocalPluginView{}, "", false, err
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()
	if err := copyPluginDirSafely(st.srcDir, stageDir); err != nil {
		if stoppedBeforeSwap && len(oldStartCmd) > 0 && existingBefore != nil {
			_, _, _, _ = m.runPluginCmd(ctx, existingBefore, oldStartCmd, localPluginActionTimeout, nil)
		}
		return LocalPluginView{}, "", false, fmt.Errorf("stage plugin files: %w", err)
	}
	if preservedConfig != nil {
		if err := writeFileAtomic0600(filepath.Join(stageDir, "config.json"), preservedConfig); err != nil {
			if stoppedBeforeSwap && len(oldStartCmd) > 0 && existingBefore != nil {
				_, _, _, _ = m.runPluginCmd(ctx, existingBefore, oldStartCmd, localPluginActionTimeout, nil)
			}
			return LocalPluginView{}, "", false, fmt.Errorf("preserve config.json: %w", err)
		}
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	installedAt := oldMeta.InstalledAt
	if installedAt == "" {
		installedAt = nowStr
	}
	repoURL := pv.repoURL
	if repoURL == "" {
		repoURL = sanitizePluginRepoURL(pv.source)
	}
	subpathTreeHash := ""
	if !st.subpathDirty {
		subpathTreeHash = normalizeGitTreeHash(st.subpathTreeHash)
	}
	newMeta := LocalPluginMeta{
		Managed:         true,
		Source:          pv.source,
		SourceType:      pv.sourceType,
		RepoURL:         repoURL,
		Ref:             pv.ref,
		Commit:          pv.commit,
		Subpath:         normalizePluginSubpath(st.subpath),
		SubpathTreeHash: subpathTreeHash,
		ManifestSHA256:  st.manifestSHA256,
		InstalledAt:     installedAt,
		UpdatedAt:       nowStr,
		Disabled:        oldMeta.Disabled,
		AutoStart:       oldMeta.AutoStart,
	}
	if err := writeLocalPluginMeta(stageDir, newMeta); err != nil {
		if stoppedBeforeSwap && len(oldStartCmd) > 0 && existingBefore != nil {
			_, _, _, _ = m.runPluginCmd(ctx, existingBefore, oldStartCmd, localPluginActionTimeout, nil)
		}
		return LocalPluginView{}, "", false, fmt.Errorf("write .meta.json: %w", err)
	}

	// Atomic swap (with backup rollback if final rename fails).
	var oldSwap string
	if lfi, err := os.Lstat(targetDir); err == nil {
		if lfi.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(targetDir); err != nil {
				return LocalPluginView{}, "", false, err
			}
		} else {
			oldSwap = filepath.Join(m.pluginsRoot(), fmt.Sprintf(".old-%s-%d", st.id, time.Now().UnixNano()))
			if err := os.Rename(targetDir, oldSwap); err != nil {
				if stoppedBeforeSwap && len(oldStartCmd) > 0 && existingBefore != nil {
					_, _, _, _ = m.runPluginCmd(ctx, existingBefore, oldStartCmd, localPluginActionTimeout, nil)
				}
				return LocalPluginView{}, "", false, err
			}
		}
	}
	if err := os.Rename(stageDir, targetDir); err != nil {
		if oldSwap != "" {
			_ = os.Rename(oldSwap, targetDir)
			if stoppedBeforeSwap && len(oldStartCmd) > 0 && existingBefore != nil {
				_, _, _, _ = m.runPluginCmd(ctx, existingBefore, oldStartCmd, localPluginActionTimeout, nil)
			}
		}
		return LocalPluginView{}, "", false, err
	}
	cleanupStage = false
	rollbackSwap := func() {
		if oldSwap == "" {
			return
		}
		failedTmp := filepath.Join(m.pluginsRoot(), fmt.Sprintf(".failed-%s-%d", st.id, time.Now().UnixNano()))
		if rerr := os.Rename(targetDir, failedTmp); rerr == nil {
			if backErr := os.Rename(oldSwap, targetDir); backErr == nil {
				_ = os.RemoveAll(failedTmp)
				oldSwap = ""
			} else {
				_ = os.Rename(failedTmp, targetDir)
			}
		}
		if stoppedBeforeSwap && len(oldStartCmd) > 0 && existingBefore != nil {
			_, _, _, _ = m.runPluginCmd(ctx, existingBefore, oldStartCmd, localPluginActionTimeout, nil)
		}
		m.invalidateCache(st.id)
	}

	// Run optional install_cmd / update_cmd lifecycle hook after landing files.
	it, err := m.findByID(st.id)
	if err != nil {
		rollbackSwap()
		if oldSwap != "" {
			_ = os.RemoveAll(oldSwap)
		}
		return LocalPluginView{}, "", false, err
	}
	var outLines []string
	hookCmd := it.manifest.InstallCmd
	if isUpdate && len(it.manifest.UpdateCmd) > 0 {
		hookCmd = it.manifest.UpdateCmd
	}
	if len(hookCmd) > 0 {
		stdout, stderr, _, rerr := m.runPluginCmd(ctx, it, hookCmd, localPluginInstallTimeout, nil)
		if s := firstRedactedLine(m.secrets, stdout, 200); s != "" {
			outLines = append(outLines, s)
		}
		if rerr != nil {
			errTxt := firstRedactedLine(m.secrets, stderr, 200)
			if errTxt == "" {
				errTxt = redactPluginText(m.secrets, rerr.Error())
			}
			rollbackSwap()
			if oldSwap != "" {
				_ = os.RemoveAll(oldSwap)
			}
			return LocalPluginView{}, redactPluginText(m.secrets, strings.Join(outLines, "\n")), false, fmt.Errorf("lifecycle hook failed: %s", errTxt)
		}
	}
	if oldSwap != "" {
		_ = os.RemoveAll(oldSwap)
		oldSwap = ""
	}

	// Smoothly restart plugins that were running prior to the update.
	restarted := false
	if isUpdate && allowRestart && wasRunning && !it.meta.Disabled {
		_, newStartCmd, newStopCmd, newRestartCmd, _ := m.effectiveCommands(&it.manifest)
		runRestartStep := func(argv []string) error {
			stdout, stderr, _, rerr := m.runPluginCmd(ctx, it, argv, localPluginActionTimeout, nil)
			if s := firstRedactedLine(m.secrets, stdout, 200); s != "" {
				outLines = append(outLines, s)
			}
			if rerr != nil {
				errTxt := firstRedactedLine(m.secrets, stderr, 200)
				if errTxt == "" {
					errTxt = redactPluginText(m.secrets, rerr.Error())
				}
				return errors.New(errTxt)
			}
			return nil
		}
		var restartErr error
		didRestart := false
		switch {
		case stoppedBeforeSwap && len(newStartCmd) > 0:
			didRestart = true
			restartErr = runRestartStep(newStartCmd)
		case len(newRestartCmd) > 0:
			didRestart = true
			restartErr = runRestartStep(newRestartCmd)
		case len(newStopCmd) > 0 && len(newStartCmd) > 0:
			didRestart = true
			if err := runRestartStep(newStopCmd); err != nil {
				restartErr = err
			} else {
				restartErr = runRestartStep(newStartCmd)
			}
		}
		if restartErr != nil {
			m.syncProviderRegistration(it)
			m.invalidateCache(it.id)
			m.markPluginUpToDate(it, pv.commit)
			probe := m.probeOne(ctx, it, true)
			view := m.buildView(it, probe)
			m.refreshSummaryAsync(ctx)
			return view, redactPluginText(m.secrets, strings.Join(outLines, "\n")), false, fmt.Errorf("updated to v%s, but restart failed: %s", it.manifest.Version, restartErr.Error())
		}
		restarted = didRestart
	}

	m.syncProviderRegistration(it)
	m.invalidateCache(it.id)
	m.markPluginUpToDate(it, pv.commit)
	probe := m.probeOne(ctx, it, true)
	view := m.buildView(it, probe)
	m.refreshSummaryAsync(ctx)
	return view, redactPluginText(m.secrets, strings.Join(outLines, "\n")), restarted, nil
}

// ConfirmInstall executes Step 2 after explicit human review and confirmation.
func (m *LocalPluginManager) ConfirmInstall(ctx context.Context, req LocalPluginInstallRequest) ([]LocalPluginView, string, error) {
	pv, err := m.takePreview(req.PreviewToken)
	if err != nil {
		return nil, "", err
	}
	if pv.tempDir != "" {
		defer os.RemoveAll(pv.tempDir)
	}
	if pv.forPlugin != "" {
		return nil, "", &localPluginBadRequestError{"preview_token belongs to an update flow, not install"}
	}

	selected := req.SelectedIDs
	if len(selected) == 0 {
		for id := range pv.items {
			selected = append(selected, id)
		}
		sort.Strings(selected)
	}

	var installed []LocalPluginView
	var outputs []string
	for _, rawID := range selected {
		id := strings.ToLower(strings.TrimSpace(rawID))
		st := pv.items[id]
		if st == nil {
			return installed, strings.Join(outputs, "\n"), &localPluginBadRequestError{fmt.Sprintf("selected plugin %q was not part of this preview", rawID)}
		}
		v, out, _, err := m.installStagedItem(ctx, pv, st, false, false)
		if err != nil {
			return installed, strings.Join(outputs, "\n"), err
		}
		installed = append(installed, v)
		if out != "" {
			outputs = append(outputs, out)
		}
	}
	return installed, strings.Join(outputs, "\n"), nil
}

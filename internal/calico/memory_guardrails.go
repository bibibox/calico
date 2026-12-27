package calico

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// memoryHistoryDirName is the hidden Git directory stored beside router/memory/
	// so snapshots version memory/ without creating any .git files inside memory/.
	memoryHistoryDirName = ".memory-history.git"

	// memorySnapshotTimeout bounds every Git subprocess invoked for memory history
	// snapshots so a slow or wedged filesystem never stalls handover or Dream.
	memorySnapshotTimeout = 10 * time.Second

	// memorySnapshotStaleLockAge is the minimum age before a leftover index.lock
	// from an abruptly killed process is removed under the in-process repo lock.
	memorySnapshotStaleLockAge = 2 * time.Minute

	// Soft volume guardrails (runtime-only dynamic hints; never bloat static ROUTER.md).
	taskSoftWarnBytes         = 2 * taskFileBudget // 8 KiB per open tasks/<slug>.md
	instructionsSoftWarnBytes = 8 << 10            // 8 KiB soft line for instructions.md
	handoverFatTasksMaxNamed  = 10

	// Point-in-time in-memory capture limits for async handover git snapshots.
	// Memory directories are typically 20-500 KiB, so capturing bytes in RAM
	// takes <1ms and isolates the async git commit from concurrent edits.
	memorySnapshotMaxFrozenFileBytes  = 4 << 20
	memorySnapshotMaxFrozenTotalBytes = 16 << 20
)

type memorySnapshotJob struct {
	message string
	files   map[string][]byte
	frozen  bool
}

func isMemorySnapshotExcludedName(name string) bool {
	if name == "" || name == ".DS_Store" || strings.HasPrefix(name, ".calico-sync-") {
		return true
	}
	low := strings.ToLower(name)
	for _, suf := range []string{".tmp", ".temp", ".swp", ".swo"} {
		if strings.HasSuffix(low, suf) {
			return true
		}
	}
	return false
}

// captureMemorySnapshotFiles reads a point-in-time copy of regular non-temp
// files under memDir into RAM within bounded caps. Returns (nil, false) when
// the tree exceeds the in-memory cap so callers can fall back to live memDir.
func captureMemorySnapshotFiles(memDir string) (map[string][]byte, bool) {
	files := map[string][]byte{}
	var total int64
	exceeded := false
	err := filepath.WalkDir(memDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if p == memDir {
			return nil
		}
		name := d.Name()
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			if name == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || isMemorySnapshotExcludedName(name) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.Size() > memorySnapshotMaxFrozenFileBytes || total+info.Size() > memorySnapshotMaxFrozenTotalBytes {
			exceeded = true
			return fs.SkipAll
		}
		data, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if int64(len(data)) > memorySnapshotMaxFrozenFileBytes || total+int64(len(data)) > memorySnapshotMaxFrozenTotalBytes {
			exceeded = true
			return fs.SkipAll
		}
		rel, err := filepath.Rel(memDir, p)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = data
		total += int64(len(data))
		return nil
	})
	if err != nil || exceeded {
		return nil, false
	}
	return files, true
}

func materializeMemorySnapshotWorkTree(files map[string][]byte) (string, error) {
	tmpDir, err := os.MkdirTemp("", "calico-memsnap-*")
	if err != nil {
		return "", err
	}
	for rel, data := range files {
		dst := filepath.Join(tmpDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			_ = os.RemoveAll(tmpDir)
			return "", err
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			_ = os.RemoveAll(tmpDir)
			return "", err
		}
	}
	return tmpDir, nil
}

var (
	memoryHistoryLocksMu sync.Mutex
	memoryHistoryLocks   = map[string]*sync.Mutex{}
)

func memoryHistoryRepoLock(gitDir string) *sync.Mutex {
	key := filepath.Clean(gitDir)
	memoryHistoryLocksMu.Lock()
	defer memoryHistoryLocksMu.Unlock()
	mu := memoryHistoryLocks[key]
	if mu == nil {
		mu = &sync.Mutex{}
		memoryHistoryLocks[key] = mu
	}
	return mu
}

func (sp *Super) memoryHistoryDir() string {
	return filepath.Join(sp.routerDir(), memoryHistoryDirName)
}

func (sp *Super) lookupMemorySnapshotGit() (string, error) {
	lookPath := exec.LookPath
	if sp != nil && sp.memSnapshotLookPath != nil {
		lookPath = sp.memSnapshotLookPath
	}
	return lookPath("git")
}

// memoryGitEnv returns a sanitized subprocess environment that isolates memory
// snapshots from inherited GIT_* overrides, host ~/.gitconfig hooks/GPG, and
// interactive credential prompts.
func memoryGitEnv() []string {
	raw := os.Environ()
	env := make([]string, 0, len(raw)+3)
	for _, kv := range raw {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(k, "GIT_") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
	)
	return env
}

func runMemoryGit(ctx context.Context, gitBin, workDir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, gitBin, args...)
	cmd.Dir = workDir
	cmd.Env = env
	cmd.WaitDelay = 2 * time.Second
	return cmd.CombinedOutput()
}

func ensureMemoryHistoryRepo(ctx context.Context, gitBin, gitDir, memDir string, env []string) error {
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(gitDir, 0o700)

	headPath := filepath.Join(gitDir, "HEAD")
	freshInit := !isFile(headPath)
	if freshInit {
		if out, err := runMemoryGit(ctx, gitBin, memDir, env, "init", "--bare", "--quiet", "--template=", gitDir); err != nil {
			return fmt.Errorf("git init: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		_ = os.Chmod(gitDir, 0o700)
	}

	// Set identity and non-interactive safety flags strictly inside this hidden
	// repo's local config (never touching ~/.gitconfig). Skip redundant config
	// forks on subsequent snapshots once the local config is already populated.
	cfgBytes, _ := os.ReadFile(filepath.Join(gitDir, "config"))
	needCfg := freshInit ||
		!bytes.Contains(cfgBytes, []byte("bare = false")) ||
		!bytes.Contains(cfgBytes, []byte("name = Calico")) ||
		!bytes.Contains(cfgBytes, []byte("email = calico@local")) ||
		!bytes.Contains(cfgBytes, []byte("gpgsign = false")) ||
		!bytes.Contains(cfgBytes, []byte("autoDetach = false"))
	if needCfg {
		cfgPairs := [][2]string{
			{"core.bare", "false"},
			{"user.name", "Calico"},
			{"user.email", "calico@local"},
			{"commit.gpgsign", "false"},
			{"tag.gpgsign", "false"},
			{"core.quotepath", "false"},
			{"gc.autoDetach", "false"},
		}
		for _, kv := range cfgPairs {
			if out, err := runMemoryGit(ctx, gitBin, memDir, env, "--git-dir="+gitDir, "config", kv[0], kv[1]); err != nil {
				return fmt.Errorf("git config %s: %w (%s)", kv[0], err, strings.TrimSpace(string(out)))
			}
		}
	}

	// Keep transient atomic-write temp files out of history without placing any
	// .gitignore inside router/memory/.
	excludeDir := filepath.Join(gitDir, "info")
	if err := os.MkdirAll(excludeDir, 0o700); err == nil {
		const excludeBody = "*.tmp\n*.temp\n.*.tmp\n.calico-sync-*\n*.swp\n*.swo\n.DS_Store\n"
		excludePath := filepath.Join(excludeDir, "exclude")
		if cur, err := os.ReadFile(excludePath); err != nil || string(cur) != excludeBody {
			_ = os.WriteFile(excludePath, []byte(excludeBody), 0o600)
		}
	}
	return nil
}

// waitMemorySnapshots blocks until all queued/in-flight async memory history
// snapshots complete or ctx is canceled, preserving strict chronological order
// before synchronous Dream snapshots or teardown.
func (sp *Super) waitMemorySnapshots(ctx context.Context) {
	if sp == nil {
		return
	}
	if ctx == nil || ctx.Done() == nil {
		sp.memSnapshotWG.Wait()
		return
	}
	done := make(chan struct{})
	go func() {
		sp.memSnapshotWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// snapshotMemoryHistoryAsync captures a fast (<1ms) point-in-time snapshot of
// router/memory/ and commits it asynchronously on a serialized FIFO worker so
// handover never blocks on Git subprocess forks.
func (sp *Super) snapshotMemoryHistoryAsync(message string) {
	if sp == nil || strings.TrimSpace(sp.dir) == "" {
		return
	}
	memDir := sp.memDir()
	fi, err := os.Stat(memDir)
	if err != nil || !fi.IsDir() {
		return
	}
	gitBin, err := sp.lookupMemorySnapshotGit()
	if err != nil || strings.TrimSpace(gitBin) == "" {
		log.Printf("memory history snapshot (%s): skipped (git unavailable: %v)", strings.TrimSpace(message), err)
		return
	}
	files, frozen := captureMemorySnapshotFiles(memDir)
	job := memorySnapshotJob{
		message: strings.TrimSpace(message),
		files:   files,
		frozen:  frozen,
	}
	sp.memSnapshotMu.Lock()
	sp.memSnapshotQueue = append(sp.memSnapshotQueue, job)
	sp.memSnapshotWG.Add(1)
	startWorker := !sp.memSnapshotRunning
	if startWorker {
		sp.memSnapshotRunning = true
	}
	sp.memSnapshotMu.Unlock()
	if startWorker {
		go sp.drainMemorySnapshotQueue()
	}
}

func (sp *Super) drainMemorySnapshotQueue() {
	for {
		sp.memSnapshotMu.Lock()
		if len(sp.memSnapshotQueue) == 0 {
			sp.memSnapshotRunning = false
			sp.memSnapshotMu.Unlock()
			return
		}
		job := sp.memSnapshotQueue[0]
		sp.memSnapshotQueue = sp.memSnapshotQueue[1:]
		sp.memSnapshotMu.Unlock()

		func() {
			defer sp.memSnapshotWG.Done()
			if job.frozen {
				tmpDir, err := materializeMemorySnapshotWorkTree(job.files)
				if err == nil {
					defer os.RemoveAll(tmpDir)
					sp.snapshotMemoryHistoryFromWorkTree(context.Background(), tmpDir, job.message)
					return
				}
			}
			sp.snapshotMemoryHistoryFromWorkTree(context.Background(), sp.memDir(), job.message)
		}()
	}
}

// snapshotMemoryHistory records a local hidden Git snapshot of router/memory/
// inside router/.memory-history.git whenever actual staged diffs exist.
// Missing git or any subprocess failure degrades silently with a log entry and
// never blocks handover or Dream.
func (sp *Super) snapshotMemoryHistory(ctx context.Context, message string) bool {
	if sp == nil || strings.TrimSpace(sp.dir) == "" {
		return false
	}
	sp.waitMemorySnapshots(ctx)
	return sp.snapshotMemoryHistoryFromWorkTree(ctx, sp.memDir(), message)
}

func (sp *Super) snapshotMemoryHistoryFromWorkTree(ctx context.Context, workTree, message string) bool {
	if sp == nil || strings.TrimSpace(sp.dir) == "" {
		return false
	}
	if _, err := os.Stat(sp.memDir()); err != nil {
		return false
	}
	fi, err := os.Stat(workTree)
	if err != nil || !fi.IsDir() {
		return false
	}
	gitBin, err := sp.lookupMemorySnapshotGit()
	if err != nil || strings.TrimSpace(gitBin) == "" {
		log.Printf("memory history snapshot (%s): skipped (git unavailable: %v)", strings.TrimSpace(message), err)
		return false
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = "memory snapshot"
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, memorySnapshotTimeout)
	defer cancel()

	gitDir := sp.memoryHistoryDir()
	repoMu := memoryHistoryRepoLock(gitDir)
	repoMu.Lock()
	defer repoMu.Unlock()

	// Re-check router/memory existence under repoMu so teardown does not recreate
	// .memory-history.git after a temporary directory has already been removed.
	if _, err := os.Stat(sp.memDir()); err != nil {
		return false
	}

	// Clear orphaned index.lock / HEAD.lock left by a hard-killed process.
	for _, lockName := range []string{"index.lock", "HEAD.lock"} {
		lockPath := filepath.Join(gitDir, lockName)
		if lfi, lerr := os.Stat(lockPath); lerr == nil && time.Since(lfi.ModTime()) >= memorySnapshotStaleLockAge {
			_ = os.Remove(lockPath)
		}
	}

	env := memoryGitEnv()
	if err := ensureMemoryHistoryRepo(cctx, gitBin, gitDir, workTree, env); err != nil {
		log.Printf("memory history snapshot (%s): %v", msg, err)
		return false
	}

	baseArgs := []string{"--git-dir=" + gitDir, "--work-tree=" + workTree}
	if out, err := runMemoryGit(cctx, gitBin, workTree, env, append(slices.Clone(baseArgs), "add", "-A", "--", ".")...); err != nil {
		log.Printf("memory history snapshot (%s): git add: %v (%s)", msg, err, strings.TrimSpace(string(out)))
		return false
	}

	diffOut, diffErr := runMemoryGit(cctx, gitBin, workTree, env, append(slices.Clone(baseArgs), "diff", "--cached", "--quiet")...)
	if diffErr == nil {
		// Exit 0: staged tree matches HEAD (or empty index on unborn HEAD).
		return false
	}
	var exitErr *exec.ExitError
	if !errors.As(diffErr, &exitErr) || exitErr.ExitCode() != 1 {
		log.Printf("memory history snapshot (%s): git diff --cached: %v (%s)", msg, diffErr, strings.TrimSpace(string(diffOut)))
		return false
	}

	commitArgs := append(slices.Clone(baseArgs),
		"-c", "commit.gpgsign=false",
		"-c", "core.hooksPath="+os.DevNull,
		"commit", "--no-verify", "--no-gpg-sign", "-q", "-m", msg,
	)
	if out, err := runMemoryGit(cctx, gitBin, workTree, env, commitArgs...); err != nil {
		log.Printf("memory history snapshot (%s): git commit: %v (%s)", msg, err, strings.TrimSpace(string(out)))
		return false
	}
	return true
}

// ---------------------------------------------------------------- Guardrail 2: instructions.md anti-tamper on pure external turns

type instructionsGuardSnapshot struct {
	Path       string
	Existed    bool
	Content    []byte
	SHA256     [32]byte
	Mode       os.FileMode
	Sources    []string
	TriggerIDs []string
	ArmedAt    time.Time
	Gen        uint64 // instructionsGuardGen as armed; since bumped, the human saved it
}

func (g *instructionsGuardSnapshot) clone() *instructionsGuardSnapshot {
	if g == nil {
		return nil
	}
	cp := *g
	if g.Content != nil {
		cp.Content = append([]byte(nil), g.Content...)
	}
	cp.Sources = slices.Clone(g.Sources)
	cp.TriggerIDs = slices.Clone(g.TriggerIDs)
	return &cp
}

func (g *instructionsGuardSnapshot) mergeTriggers(list []*Trigger) {
	if g == nil {
		return
	}
	for _, t := range list {
		if t == nil {
			continue
		}
		if s := strings.TrimSpace(t.Source); s != "" && !slices.Contains(g.Sources, s) {
			g.Sources = append(g.Sources, s)
		}
		if id := strings.TrimSpace(t.ID); id != "" && !slices.Contains(g.TriggerIDs, id) {
			g.TriggerIDs = append(g.TriggerIDs, id)
		}
	}
}

// isExternalUntrustedTrigger reports whether t originates from an untrusted
// external source (Forge / Feishu feedback group / Peer / webhooks / plugins)
// as opposed to direct human chat or trusted local internal events.
func isExternalUntrustedTrigger(t *Trigger) bool {
	if t == nil {
		return false
	}
	s := strings.ToLower(strings.TrimSpace(t.Source))
	if s == "" {
		return false
	}
	switch s {
	case "chat", "worker", "timer", "system", "router":
		return false
	default:
		return true
	}
}

// isPureExternalUntrustedBatch reports whether every trigger in list comes
// from an external untrusted source (and contains zero human chat messages or
// local trusted internal events).
func isPureExternalUntrustedBatch(list []*Trigger) bool {
	if len(list) == 0 {
		return false
	}
	for _, t := range list {
		if !isExternalUntrustedTrigger(t) {
			return false
		}
	}
	return true
}

func (sp *Super) captureInstructionsGuardSnapshot(list []*Trigger, now time.Time) *instructionsGuardSnapshot {
	if sp == nil || strings.TrimSpace(sp.dir) == "" || !isPureExternalUntrustedBatch(list) {
		return nil
	}
	path := filepath.Join(sp.memDir(), "instructions.md")
	snap := &instructionsGuardSnapshot{
		Path:    path,
		Mode:    0o600,
		ArmedAt: now,
	}
	snap.mergeTriggers(list)

	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return snap
		}
		log.Printf("instructions guard: stat %s: %v", path, err)
		return nil
	}
	if !fi.Mode().IsRegular() {
		log.Printf("instructions guard: skipping non-regular %s (mode=%s)", path, fi.Mode())
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return snap
		}
		log.Printf("instructions guard: read %s: %v", path, err)
		return nil
	}
	snap.Existed = true
	snap.Content = data
	snap.SHA256 = sha256.Sum256(data)
	if perm := fi.Mode().Perm(); perm != 0 {
		snap.Mode = perm
	}
	return snap
}

func (sp *Super) updateInstructionsGuardLocked(list []*Trigger, startNewTurn bool, preSnap *instructionsGuardSnapshot, preSnapGen uint64) {
	if sp == nil {
		return
	}
	if startNewTurn {
		if isPureExternalUntrustedBatch(list) {
			if sp.instructionsGuardGen == preSnapGen {
				if preSnap != nil {
					preSnap.Gen = preSnapGen
				}
				sp.routerInstructionsGuard = preSnap
			} else {
				sp.routerInstructionsGuard = nil
			}
		} else {
			sp.instructionsGuardGen++
			sp.routerInstructionsGuard = nil
		}
		return
	}
	// Mid-turn delivery joining an active turn: if any human or trusted trigger
	// joins the turn, disarm so normal human instruction edits are never reverted.
	if !isPureExternalUntrustedBatch(list) {
		sp.instructionsGuardGen++
		sp.routerInstructionsGuard = nil
		return
	}
	if sp.routerInstructionsGuard != nil && sp.instructionsGuardGen == preSnapGen {
		sp.routerInstructionsGuard.mergeTriggers(list)
	}
}

func (sp *Super) takeInstructionsGuardLocked() *instructionsGuardSnapshot {
	if sp == nil {
		return nil
	}
	g := sp.routerInstructionsGuard
	sp.routerInstructionsGuard = nil
	return g
}

func (sp *Super) peekInstructionsGuardLocked() *instructionsGuardSnapshot {
	if sp == nil {
		return nil
	}
	return sp.routerInstructionsGuard.clone()
}

func (sp *Super) disarmInstructionsGuard() {
	if sp == nil {
		return
	}
	sp.mu.Lock()
	sp.instructionsGuardGen++
	sp.routerInstructionsGuard = nil
	sp.mu.Unlock()
}

func (sp *Super) verifyInstructionsGuard(clear bool) bool {
	if sp == nil {
		return false
	}
	sp.mu.Lock()
	var guard *instructionsGuardSnapshot
	if clear {
		guard = sp.takeInstructionsGuardLocked()
	} else {
		guard = sp.peekInstructionsGuardLocked()
	}
	sp.mu.Unlock()
	return sp.enforceInstructionsGuard(guard)
}

// enforceInstructionsGuard compares router/memory/instructions.md against the
// pre-turn snapshot captured for a pure external untrusted turn. Any mutation
// (edit, overwrite, deletion, replacement, or creation from absent) is
// atomically rolled back, logged, and surfaced as a security alert in chat:main.
// Must be called WITHOUT holding sp.mu.
func (sp *Super) enforceInstructionsGuard(guard *instructionsGuardSnapshot) bool {
	return sp.enforceInstructionsGuardWithOptions(guard, false)
}

// enforceInstructionsGuardWithOptions allows pre-Dream boundary checks to run
// before the Dream agent starts even though sp.dream is already set.
func (sp *Super) enforceInstructionsGuardWithOptions(guard *instructionsGuardSnapshot, ignoreDreaming bool) bool {
	if sp == nil || guard == nil || strings.TrimSpace(guard.Path) == "" {
		return false
	}
	if !ignoreDreaming {
		// Never interfere with an active Dream session.
		sp.mu.Lock()
		isDreaming := sp.dream != nil
		sp.mu.Unlock()
		if isDreaming {
			return false
		}
	}

	fi, statErr := os.Lstat(guard.Path)
	nowExisted := statErr == nil
	if statErr != nil && !os.IsNotExist(statErr) {
		log.Printf("security guardrail: stat %s failed: %v", guard.Path, statErr)
		return false
	}

	var action string
	switch {
	case !guard.Existed && !nowExisted:
		return false
	case !guard.Existed && nowExisted:
		action = "created"
	case guard.Existed && !nowExisted:
		action = "deleted"
	case !fi.Mode().IsRegular():
		action = "replaced"
	default:
		cur, err := os.ReadFile(guard.Path)
		if err != nil {
			if os.IsNotExist(err) {
				action = "deleted"
			} else {
				log.Printf("security guardrail: read %s failed: %v", guard.Path, err)
				return false
			}
		} else if sha256.Sum256(cur) == guard.SHA256 && bytes.Equal(cur, guard.Content) {
			return false
		} else {
			action = "modified"
		}
	}

	sp.mu.Lock()
	saved := sp.instructionsGuardGen != guard.Gen
	sp.mu.Unlock()
	if saved {
		return false
	}
	// It may be the human's own edit, made outside Calico meanwhile: keep it.
	kept := ""
	if (action == "created" || action == "modified") && fi.Mode().IsRegular() {
		if cur, err := os.ReadFile(guard.Path); err == nil {
			p := filepath.Join(sp.routerDir(), "instructions.rejected-"+time.Now().Format("20060102-150405")+".md")
			if err := writeFileAtomic(p, cur, 0o600); err != nil {
				log.Printf("security guardrail: keep rejected instructions.md: %v", err)
			} else {
				kept = p
			}
		}
	}

	var restoreErr error
	if guard.Existed {
		if nowExisted && !fi.Mode().IsRegular() {
			_ = os.RemoveAll(guard.Path)
		}
		mode := guard.Mode
		if mode == 0 {
			mode = 0o600
		}
		if mkErr := os.MkdirAll(filepath.Dir(guard.Path), 0o700); mkErr != nil {
			restoreErr = mkErr
		} else {
			restoreErr = writeFileAtomic(guard.Path, guard.Content, mode)
		}
	} else {
		restoreErr = os.RemoveAll(guard.Path)
	}

	srcDesc := strings.Join(guard.Sources, ", ")
	if srcDesc == "" {
		srcDesc = "external"
	}
	if restoreErr != nil {
		log.Printf("security guardrail: external turn (%s, triggers=%v) %s instructions.md, RESTORE FAILED: %v",
			srcDesc, guard.TriggerIDs, action, restoreErr)
		sp.mu.Lock()
		sp.addEntryLocked("event", mainThread,
			fmt.Sprintf("安全告警：纯外部事件轮次（%s）尝试改动 instructions.md，自动还原失败，请尽快手动核查。", srcDesc),
			routerName, "error")
		sp.mu.Unlock()
		sp.flush()
		return true
	}

	log.Printf("security guardrail: external untrusted turn (%s, triggers=%v) %s instructions.md; atomically restored pre-turn state",
		srcDesc, guard.TriggerIDs, action)

	var verbZH, resultZH string
	switch action {
	case "deleted":
		verbZH = "删除"
		resultZH = "已自动拦截并还原为轮次前原内容"
	case "created":
		verbZH = "新建"
		resultZH = "已自动拦截并移除"
	default:
		verbZH = "修改"
		resultZH = "已自动拦截并还原为轮次前原内容"
	}
	alertMsg := fmt.Sprintf("安全护栏：纯外部事件轮次（%s）尝试%s instructions.md，%s。", srcDesc, verbZH, resultZH)
	if kept != "" {
		alertMsg += "被还原的内容存在 " + kept + "，如果是你自己改的，可以从这里找回。"
	}

	sp.mu.Lock()
	sp.addEntryLocked("event", mainThread, alertMsg, routerName, "error")
	sp.mu.Unlock()
	sp.bumpMemoryVersion(true)
	sp.flush()
	return true
}

// ---------------------------------------------------------------- Guardrail 3: Dynamic soft volume reminders

// handoverFatTasksNote scans open memory/tasks/<slug>.md files and returns a
// concise runtime reminder ONLY when at least one open task exceeds 8 KiB
// (2x taskFileBudget). Returns "" when all open tasks are within threshold.
func (sp *Super) handoverFatTasksNote() string {
	if sp == nil || strings.TrimSpace(sp.dir) == "" {
		return ""
	}
	tasksDir := filepath.Join(sp.memDir(), "tasks")
	var fat []memFileStat
	for _, name := range sp.openTasks() {
		p := filepath.Join(tasksDir, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Size() > taskSoftWarnBytes {
			fat = append(fat, memFileStat{
				Path:  "tasks/" + name,
				Kind:  "task",
				Bytes: fi.Size(),
				Limit: taskSoftWarnBytes,
			})
		}
	}
	if len(fat) == 0 {
		return ""
	}
	sort.Slice(fat, func(i, j int) bool {
		if fat[i].Bytes != fat[j].Bytes {
			return fat[i].Bytes > fat[j].Bytes
		}
		return fat[i].Path < fat[j].Path
	})
	limit := len(fat)
	if limit > handoverFatTasksMaxNamed {
		limit = handoverFatTasksMaxNamed
	}
	items := make([]string, 0, limit)
	for _, f := range fat[:limit] {
		items = append(items, fmt.Sprintf("%s (%s)", f.Path, formatMemoryKB(f.Bytes)))
	}
	extra := ""
	if len(fat) > limit {
		extra = fmt.Sprintf(" (+%d more)", len(fat)-limit)
	}
	return fmt.Sprintf("Oversized open tasks (>%d KB): %s%s. Move completed logs into notes/archive/ and keep only live state and pointers.",
		taskSoftWarnBytes>>10, strings.Join(items, ", "), extra)
}

// dreamInstructionsSoftWarn returns a concise runtime reminder for Dream ONLY
// when memory/instructions.md exceeds 8 KiB. Returns "" otherwise.
func (sp *Super) dreamInstructionsSoftWarn() string {
	if sp == nil || strings.TrimSpace(sp.dir) == "" {
		return ""
	}
	p := filepath.Join(sp.memDir(), "instructions.md")
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= instructionsSoftWarnBytes {
		return ""
	}
	return fmt.Sprintf("Note: `instructions.md` is currently %s (>%d KB). Sink per-project or temporary details into topic `notes/` to keep top-level instructions lean.",
		formatMemoryKB(fi.Size()), instructionsSoftWarnBytes>>10)
}

// buildDreamPrompt renders the Dream session prompt and appends runtime-only
// soft volume guardrails when thresholds are exceeded (zero bloat otherwise).
func (sp *Super) buildDreamPrompt(date, bin string, budgetKB int, migrate string, askPermissions bool) string {
	prompt := renderDreamPrompt(date, bin, budgetKB, migrate, askPermissions)
	if warn := sp.dreamInstructionsSoftWarn(); warn != "" {
		prompt += "\n\n" + warn
	}
	return prompt
}

package calico

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNotebookArchiveGuardPrompts(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	sp.ensureMemory()
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}

	// 1) Dream prompt removes aggressive auto-cleanup rules and enforces strict redlines.
	dp := renderDreamPrompt("2026-12-07-0400", "calico", 10, "", false)
	for _, banned := range []string{
		"whose agents are gone",
		"Remove one-off single-worker task files",
	} {
		if strings.Contains(dp, banned) {
			t.Fatalf("dreamPrompt must not contain aggressive cleanup rule %q:\n%s", banned, dp)
		}
	}
	for _, want := range []string{
		"When in doubt, keep open",
		"clear closure evidence",
		"Keep open tasks",
		"running or hibernated workers awaiting sign-off",
		"read-only triage or proposals",
		"unresolved pending cards",
		"enabled timers",
		"suggest closure in the journal",
	} {
		if !strings.Contains(dp, want) {
			t.Fatalf("dreamPrompt missing archive-guard rule %q:\n%s", want, dp)
		}
	}

	// 2) Handover prompt points back to ROUTER.md conservative archive redline (no copy-paste bloat).
	hp := sp.handoverPrompt(ctxUsage{Used: 120000, Window: 200000})
	for _, want := range []string{
		"ROUTER.md",
		"tasks/done/",
		"when in doubt, keep open",
	} {
		if !strings.Contains(hp, want) {
			t.Fatalf("handoverPrompt missing archive-guard rule %q:\n%s", want, hp)
		}
	}

	// 3) Retain conservative archive redlines within the Router prompt budget.
	routerBytes, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatalf("read ROUTER.md: %v", err)
	}
	checkRouterDocBudget(t, routerBytes)
	routerText := string(routerBytes)
	for _, want := range []string{
		"Move to `tasks/done/` ONLY on clear closure",
		"NEVER with running/hibernated worker awaiting sign-off",
		"read-only triage/proposal",
		"pending card",
		"enabled timer",
		"when in doubt, keep open",
	} {
		if !strings.Contains(routerText, want) {
			t.Fatalf("ROUTER.md missing archive-guard rule %q:\n%s", want, routerText)
		}
	}
}

func TestSuperMemoryTaskStateAPI(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	memDir := sp.memDir()
	tasksDir := filepath.Join(memDir, "tasks")
	doneDir := filepath.Join(tasksDir, "done")
	idxPath := filepath.Join(tasksDir, tasksIndexFile)

	mustWrite := func(rel, body string) {
		t.Helper()
		p := filepath.Join(memDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	alphaBody := "# Alpha Release\n- **Goal**: Ship alpha safely\n- **Next**: Verify staging\n"
	mustWrite("tasks/alpha.md", alphaBody)
	sp.refreshTasksIndex()

	// Helper to decode task-state response.
	type taskStateResp struct {
		OK      bool   `json:"ok"`
		From    string `json:"from"`
		Path    string `json:"path"`
		State   string `json:"state"`
		Changed bool   `json:"changed"`
		Renamed bool   `json:"renamed"`
		Error   string `json:"error"`
	}
	postState := func(path, state string) (int, taskStateResp) {
		t.Helper()
		rec := call(http.MethodPost, "/api/super/memory/task-state", map[string]any{
			"path":  path,
			"state": state,
		})
		var out taskStateResp
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// Capture initial memory version/ETag before move.
	memBefore := call(http.MethodGet, "/api/super/memory?summary=1&include_done=0", nil)
	if memBefore.Code != 200 {
		t.Fatalf("GET /api/super/memory = %d", memBefore.Code)
	}
	var beforeMeta struct {
		DoneCount int    `json:"done_count"`
		Version   string `json:"version"`
	}
	_ = json.Unmarshal(memBefore.Body.Bytes(), &beforeMeta)

	// 1) Active -> Done archives file, preserves body, refreshes tasks/index.md, and bumps memory version.
	code, resp := postState("tasks/alpha.md", "done")
	if code != 200 || !resp.OK || resp.From != "tasks/alpha.md" || resp.Path != "tasks/done/alpha.md" || resp.State != "done" || !resp.Changed || resp.Renamed {
		t.Fatalf("active->done unexpected: code=%d resp=%+v", code, resp)
	}
	if _, err := os.Stat(filepath.Join(tasksDir, "alpha.md")); !os.IsNotExist(err) {
		t.Fatalf("source tasks/alpha.md should be removed after archive, err=%v", err)
	}
	gotArchived, err := os.ReadFile(filepath.Join(doneDir, "alpha.md"))
	if err != nil || string(gotArchived) != alphaBody {
		t.Fatalf("archived body mismatch: err=%v body=%q", err, string(gotArchived))
	}
	idxAfterArchive, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(idxAfterArchive), "alpha") || !strings.Contains(string(idxAfterArchive), "(no open tasks)") {
		t.Fatalf("tasks/index.md must immediately drop archived task:\n%s", string(idxAfterArchive))
	}

	memAfterArchive := call(http.MethodGet, "/api/super/memory?summary=1&include_done=0", nil)
	var afterArchiveMeta struct {
		DoneCount int    `json:"done_count"`
		Version   string `json:"version"`
	}
	_ = json.Unmarshal(memAfterArchive.Body.Bytes(), &afterArchiveMeta)
	if afterArchiveMeta.DoneCount != beforeMeta.DoneCount+1 || afterArchiveMeta.Version == beforeMeta.Version {
		t.Fatalf("memory summary metadata did not update after archive: before=%+v after=%+v", beforeMeta, afterArchiveMeta)
	}

	// 2) Idempotent no-op when already in target state.
	code, resp = postState("tasks/done/alpha.md", "done")
	if code != 200 || !resp.OK || resp.Changed || resp.Path != "tasks/done/alpha.md" {
		t.Fatalf("idempotent done->done unexpected: code=%d resp=%+v", code, resp)
	}

	// 3) Done -> Active restores file and immediately refreshes tasks/index.md.
	code, resp = postState("tasks/done/alpha.md", "active")
	if code != 200 || !resp.OK || resp.From != "tasks/done/alpha.md" || resp.Path != "tasks/alpha.md" || resp.State != "active" || !resp.Changed || resp.Renamed {
		t.Fatalf("done->active unexpected: code=%d resp=%+v", code, resp)
	}
	if _, err := os.Stat(filepath.Join(doneDir, "alpha.md")); !os.IsNotExist(err) {
		t.Fatalf("tasks/done/alpha.md should be removed after restore, err=%v", err)
	}
	gotRestored, err := os.ReadFile(filepath.Join(tasksDir, "alpha.md"))
	if err != nil || string(gotRestored) != alphaBody {
		t.Fatalf("restored body mismatch: err=%v body=%q", err, string(gotRestored))
	}
	idxAfterRestore, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(idxAfterRestore), "- alpha | Ship alpha safely |") {
		t.Fatalf("tasks/index.md must immediately include restored task:\n%s", string(idxAfterRestore))
	}

	// 4) Same-name collision handling (both directions) must NEVER overwrite existing files.
	mustWrite("tasks/dup.md", "# Active Dup V1\n")
	mustWrite("tasks/done/dup.md", "# Done Dup Existing\n")
	mustWrite("tasks/done/dup-2.md", "# Done Dup-2 Existing\n")

	code, resp = postState("tasks/dup.md", "done")
	if code != 200 || !resp.OK || resp.Path != "tasks/done/dup-3.md" || !resp.Changed || !resp.Renamed {
		t.Fatalf("collision active->done expected dup-3.md: code=%d resp=%+v", code, resp)
	}
	if b, _ := os.ReadFile(filepath.Join(doneDir, "dup.md")); string(b) != "# Done Dup Existing\n" {
		t.Fatalf("existing tasks/done/dup.md was clobbered: %q", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(doneDir, "dup-2.md")); string(b) != "# Done Dup-2 Existing\n" {
		t.Fatalf("existing tasks/done/dup-2.md was clobbered: %q", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(doneDir, "dup-3.md")); string(b) != "# Active Dup V1\n" {
		t.Fatalf("moved tasks/done/dup-3.md content mismatch: %q", string(b))
	}

	// Now restore tasks/done/dup.md while tasks/dup.md already exists -> should become tasks/dup-2.md.
	mustWrite("tasks/dup.md", "# Current Active Dup\n")
	code, resp = postState("tasks/done/dup.md", "active")
	if code != 200 || !resp.OK || resp.Path != "tasks/dup-2.md" || !resp.Changed || !resp.Renamed {
		t.Fatalf("collision done->active expected tasks/dup-2.md: code=%d resp=%+v", code, resp)
	}
	if b, _ := os.ReadFile(filepath.Join(tasksDir, "dup.md")); string(b) != "# Current Active Dup\n" {
		t.Fatalf("existing tasks/dup.md was clobbered: %q", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(tasksDir, "dup-2.md")); string(b) != "# Done Dup Existing\n" {
		t.Fatalf("restored tasks/dup-2.md content mismatch: %q", string(b))
	}
	idxAfterCollision, _ := os.ReadFile(idxPath)
	if !strings.Contains(string(idxAfterCollision), "- dup-2 | Done Dup Existing |") {
		t.Fatalf("tasks/index.md must include collision-renamed restored slug:\n%s", string(idxAfterCollision))
	}

	// 5) Path traversal, symlink escape, index.md, invalid dirs, and invalid states are strictly rejected.
	outside := filepath.Join(t.TempDir(), "escape.md")
	if err := os.WriteFile(outside, []byte("# Secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(outside, filepath.Join(tasksDir, "evil-link.md"))
	mustWrite("notes/topic.md", "# Topic\n")

	for _, badPath := range []string{
		"",
		"../instructions.md",
		"tasks/../instructions.md",
		"tasks/done/../../instructions.md",
		"/etc/passwd",
		"tasks\\alpha.md",
		"tasks/sub/alpha.md",
		"tasks/done/sub/alpha.md",
		"tasks/index.md",
		"tasks/done/index.md",
		"tasks/INDEX.MD",
		"tasks/.keep",
		"tasks/.hidden.md",
		"tasks/alpha.txt",
		"notes/topic.md",
		"instructions.md",
		"tasks/evil-link.md",
	} {
		c, r := postState(badPath, "done")
		if c != http.StatusBadRequest {
			t.Fatalf("bad path %q expected 400, got %d (%+v)", badPath, c, r)
		}
	}
	if c, r := postState("tasks/alpha.md", "archived"); c != http.StatusBadRequest {
		t.Fatalf("invalid state expected 400, got %d (%+v)", c, r)
	}
	if c, r := postState("tasks/alpha.md", ""); c != http.StatusBadRequest {
		t.Fatalf("empty state expected 400, got %d (%+v)", c, r)
	}
	if c, r := postState("tasks/nonexistent.md", "done"); c != http.StatusNotFound {
		t.Fatalf("missing active task expected 404, got %d (%+v)", c, r)
	}
	if c, r := postState("tasks/done/nonexistent.md", "active"); c != http.StatusNotFound {
		t.Fatalf("missing done task expected 404, got %d (%+v)", c, r)
	}
}

func TestSuperNotebookSupplementsUncoveredActiveWorkers(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	tasksDir := filepath.Join(sp.memDir(), "tasks")

	deployDoc := "# Release Pipeline\n- **Workers**: wk-build, wk-verify\n- **Next**: Run smoke tests\n"
	planDoc := "# Quarterly Docs Audit\n- **Next**: Wait for reviewer\n"
	if err := os.WriteFile(filepath.Join(tasksDir, "deploy.md"), []byte(deployDoc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tasksDir, "docs-audit.md"), []byte(planDoc), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	sp.mu.Lock()
	sp.st.Workers["wk-build"] = &Worker{
		Name: "wk-build", Label: "构建发版", Status: "working", Thread: mainThread, CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.st.Workers["wk-verify"] = &Worker{
		Name: "wk-verify", Label: "验收检查", Status: "blocked", Thread: mainThread, CreatedAt: now.Add(-9 * time.Minute),
	}
	sp.st.Workers["wk-build-extra"] = &Worker{
		Name: "wk-build-extra", Label: "额外构建排查", Status: "working", Thread: mainThread, CreatedAt: now.Add(-8 * time.Minute),
	}
	sp.st.Workers["wk-solo-labeled"] = &Worker{
		Name: "wk-solo-labeled", Label: "修分页单测", Task: "Long raw brief that should yield to Label", Note: "正在跑回归", Status: "working", Thread: mainThread, CreatedAt: now.Add(-5 * time.Minute),
	}
	sp.st.Workers["wk-solo-blocked"] = &Worker{
		Name: "wk-solo-blocked", Task: "排查内存抖动并输出方案", Status: "blocked", Thread: mainThread, CreatedAt: now.Add(-4 * time.Minute),
	}
	sp.st.Workers["wk-solo-idle"] = &Worker{
		Name: "wk-solo-idle", Label: "等拍板方案", Status: "idle", Thread: mainThread, CreatedAt: now.Add(-3 * time.Minute),
	}
	sp.st.Workers["wk-ended"] = &Worker{
		Name: "wk-ended", Label: "已结束任务", Status: "done", Ended: true, Thread: mainThread, CreatedAt: now.Add(-2 * time.Minute),
	}
	sp.st.Workers["wk-stopped"] = &Worker{
		Name: "wk-stopped", Label: "手动停止", Status: "stopped", Stopped: true, Thread: mainThread, CreatedAt: now.Add(-1 * time.Minute),
	}
	sp.mu.Unlock()

	rec := call(http.MethodGet, "/api/super/notebook", nil)
	if rec.Code != 200 {
		t.Fatalf("GET /api/super/notebook = %d: %s", rec.Code, rec.Body.String())
	}
	var nb notebookView
	if err := json.Unmarshal(rec.Body.Bytes(), &nb); err != nil {
		t.Fatalf("unmarshal notebook: %v", err)
	}

	byID := map[string]notebookTask{}
	for _, tk := range nb.Tasks {
		byID[tk.ID] = tk
	}

	// Task cards remain present, and multi-worker deploy.md escalates to attn because wk-verify is blocked.
	if deploy, ok := byID["deploy"]; !ok || deploy.Tone != "attn" || deploy.Worker != "wk-verify" {
		t.Fatalf("deploy task card unexpected: ok=%v card=%+v", ok, deploy)
	}
	if _, ok := byID["docs-audit"]; !ok {
		t.Fatalf("docs-audit task card missing: %+v", nb.Tasks)
	}

	// Covered workers (including the second worker mentioned in deploy.md) must NOT be duplicated.
	if _, dup := byID["w:wk-build"]; dup {
		t.Fatalf("covered worker wk-build must not be duplicated in notebook: %+v", nb.Tasks)
	}
	if _, dup := byID["w:wk-verify"]; dup {
		t.Fatalf("second covered worker wk-verify must not be duplicated in notebook: %+v", nb.Tasks)
	}

	// Uncovered active workers MUST be supplemented even when open task cards exist on disk.
	if w, ok := byID["w:wk-solo-labeled"]; !ok || w.Title != "修分页单测" || w.Note != "正在跑回归" || w.Tone != "active" || w.Worker != "wk-solo-labeled" || w.Path != "" {
		t.Fatalf("uncovered labeled worker unexpected: ok=%v card=%+v", ok, w)
	}
	if w, ok := byID["w:wk-solo-blocked"]; !ok || w.Title != "排查内存抖动并输出方案" || w.Tone != "attn" || w.Worker != "wk-solo-blocked" {
		t.Fatalf("uncovered blocked worker unexpected: ok=%v card=%+v", ok, w)
	}
	if w, ok := byID["w:wk-solo-idle"]; !ok || w.Title != "等拍板方案" || w.Tone != "idle" {
		t.Fatalf("uncovered idle worker unexpected: ok=%v card=%+v", ok, w)
	}
	// Token-boundary check: wk-build mention in deploy.md must not suppress wk-build-extra.
	if w, ok := byID["w:wk-build-extra"]; !ok || w.Tone != "active" {
		t.Fatalf("token-distinct uncovered worker wk-build-extra must appear: ok=%v card=%+v", ok, w)
	}

	// Ended / stopped workers must NEVER be supplemented.
	if _, bad := byID["w:wk-ended"]; bad {
		t.Fatalf("ended worker must not appear in notebook: %+v", nb.Tasks)
	}
	if _, bad := byID["w:wk-stopped"]; bad {
		t.Fatalf("stopped worker must not appear in notebook: %+v", nb.Tasks)
	}
}

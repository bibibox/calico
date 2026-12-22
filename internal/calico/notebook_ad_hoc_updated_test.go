package calico

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSuperNotebookTaskUpdatedAtUsesMtimeAndAdHocLatestActivity(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)

	tasksDir := filepath.Join(sp.dir, "router", "memory", "tasks")
	if err := os.MkdirAll(tasksDir, 0o755); err != nil {
		t.Fatalf("mkdir tasks: %v", err)
	}
	taskPath := filepath.Join(tasksDir, "cross-day-task.md")
	if err := os.WriteFile(taskPath, []byte("# 跨天任务\n- [x] 第一步\n- [ ] 第二步\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileMod := time.Date(2026, 12, 8, 15, 30, 0, 0, time.UTC)
	if err := os.Chtimes(taskPath, fileMod, fileMod); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	createdYest := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	reportedToday := time.Date(2026, 12, 10, 9, 15, 0, 0, time.UTC)
	sp.mu.Lock()
	sp.st.Workers["wk-reported"] = &Worker{
		Name:      "wk-reported",
		Label:     "有最新汇报",
		Kind:      "codex",
		Status:    "working",
		CreatedAt: createdYest,
		ReportAt:  reportedToday,
	}
	sp.st.Workers["wk-created-only"] = &Worker{
		Name:      "wk-created-only",
		Label:     "尚未汇报",
		Kind:      "claude",
		Status:    "working",
		CreatedAt: createdYest,
	}
	sp.mu.Unlock()

	rec := call("GET", "/api/super/notebook", nil)
	if rec.Code != 200 {
		t.Fatalf("GET /api/super/notebook status=%d body=%s", rec.Code, rec.Body.String())
	}
	var nb notebookView
	if err := json.Unmarshal(rec.Body.Bytes(), &nb); err != nil {
		t.Fatalf("unmarshal notebook: %v", err)
	}

	byID := map[string]notebookTask{}
	for _, tk := range nb.Tasks {
		byID[tk.ID] = tk
	}

	fileTask, ok := byID["cross-day-task"]
	if !ok {
		t.Fatalf("missing file task in notebook: %+v", nb.Tasks)
	}
	if !fileTask.UpdatedAt.Equal(fileMod) {
		t.Fatalf("file task updated_at = %v, want %v", fileTask.UpdatedAt, fileMod)
	}

	repTask, ok := byID["w:wk-reported"]
	if !ok {
		t.Fatalf("missing ad-hoc reported worker task in notebook: %+v", nb.Tasks)
	}
	if !repTask.UpdatedAt.Equal(reportedToday) {
		t.Fatalf("ad-hoc reported worker updated_at = %v, want ReportAt %v", repTask.UpdatedAt, reportedToday)
	}

	createdOnlyTask, ok := byID["w:wk-created-only"]
	if !ok {
		t.Fatalf("missing ad-hoc created-only worker task in notebook: %+v", nb.Tasks)
	}
	if !createdOnlyTask.UpdatedAt.Equal(createdYest) {
		t.Fatalf("ad-hoc created-only worker updated_at = %v, want CreatedAt %v", createdOnlyTask.UpdatedAt, createdYest)
	}
}

package calico

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRouterActivityEmitsOnlyRetryingAndNeverProbesTools(t *testing.T) {
	ctx := context.Background()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), ".claude"))
	srv, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
		{name: routerName, paneID: "r1:p1", wsID: "r1", kind: "claude", status: "working", cwd: t.TempDir()},
	})
	routerCwd := sp.routerDir()
	mock.mu.Lock()
	mock.panes[0].cwd = routerCwd
	mock.mu.Unlock()

	// Seed a real transcript with tool calls to confirm superState no longer parses or emits per-tool activity.
	sessID := "11111111-2222-3333-4444-555555555555"
	projDir := filepath.Join(srv.claudeConfigDir(), "projects", claudeProjectSlug(routerCwd))
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir projDir: %v", err)
	}
	logPath := filepath.Join(projDir, sessID+".jsonl")
	b, err := json.Marshal(map[string]any{
		"type":      "assistant",
		"timestamp": time.Now().Format(time.RFC3339Nano),
		"message": map[string]any{
			"id": "m1",
			"content": []map[string]any{
				{"type": "tool_use", "id": "tu1", "name": "Read", "input": map[string]any{"file_path": "/secret/memory/instructions.md"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(logPath, append(b, '\n'), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}

	sp.mu.Lock()
	sp.routerAskedAt = time.Now()
	sp.routerAskedChat = true
	sp.dirty = false
	sp.notifyBuf = nil
	sp.mu.Unlock()

	// Normal working chat turn keeps Activity empty (client rotates playful thinking copy).
	viewWorking := srv.superState(ctx)
	if viewWorking.Router.Status != "working" || viewWorking.Router.TurnKind != "chat" || viewWorking.Router.Activity != "" {
		t.Fatalf("working chat turn = status:%q turn_kind:%q activity:%q, want working/chat/empty",
			viewWorking.Router.Status, viewWorking.Router.TurnKind, viewWorking.Router.Activity)
	}

	// Genuine automatic retry on a chat turn still exposes Activity="retrying".
	mock.setPane(routerName, "idle", "❯ ")
	sp.mu.Lock()
	sp.routerRetrying = true
	sp.routerRetryWasChat = true
	sp.mu.Unlock()
	viewRetrying := srv.superState(ctx)
	if viewRetrying.Router.Status != "working" || viewRetrying.Router.TurnKind != "chat" || viewRetrying.Router.Activity != routerActivityRetrying {
		t.Fatalf("retrying chat turn = status:%q turn_kind:%q activity:%q, want working/chat/%q",
			viewRetrying.Router.Status, viewRetrying.Router.TurnKind, viewRetrying.Router.Activity, routerActivityRetrying)
	}

	// Background retry stays quiet.
	sp.mu.Lock()
	sp.routerRetryWasChat = false
	sp.routerAskedChat = false
	sp.mu.Unlock()
	viewBg := srv.superState(ctx)
	if viewBg.Router.TurnKind != "background" || viewBg.Router.Activity != "" {
		t.Fatalf("background retrying turn = turn_kind:%q activity:%q, want background/empty",
			viewBg.Router.TurnKind, viewBg.Router.Activity)
	}
}

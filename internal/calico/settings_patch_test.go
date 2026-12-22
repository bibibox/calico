package calico

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPatchSettingsCrossFieldNormalization(t *testing.T) {
	t.Parallel()
	s, sp, _ := newMemoryTestServer(t)
	h := s.Routes()

	patch := func(body string) Settings {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, "/api/super/settings", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+s.token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PATCH /api/super/settings %s = HTTP %d: %s", body, rec.Code, rec.Body.String())
		}
		var out struct {
			Settings Settings `json:"settings"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode settings: %v", err)
		}
		return out.Settings
	}

	// 1) Clearing router_fallback_kind alone must also clear stale router_fallback_model.
	got := patch(`{"router_fallback_kind":"codex","router_fallback_model":"o3"}`)
	if got.RouterFallbackKind != "codex" || got.RouterFallbackModel != "o3" {
		t.Fatalf("seed fallback failed: %+v", got)
	}
	got = patch(`{"router_fallback_kind":""}`)
	if got.RouterFallbackKind != "" || got.RouterFallbackModel != "" {
		t.Fatalf("clearing router_fallback_kind must clear router_fallback_model, got kind=%q model=%q", got.RouterFallbackKind, got.RouterFallbackModel)
	}

	// 2) Switching router_kind / router_model alone must re-normalize router_effort
	// (preserving effort for unparameterized cursor models, clearing it when
	// switching to a baked-effort parameterized model or effort-suffixed agy model).
	got = patch(`{"router_kind":"codex","router_model":"o3","router_effort":"xhigh"}`)
	if got.RouterEffort != "xhigh" {
		t.Fatalf("seed router effort failed: %+v", got)
	}
	got = patch(`{"router_kind":"cursor"}`)
	if got.RouterKind != "cursor" || got.RouterEffort != "xhigh" {
		t.Fatalf("switching router_kind to unparameterized cursor must preserve router_effort, got kind=%q effort=%q", got.RouterKind, got.RouterEffort)
	}
	got = patch(`{"router_model":"claude-opus-4-8[context=1m,effort=high,fast=false]"}`)
	if got.RouterEffort != "" {
		t.Fatalf("switching cursor router_model to baked-effort selector must clear router_effort, got effort=%q", got.RouterEffort)
	}

	// 3) Switching worker_kind / worker_model alone must re-normalize worker_effort.
	got = patch(`{"worker_kind":"codex","worker_effort":"high"}`)
	if got.WorkerEffort != "high" {
		t.Fatalf("seed worker effort failed: %+v", got)
	}
	got = patch(`{"worker_kind":"cursor","worker_model":"claude-opus-4-8[context=1m,effort=high,fast=false]"}`)
	if got.WorkerKind != "cursor" || got.WorkerEffort != "" {
		t.Fatalf("switching worker to baked-effort cursor model must clear worker_effort, got kind=%q effort=%q", got.WorkerKind, got.WorkerEffort)
	}

	// 4) Switching worker_machine must normalize machine first, then validate worker_kind & normalize worker_cwd.
	got = patch(`{"worker_machine":"remote-box","worker_kind":"remote-only-plug","worker_cwd":"~"}`)
	if got.WorkerMachine != "remote-box" || got.WorkerKind != "remote-only-plug" || got.WorkerCwd != "~" {
		t.Fatalf("seed remote worker failed: %+v", got)
	}
	// Switching back to local via alias "local" without sending worker_kind or worker_cwd:
	// - worker_machine normalizes to ""
	// - remote-only-plug is no longer valid locally and falls back cleanly
	// - worker_cwd "~" expands against local home
	got = patch(`{"worker_machine":"local"}`)
	if got.WorkerMachine != "" {
		t.Fatalf("worker_machine='local' must normalize to empty, got %q", got.WorkerMachine)
	}
	if got.WorkerKind == "remote-only-plug" {
		t.Fatalf("switching worker_machine to local must clear invalid remote-only worker_kind, got %q", got.WorkerKind)
	}
	if got.WorkerCwd != s.home {
		t.Fatalf("switching worker_machine to local must expand '~' worker_cwd to %q, got %q", s.home, got.WorkerCwd)
	}

	// Sending worker_machine="hub" + remote-only worker_kind together must reject remote-only kind.
	got = patch(`{"worker_machine":"hub","worker_kind":"remote-only-plug"}`)
	if got.WorkerMachine != "" || got.WorkerKind == "remote-only-plug" {
		t.Fatalf("worker_machine='hub' normalized too late: machine=%q kind=%q", got.WorkerMachine, got.WorkerKind)
	}

	// Switching to a remote machine when worker_cwd is empty sets "~".
	sp.mu.Lock()
	sp.st.Settings.WorkerCwd = ""
	sp.mu.Unlock()
	got = patch(`{"worker_machine":"remote-box"}`)
	if got.WorkerMachine != "remote-box" || got.WorkerCwd != "~" {
		t.Fatalf("switching to remote machine with empty cwd must set '~', got machine=%q cwd=%q", got.WorkerMachine, got.WorkerCwd)
	}

	// 5) Partial routine PATCH normalizes its own schedule while preserving untouched routines.
	got = patch(`{"morning_brief":{"enabled":true,"at":"8:05","day":"sun"}}`)
	if got.MorningBrief == nil || !got.MorningBrief.Enabled || got.MorningBrief.At != "08:05" || got.MorningBrief.Day != "" {
		t.Fatalf("morning_brief PATCH normalization failed: %+v", got.MorningBrief)
	}
	if got.WeeklyReview == nil || !got.WeeklyReview.Enabled {
		t.Fatalf("morning_brief PATCH clobbered weekly_review: %+v", got.WeeklyReview)
	}
}

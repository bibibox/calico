package calico

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// Calico's workers belong to no project: project sessions (the GET and
// Dream's inputs) neither list them, under a project or unclassified, nor
// return their rows recorded before as activity, and they cannot be filed by
// hand. A personal session recorded before still is, and can be filed.
func TestProjectSessionsLeaveWorkersOut(t *testing.T) {
	h := newTestAPIHub(t, "projworker")
	db := h.srv.sup.db
	p, err := createHubProject(db, hubProjectRequest{Name: "P", Directories: []projectDirectory{{"", t.TempDir()}}})
	if err != nil {
		t.Fatal(err)
	}
	dir := p.Directories[0].Path
	h.sup.mu.Lock()
	h.sup.st.Workers["fix-ci"] = &Worker{Name: "fix-ci", Label: "修 CI", Kind: "claude", Session: "w-sess", Cwd: dir, Status: "working", CreatedAt: time.Now()}
	h.sup.mu.Unlock()

	// Both were recorded under P by its link; the worker's as a worker.
	var stored []projectSessionRow
	for _, s := range []string{"w-sess", "mine"} {
		stored = append(stored, projectSessionRow{SessionRef: SessionRef{Title: "t", Kind: "claude", Session: s, Cwd: dir},
			Updated: "2026-12-01T08:00:00Z", Project: p.ID, Automatic: p.ID, bound: dir})
	}
	if err := saveProjectActivity(db, 1, stored); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE project_activity_sessions SET worker = 1 WHERE session = 'w-sess'`); err != nil {
		t.Fatal(err)
	}

	rows, _, recorded, _, err := h.srv.projectSessionRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Session == "w-sess" {
			t.Fatalf("worker listed: %+v", r)
		}
	}
	if len(recorded) != 1 || recorded[0].Session != "mine" || recorded[0].Project != p.ID {
		t.Fatalf("recorded = %+v, want only mine under P", recorded)
	}
	var worker int
	if err := db.QueryRow(`SELECT worker FROM project_activity_sessions WHERE session = 'w-sess'`).Scan(&worker); err != nil || worker != 1 {
		t.Fatalf("worker's stored row = %d, %v; want kept as is", worker, err)
	}

	for session, code := range map[string]int{"w-sess": http.StatusBadRequest, "mine": http.StatusOK} {
		for _, project := range []string{p.ID, ""} {
			body := map[string]any{"kind": "claude", "session": session, "project": project}
			if resp, raw := h.doOwner(http.MethodPost, "/api/super/project-sessions", body); resp.StatusCode != code {
				t.Fatalf("POST %v = %d %s, want %d", body, resp.StatusCode, raw, code)
			}
		}
	}
}

package calico

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Archiving a session takes it out of the project lists into a list of its
// own, marked in the history, and leaves it there once nothing lists it any
// more. It is back when restored, when a pane runs it, or when it talks again
// outside herdr, not when an app merely opened it. A worker's session, or one
// nothing lists, is not archived.
func TestArchiveSession(t *testing.T) {
	h := newTestAPIHub(t, "archive")
	setupTCCGuardTest(t)
	codex := filepath.Join(h.dir, "codex")
	for k, v := range map[string]string{"CODEX_HOME": codex, "CLAUDE_CONFIG_DIR": filepath.Join(h.dir, ".claude"),
		"CURSOR_CONFIG_DIR": "", "CURSOR_DATA_DIR": "", "XDG_CONFIG_HOME": ""} {
		t.Setenv(k, v)
	}
	s, db, dir := h.srv, h.srv.sup.db, projectLaunchTempDir(t)
	p, err := createHubProject(db, hubProjectRequest{Name: "P", Directories: []projectDirectory{{"", dir}}})
	if err != nil {
		t.Fatal(err)
	}
	const mine, other = "019b0000-1111-4222-8333-444444444451", "019b0000-1111-4222-8333-444444444452"
	now := time.Now().Truncate(time.Second)
	isolateHistory(t)
	history.Lock()
	history.list, history.loaded = []*Ended{
		{ID: "h1", Kind: "codex", Session: mine, Title: "旧会话", Cwd: dir, Ended: now, CalicoBorn: true},
		{ID: "h2", Kind: "codex", Session: other, Title: "另一个", Cwd: dir, Ended: now, CalicoBorn: true},
		{ID: "h3", Kind: "claude", Session: "w-sess", Title: "worker", Cwd: dir, Ended: now, CreatedBy: "calico"},
	}, true
	history.Unlock()

	talk := func(session string, answered time.Time) {
		t.Helper()
		talkRollout(t, codex, session, now, slices.Concat(cxTalk(session, now.Add(-time.Hour), answered), cxReopened(now))...)
	}
	talk(mine, now.Add(-time.Minute))

	post := func(kind, session string, archived any, code int) {
		t.Helper()
		body := map[string]any{"kind": kind, "session": session, "archived": archived}
		if resp, raw := h.doOwner(http.MethodPost, "/api/super/session-archive", body); resp.StatusCode != code {
			t.Fatalf("POST %v = %d %s, want %d", body, resp.StatusCode, raw, code)
		}
	}
	// want checks what the project lists, what it lists as archived ("session title"), and the history's marks.
	want := func(shown, archived string) {
		t.Helper()
		var got struct{ Sessions, Archived, Recorded []projectSessionRow }
		if _, raw := h.doOwner(http.MethodGet, "/api/super/project-sessions", nil); json.Unmarshal(raw, &got) != nil {
			t.Fatalf("project sessions: %s", raw)
		}
		names := func(rows []projectSessionRow) string {
			var out []string
			for _, r := range rows {
				if r.Project != p.ID {
					t.Errorf("%s under %q, want %s", r.Session, r.Project, p.ID)
				}
				out = append(out, r.Session[len(r.Session)-2:]+" "+r.Title)
			}
			slices.Sort(out)
			return strings.Join(out, ", ")
		}
		if a, b := names(got.Sessions), names(got.Archived); a != shown || b != archived || len(got.Recorded) != 0 {
			t.Fatalf("listed %q, archived %q, recorded %+v; want %q and %q", a, b, got.Recorded, shown, archived)
		}
		for _, e := range s.endedViews(s.endedSessions()) {
			if e.Archived != strings.Contains(archived, e.Title) {
				t.Errorf("history %s archived = %v", e.Title, e.Archived)
			}
		}
	}

	want("51 旧会话, 52 另一个", "")
	post("claude", "w-sess", true, http.StatusNotFound)
	post("codex", "019b0000-1111-4222-8333-444444444459", true, http.StatusNotFound)
	post("codex", mine, nil, http.StatusBadRequest)
	post("codex", mine, true, http.StatusOK)
	want("52 另一个", "51 旧会话")
	post("codex", mine, false, http.StatusOK)
	want("51 旧会话, 52 另一个", "")

	// Later endings never push it out of the history, nor right after it is restored.
	endings := func() {
		t.Helper()
		for i := range maxEnded + 1 {
			s.remember(&Ended{Kind: "claude", Session: fmt.Sprint("w-", i), Title: "filler", Name: "w", CreatedBy: "calico", Ended: now})
		}
		s.remember(&Ended{Kind: "codex", Session: other, Title: "另一个", Cwd: dir, Ended: now})
	}
	post("codex", mine, true, http.StatusOK)
	endings()
	want("52 另一个", "51 旧会话")
	post("codex", mine, false, http.StatusOK)
	s.remember(&Ended{Kind: "claude", Session: "w-last", Title: "filler", CreatedBy: "calico", Ended: now})
	want("51 旧会话, 52 另一个", "")
	// Gone from the history anyway, it is still there to restore, back into it.
	post("codex", mine, true, http.StatusOK)
	s.forgetSession("codex", "", mine)
	want("52 另一个", "51 旧会话")
	post("codex", mine, false, http.StatusOK)
	want("51 旧会话, 52 另一个", "")

	// Opened in its app: its log moves, its talk does not. A message after brings it back, started in Calico or not.
	post("codex", mine, true, http.StatusOK)
	at := time.UnixMilli(s.archivedNow()[newSessionKey("codex", mine, "")].at)
	talk(mine, at.Add(-time.Second))
	s.reviveArchived(t.Context())
	want("52 另一个", "51 旧会话")
	talk(mine, at.Add(time.Second))
	s.reviveArchived(t.Context())
	want("51 旧会话, 52 另一个", "")

	// A pane that runs it brings it back too, whatever it says.
	post("codex", other, true, http.StatusOK)
	want("51 旧会话", "52 另一个")
	for i := range maxEnded + 1 {
		s.remember(&Ended{Kind: "claude", Session: fmt.Sprint("w-", i), Title: "filler", CreatedBy: "calico", Ended: now})
	}
	s.remember(&Ended{Kind: "codex", Session: mine, Title: "旧会话", Cwd: dir, Ended: now})
	l, err := s.reserveLaunch(newSessionKey("codex", other, ""), "codex-1")
	if err != nil {
		t.Fatal(err)
	}
	l.attach("w7:p1")
	want("51 旧会话, 52 另一个", "")
	// ... and stays in the history when that pane fails to start, whatever ends next.
	s.remember(&Ended{Kind: "claude", Session: "w-last", Title: "filler", CreatedBy: "calico", Ended: now})
	want("51 旧会话, 52 另一个", "")
}

// Closing a pane with archive archives its session once it closed; its session is not archived while a pane runs it, nor
// one of a pane that stays open or runs none.
func TestArchiveClosesItsPane(t *testing.T) {
	isolateHistory(t)
	resetTitlesForTest(t)
	r := newPaneRig(t)
	k, archive := newSessionKey("claude", paneRigNative, ""), map[string]any{"archive": true}
	archived := func() bool { _, ok := r.h.srv.archivedNow()[k]; return ok }
	body := map[string]any{"kind": "claude", "session": paneRigNative, "archived": true}
	if resp, raw := r.h.doOwner(http.MethodPost, "/api/super/session-archive", body); resp.StatusCode != http.StatusConflict || archived() {
		t.Fatalf("archived under its pane: %d %s", resp.StatusCode, raw)
	}
	for _, c := range []struct {
		why           string
		target, input map[string]any
		code          int
		sent          string
		archived      bool
	}{
		{"an old run", with(r.mine, "binding", "old"), archive, 409, "", false},
		{"a shell", r.shell, archive, 409, "", false},
		{"more than a close takes", r.mine, map[string]any{"archive": true, "x": 1}, 400, "", false},
		{"its pane", r.mine, archive, 200, "close w1", true},
	} {
		if code, says, sent := r.do("close", c.target, c.input); code != c.code || strings.Join(sent, "; ") != c.sent || archived() != c.archived {
			t.Fatalf("%s: %d %s, sent %q, archived %v", c.why, code, says, sent, archived())
		}
	}
}

// A database from before archiving keeps its sessions, none archived.
func TestSessionArchiveMigrates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "herd.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE sessions DROP COLUMN archived`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO sessions (id, kind, machine, native) VALUES ('a', 'claude', '', 'n1')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if db, err = openDB(path); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if m, err := archivedSessions(db); err != nil || len(m) != 0 {
		t.Fatalf("archived = %v, %v", m, err)
	}
	if err := archiveSession(db, archivedSession{SessionRef{Kind: "claude", Session: "n1", Title: "t"}, 5}); err != nil {
		t.Fatal(err)
	}
	if m, err := archivedSessions(db); err != nil || m[sessionKey{"claude", "", "n1"}].Title != "t" {
		t.Fatalf("archived = %v, %v", m, err)
	}
}

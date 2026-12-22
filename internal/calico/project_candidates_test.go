package calico

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Project candidates are the human's own sessions on every machine, one each
// by kind + machine + native id: the livest row's status, the latest activity,
// the full cwd on its own machine. Calico's router, workers and Dream are left
// out, and no session ID is given out.
func TestProjectCandidatesMergePersonalSessions(t *testing.T) {
	hub := newTestAPIHub(t, "projcand")
	hub.sup.mu.Lock()
	hub.sup.st.Workers["fix-ci"] = &Worker{Name: "fix-ci", Kind: "claude", Session: "w-sess"}
	hub.sup.st.Workers["claude-9"] = &Worker{Name: "claude-9", Kind: "claude", Session: "w9-sess", Ended: true}
	hub.sup.mu.Unlock()
	now := time.Now()
	ago := func(d time.Duration) *time.Time { t := now.Add(-d); return &t }
	const cx1, cx2, cx3 = "019a0000-1111-2222-3333-444444444441", "019a0000-1111-2222-3333-444444444442", "019a0000-1111-2222-3333-444444444443"
	deep := filepath.Join(hub.dir, strings.Repeat("很长的目录名/", 40), "app") // past what a ref keeps for show
	onNode := filepath.Join(hub.dir, "proj")                             // the hub's home path, but on mbp
	panes := []AgentView{
		{Name: "claude-1", Kind: "Claude", Session: "s-work", Status: "working", Cwd: deep, IsAgent: true, CreatedAt: ago(time.Hour)},
		{Name: "claude-2", Kind: "claude", Session: "s-done", Status: "done", IsAgent: true, CreatedAt: ago(2 * time.Hour)},
		{Name: "claude-3", Kind: "claude", Session: "s-idle", Status: "idle", IsAgent: true, CreatedAt: ago(3 * time.Hour)},
		{Name: "codex-1", Kind: "codex", Session: cx1, Machine: "mbp", Status: "blocked", Cwd: onNode, IsAgent: true, CreatedAt: ago(4 * time.Hour)},
		{Name: "claude-4", Kind: "claude", Session: "s-err", Status: "error", Seen: true, IsAgent: true, CreatedAt: ago(60 * 24 * time.Hour)}, // an error stays one once looked at
		{Name: "fix-ci", Kind: "claude", Session: "w-sess", Status: "working", IsAgent: true, CreatedAt: ago(0)},
		{Name: routerLabel, WorkspaceLabel: routerLabel, Kind: "claude", Session: "router-sess", Status: "working", IsAgent: true, CreatedAt: ago(0)},
		// An ended worker's handle: the Hub's duty mark keeps a personal pane, never one on the worker's session; unmarked, the name hides it.
		{Name: "claude-9", Kind: "claude", Session: "s-mine", Status: "idle", Duty: "on", IsAgent: true, CreatedAt: ago(90 * 24 * time.Hour)},
		{Name: "claude-9", Kind: "claude", Session: "w9-sess", Status: "idle", Duty: "on", IsAgent: true, CreatedAt: ago(0)},
		{Name: "claude-9", Kind: "claude", Session: "s-unmarked", Status: "idle", IsAgent: true, CreatedAt: ago(0)},
	}
	at := func(d time.Duration) time.Time { return now.Add(-d) }
	ext := []*External{
		{ID: "claude-7", Kind: "claude", Session: "s-work", Status: "idle", Cwd: "/elsewhere", Started: at(time.Minute), Updated: at(time.Minute)},
		{ID: "claude-8@mbp", Kind: "claude", Session: "s-work", Machine: "mbp", Status: "idle", Cwd: onNode, Started: at(5 * time.Hour), Updated: at(5 * time.Hour)},
		{ID: "agy-9", Kind: "agy", Session: "s-wait", Status: "waiting", Live: true, Started: at(30 * time.Minute), Updated: at(30 * time.Minute)},
		{ID: "cx-" + cx2, Kind: "codex", Session: cx2, Title: "近期线程", Status: "working", Started: at(6 * time.Hour), Updated: at(6 * time.Hour)},
		// Calico's own, live, unfiltered: it neither lists s-ended nor keeps it running once archived.
		{ID: "claude-c", Kind: "claude", Session: "s-ended", Title: "[calico] 1 new event", Status: "working", Live: true, Started: at(0), Updated: at(0)},
	}
	hist := []*External{ // the Codex App's index: the sidebar's own thread again, and an older one
		{ID: "cx-" + cx2, Kind: "codex", Session: cx2, Title: "近期线程", Started: at(6 * time.Hour), Updated: at(6 * time.Hour)},
		{ID: "cx-" + cx3, Kind: "codex", Session: cx3, Title: "上个月的线程", Cwd: "/srv/old", Started: at(30 * 24 * time.Hour), Updated: at(30 * 24 * time.Hour)},
		// Calico's, as the sidebar tells them, taken in unfiltered: a conversation born in a pane stays its history's alone.
		{ID: "cl-born", Kind: "claude", Session: "s-born", Cwd: "/born", Started: at(time.Minute), Updated: at(time.Minute)},
		{ID: "cl-calico", Kind: "claude", Session: "s-calico", Title: "[calico] 1 new event", Started: at(time.Minute), Updated: at(time.Minute)},
	}
	ended := []*Ended{
		{Kind: "claude", Session: "s-idle", Cwd: "/old/cwd", Ended: at(10 * time.Hour)},
		{Kind: "claude", Session: "s-ended", Name: "notes", Cwd: "/srv/notes", Ended: at(48 * time.Hour)},
		{Kind: "claude", Session: "made", Name: "old-worker", CreatedBy: "calico", Ended: now},
		{Kind: "claude", Session: "s-born", Name: "claude-9", CalicoBorn: true, Ended: at(91 * 24 * time.Hour)},
		{Kind: "claude", Session: "s-born-made", Name: "claude-9", CalicoBorn: true, CreatedBy: "calico", Ended: now},
		{Kind: "claude", Session: "s-unborn", Name: "claude-9", Ended: now},
	}
	rows := func(cands []projectCandidate) []string {
		var got []string
		for _, c := range cands {
			got = append(got, strings.Join([]string{c.Kind, c.Session, c.Machine, c.Status, c.Cwd}, "|"))
			if c.ID != "" {
				t.Errorf("%s got session ID %s", c.Session, c.ID)
			}
		}
		return got
	}
	cands := hub.srv.collectProjectCandidates(panes, ext, hist, ended, nil)
	got := rows(cands)
	want := []string{
		"claude|s-work||work|" + deep,
		"agy|s-wait||work|",
		"claude|s-done||done|",
		"claude|s-idle||read|/old/cwd",
		"codex|" + cx1 + "|mbp|confirm|" + onNode,
		"claude|s-work|mbp|read|" + onNode,
		"codex|" + cx2 + "||work|",
		"claude|s-ended||read|/srv/notes",
		"codex|" + cx3 + "||read|/srv/old",
		"claude|s-err||error|",
		"claude|s-mine||read|",
		"claude|s-born||read|",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("project candidates:\n%q\nwant\n%q", got, want)
	}
	if !cands[0].Updated.Equal(at(time.Minute)) || cands[6].Title != "近期线程" || cands[8].Title != "上个月的线程" {
		t.Fatalf("latest activity and titles: %+v", cands)
	}

	// Archived in its app here, a session is gone from every source, an
	// unarchived copy or a stale list's row included, unless it runs: in a
	// pane (s-work, s-idle) or live elsewhere (s-wait), Calico's own run never
	// (s-ended). Other machines' stay.
	archived := map[[3]string]bool{}
	for _, k := range [][2]string{{"claude", "s-work"}, {"claude", "s-idle"}, {"agy", "s-wait"}, {"codex", cx1}, {"codex", cx2}, {"codex", cx3}, {"claude", "s-ended"}} {
		archived[[3]string{k[0], "", k[1]}] = true
	}
	gone := []string{"codex|" + cx2 + "||work|", "claude|s-ended||read|/srv/notes", "codex|" + cx3 + "||read|/srv/old"}
	want = slices.DeleteFunc(want, func(r string) bool { return slices.Contains(gone, r) })
	if got := rows(hub.srv.collectProjectCandidates(panes, ext, hist, ended, archived)); !slices.Equal(got, want) {
		t.Fatalf("with archived:\n%q\nwant\n%q", got, want)
	}
	b, _ := json.Marshal(cands[0])
	if s := string(b); !strings.Contains(s, `"updated":"`) || !strings.Contains(s, `"status":"work"`) || strings.Contains(s, `"id"`) {
		t.Fatalf("json: %s", s)
	}
}

// historyServer reads every app index projectHistory does from a fresh home
// only, Claude's desktop app and the Cursor IDE as with Full Disk Access.
func historyServer(t *testing.T) (*Server, string) {
	t.Helper()
	setupTCCGuardTest(t)
	forgetCursorCaches()
	t.Cleanup(forgetCursorCaches)
	desktopGOOS = "darwin"
	macOSFDAProbeFn = func(string) bool { return true }
	home := t.TempDir()
	for k, v := range map[string]string{"CODEX_HOME": home, "CLAUDE_CONFIG_DIR": filepath.Join(home, ".claude"), "CALICO_CLAUDE_DESKTOP": "",
		"CALICO_CURSOR_IDE": "", "CURSOR_CONFIG_DIR": "", "CURSOR_DATA_DIR": "", "XDG_CONFIG_HOME": ""} {
		t.Setenv(k, v)
	}
	return &Server{home: home}, home
}

// The Codex App's index reaches past the sidebar's newest 20 of the week, from
// its metadata alone; non-App threads stay out, archived ones are named as
// such, and the sidebar keeps its own limit. Claude Code's own Codex steps
// stay out by originator alone, named, renamed or not, and take none of the
// sidebar's 20; a thread with no originator stays.
func TestCodexAppHistoryReachesPastSidebar(t *testing.T) {
	s, home := historyServer(t)
	db, err := sql.Open("sqlite", filepath.Join(home, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE threads(id TEXT, name TEXT, title TEXT, first_user_message TEXT, cwd TEXT, rollout_path TEXT,
		created_at INTEGER, created_at_ms INTEGER, updated_at INTEGER, updated_at_ms INTEGER, originator TEXT, archived INTEGER, source TEXT)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	add := func(id, name string, at time.Time, archived int, source string, originator any) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO threads VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, name, "", "thread "+id, "/w/"+id,
			filepath.Join(home, "missing-"+id+".jsonl"), at.Unix(), at.UnixMilli(), at.Unix(), at.UnixMilli(), originator, archived, source); err != nil {
			t.Fatal(err)
		}
	}
	var want []string
	for i := 0; i < desktopMax+2; i++ {
		id := fmt.Sprintf("recent-%02d", i)
		var originator any = "codex-tui"
		if i == 0 {
			originator = nil
		}
		add(id, "", now.Add(-time.Duration(i+1)*time.Minute), 0, "vscode", originator)
		want = append(want, id)
	}
	old := now.Add(-30 * 24 * time.Hour)
	add("old", "", old, 0, "vscode", "")
	want = append(want, "old")
	add("archived", "", now, 1, "vscode", "")
	add("cli", "", now, 0, "cli", "")
	for i, name := range []string{"Codex Companion Task: review the diff", "", "改过名的评审"} {
		add(fmt.Sprintf("claude-code-%d", i), name, now, 0, "vscode", claudeCodeOriginator)
	}

	if rows := s.codexAppRows(); len(rows) != desktopMax || rows[0].session != "recent-00" {
		t.Fatalf("sidebar rows: %d, want %d from recent-00 (Claude Code's steps left out before the limit)", len(rows), desktopMax)
	}
	hist, archived := s.projectHistory()
	var got []string
	for _, e := range hist {
		got = append(got, e.Session)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("history:\n%q\nwant\n%q", got, want)
	}
	if len(archived) != 1 || !archived[[3]string{"codex", "", "archived"}] {
		t.Fatalf("archived: %v", archived)
	}
	if e := hist[len(hist)-1]; e.Kind != "codex" || e.Machine != "" || e.Cwd != "/w/old" || e.Updated.UnixMilli() != old.UnixMilli() ||
		!strings.Contains(e.Title, "old") || e.Live || e.Status != "" {
		t.Fatalf("old thread: %+v", e)
	}
}

// Claude's and Antigravity's desktop apps, the Antigravity CLI and the Cursor
// IDE reach past their sidebars' newest 20 of the week too, each sidebar
// keeping its limits. Claude's and Antigravity's are listed only with a
// non-empty transcript to read, wherever Claude filed it; what an app archived
// is named as such, never listed; an Antigravity conversation a Calico
// worker's brief opens stays out. An old Cursor one reads by its id, an
// archived one does not.
func TestProjectHistoryReachesPastSidebars(t *testing.T) {
	s, home := historyServer(t)
	now := time.Now()
	month := now.Add(-30 * 24 * time.Hour)
	write := func(path, body string, at time.Time) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if body != "" {
			body += "\n"
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}

	// Claude: desktopMax+1 of the week and one of last month, each with its
	// transcript (the old one filed under another directory than its cwd's);
	// one archived; one with no transcript, one with an empty one; and a CLI
	// session no app indexes.
	claude := func(id string, at time.Time, archived bool, dir, body string) {
		b, _ := json.Marshal(map[string]any{"sessionId": "local_" + id, "cliSessionId": id, "cwd": "/w/" + id, "title": id,
			"isArchived": archived, "createdAt": at.UnixMilli(), "lastActivityAt": at.UnixMilli()})
		write(filepath.Join(home, "Library", "Application Support", "Claude", "claude-code-sessions", "org", "proj", "local_"+id+".json"), string(b), at)
		if dir != "" {
			write(filepath.Join(home, ".claude", "projects", dir, id+".jsonl"), body, at)
		}
	}
	var want []string
	for i := range desktopMax + 1 {
		id := fmt.Sprintf("cl-%02d", i)
		claude(id, now.Add(-time.Duration(i+1)*time.Minute), false, "-w-"+id, `{"type":"user"}`)
		want = append(want, "claude|"+id)
	}
	claude("cl-old", month, false, "-moved-elsewhere", `{"type":"user"}`)
	claude("cl-archived", now, true, "-w-cl-archived", `{"type":"user"}`)
	claude("cl-missing", now.Add(-2*time.Hour), false, "", "")
	claude("cl-empty", now.Add(-3*time.Hour), false, "-w-cl-empty", "")
	write(filepath.Join(home, ".claude", "projects", "-w", "cli-only.jsonl"), `{"type":"user"}`, now)
	want = append(want, "claude|cl-old")

	// Antigravity: the app's conversations of last month, one logged only in
	// full, one with no log, one with an empty log; the CLI's of last month,
	// and a worker's.
	const agyOld, cliOld, cliWorker = "a0000000-0000-0000-0000-000000000001", "a0000000-0000-0000-0000-000000000002", "a0000000-0000-0000-0000-000000000003"
	const agyNoFile, agyEmpty = "a0000000-0000-0000-0000-000000000004", "a0000000-0000-0000-0000-000000000005"
	agyRoot := filepath.Join(home, ".gemini", "antigravity")
	initAgySummaryDB(t, agyRoot, []struct {
		id, title, uri, status string
		notIdle                int
	}{
		{agyOld, "上个月的对话", "file:///w/agy", "CASCADE_RUN_STATUS_IDLE", 0},
		{agyNoFile, "没有记录", "file:///w/agy", "CASCADE_RUN_STATUS_IDLE", 0},
		{agyEmpty, "空记录", "file:///w/agy", "CASCADE_RUN_STATUS_IDLE", 0},
	})
	write(filepath.Join(agyRoot, "brain", agyOld, ".system_generated", "logs", "transcript_full.jsonl"), `{"type":"USER_INPUT","content":"上个月"}`, month)
	db, err := sql.Open("sqlite", filepath.Join(agyRoot, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE conversation_summaries SET last_modified_time = ?`, month.UTC().Format("2006-01-02 15:04:05")); err != nil {
		t.Fatal(err)
	}
	brain := filepath.Join(home, ".gemini", "antigravity-cli", "brain")
	write(filepath.Join(brain, cliOld, ".system_generated", "logs", "transcript.jsonl"), `{"type":"USER_INPUT","content":"上个月的问题"}`, month)
	write(filepath.Join(brain, cliWorker, ".system_generated", "logs", "transcript.jsonl"),
		`{"type":"USER_INPUT","content":"Fix it\n\n`+workerBriefFooterHeading+` for worker \"w1\""}`, month)
	write(filepath.Join(brain, agyEmpty, ".system_generated", "logs", "transcript.jsonl"), "", month)
	want = append(want, "agy|"+agyOld, "agy|"+cliOld)

	// The Cursor IDE: a transcript of last month, and an archived one.
	const cuOld, cuArchived = "c0000000-0000-4000-8000-000000000001", "c0000000-0000-4000-8000-000000000002"
	for _, id := range []string{cuOld, cuArchived} {
		write(filepath.Join(home, ".cursor", "projects", "w", "agent-transcripts", id, id+".jsonl"),
			`{"role":"user","message":{"content":[{"type":"text","text":"question"}]}}`, month)
	}
	writeTestCursorIDEStorage(t, filepath.Join(home, "Library", "Application Support", "Cursor", "User"), nil, []struct {
		id, wsID, title      string
		created, updated     int64
		archived, sub, draft bool
	}{
		{id: cuOld, title: "上个月的 Cursor", created: month.UnixMilli(), updated: month.UnixMilli()},
		{id: cuArchived, title: "归档的 Cursor", created: month.UnixMilli(), updated: month.UnixMilli(), archived: true},
	})
	want = append(want, "cursor|"+cuOld)

	transcript := filepath.Join(home, ".claude", "projects", "-w-cl-00", "cl-00.jsonl")
	if rows, _ := s.desktopRows(); len(rows) != desktopMax || rows[0].session != "cl-00" || rows[0].path != transcript {
		t.Fatalf("sidebar rows: %d, want the week's newest %d Claude sessions from cl-00, with its transcript: %+v", len(rows), desktopMax, rows)
	}
	hist, archived := s.projectHistory()
	var got []string
	for _, e := range hist {
		got = append(got, e.Kind+"|"+e.Session)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("history:\n%q\nwant\n%q", got, want)
	}
	if len(archived) != 2 || !archived[[3]string{"claude", "", "cl-archived"}] || !archived[[3]string{"cursor", "", cuArchived}] {
		t.Fatalf("archived: %v", archived)
	}

	// Listed nowhere on the sidebar (an empty list, so nothing is discovered).
	externalCache.Lock()
	externalCache.snapshot.Store(&externalSnapshot{at: time.Now(), list: []*External{}})
	externalCache.Unlock()
	t.Cleanup(forgetExternalSessions)
	msgs, _, _, err := s.transcriptPage("cursor", cuOld, "", 0, 0, earlierPage, false)
	if err != nil || !slices.ContainsFunc(msgs, func(m *Message) bool { return strings.Contains(m.Text, "question") }) {
		t.Fatalf("old Cursor transcript: err=%v %+v", err, msgs)
	}
	if _, _, _, err := s.transcriptPage("cursor", cuArchived, "", 0, 0, earlierPage, false); err == nil {
		t.Fatal("archived Cursor transcript read")
	}
}

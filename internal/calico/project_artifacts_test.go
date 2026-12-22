package calico

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// artifactHome is the hub's home in these tests, h.dir being a temporary
// directory whose files no reply delivers.
const artifactHome = "/Users/test-home"

// artifactSessions writes Claude transcripts under h and files them, as
// recorded project activity, the way a project page then finds them.
type artifactSessions struct {
	t   *testing.T
	h   *testAPIHub
	cfg string
}

func newArtifactSessions(t *testing.T, h *testAPIHub) artifactSessions {
	h.srv.home = artifactHome
	cfg := filepath.Join(h.dir, "claude-cfg")
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	return artifactSessions{t, h, cfg}
}

func artifactMinute(m int) time.Time { return time.Date(2026, 12, 1, 8, m, 0, 0, time.UTC) }

func artifactSID(name string) string { return fmt.Sprintf("00000000-0000-4000-8000-%012x", name) }

// turn appends a turn to session name at minute m: a request, then an
// assistant message of each content.
func (a artifactSessions) turn(name string, m int, contents ...any) {
	a.t.Helper()
	log := filepath.Join(a.cfg, "projects", "-p", artifactSID(name)+".jsonl")
	if err := os.MkdirAll(filepath.Dir(log), 0o755); err != nil {
		a.t.Fatal(err)
	}
	f, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		a.t.Fatal(err)
	}
	ts := artifactMinute(m).Format(time.RFC3339)
	fmt.Fprintf(f, `{"type":"user","timestamp":%q,"message":{"content":"做"}}`+"\n", ts)
	for i, c := range contents {
		line, _ := json.Marshal(map[string]any{"type": "assistant", "timestamp": ts,
			"message": map[string]any{"id": fmt.Sprintf("m%d-%d", m, i), "content": c}})
		fmt.Fprintf(f, "%s\n", line)
	}
	if err := f.Close(); err != nil {
		a.t.Fatal(err)
	}
}

// say appends a turn to session name at minute m whose replies are texts.
func (a artifactSessions) say(name string, m int, texts ...string) {
	a.t.Helper()
	var contents []any
	for _, s := range texts {
		contents = append(contents, []map[string]string{{"type": "text", "text": s}})
	}
	a.turn(name, m, contents...)
}

// file files session name on machine under project ("" unclassified), updated at minute m.
func (a artifactSessions) file(name, machine, project string, m int) SessionRef {
	a.t.Helper()
	ref := SessionRef{Kind: "claude", Session: artifactSID(name), Machine: machine, Title: "会话 " + name}
	db := a.h.srv.sup.db
	if err := saveSessionProjectOverride(db, ref, &project); err != nil {
		a.t.Fatal(err)
	}
	row := projectSessionRow{SessionRef: ref, Updated: artifactMinute(m).Format(time.RFC3339), Project: project, Manual: true}
	if err := saveProjectActivity(db, time.Now().UnixNano(), []projectSessionRow{row}); err != nil {
		a.t.Fatal(err)
	}
	return ref
}

// lists runs one request on project's artifacts and returns them and the
// removed ones on 200; any other status must carry an error.
func (a artifactSessions) lists(method, project string, body any, want int) (shown, removed []projectArtifact) {
	a.t.Helper()
	resp, raw := a.h.doOwner(method, "/api/super/projects/"+project+"/artifacts", body)
	var v struct {
		Artifacts []projectArtifact `json:"artifacts"`
		Removed   []projectArtifact `json:"removed"`
		Error     string            `json:"error"`
	}
	_ = json.Unmarshal(raw, &v)
	if resp.StatusCode != want || (want == http.StatusOK) == (v.Error != "") || want == http.StatusOK && (v.Artifacts == nil || v.Removed == nil) {
		a.t.Fatalf("%s %s %v = %d %s, want %d", method, project, body, resp.StatusCode, raw, want)
	}
	return v.Artifacts, v.Removed
}

// call is lists without the removed ones.
func (a artifactSessions) call(method, project string, body any, want int) []projectArtifact {
	a.t.Helper()
	shown, _ := a.lists(method, project, body, want)
	return shown
}

// artifactID is the id of the artifact titled title in list.
func artifactID(t *testing.T, list []projectArtifact, title string) string {
	t.Helper()
	for _, x := range list {
		if x.Title == title {
			return x.ID
		}
	}
	t.Fatalf("no %q in %s", title, showArtifacts(list))
	return ""
}

func (a artifactSessions) get(project string) []projectArtifact {
	a.t.Helper()
	return a.call(http.MethodGet, project, nil, http.StatusOK)
}

// show writes artifacts as "title path@machine <session name> pinned", newest first.
func showArtifacts(list []projectArtifact) string {
	var out []string
	for _, a := range list {
		s := a.Title + " " + a.Path + a.URL
		if a.Machine != "" {
			s += "@" + a.Machine
		}
		if a.Source != nil {
			s += " <" + strings.TrimPrefix(a.Source.Title, "会话 ") + ">"
		}
		if a.Pinned {
			s += " pinned"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// Deliveries follow their session's current project, one per machine and
// path (~/ and home spelled alike), and stay once captured, offline sessions'
// too. Unchanged sessions are not read again. Files and URLs added by hand,
// pins and removals belong to one project, survive restarts and rescans, and
// a removed artifact comes back only when added again.
func TestProjectArtifacts(t *testing.T) {
	h := newTestAPIHub(t, "artifacts")
	a := newArtifactSessions(t, h)
	h.srv.herdr.remote["mac"] = &Machine{ID: "mac", Home: "/Users/m"} // known, offline
	db := h.srv.sup.db
	pa, err := createHubProject(db, hubProjectRequest{Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	pb, err := createHubProject(db, hubProjectRequest{Name: "B"})
	if err != nil {
		t.Fatal(err)
	}
	A, B := pa.ID, pb.ID

	a.say("1", 1, "[报告](<~/out/a.md>)", "[x.csv](</srv/data/x.csv>)", "[相对路径不算](<out/rel.md>)")
	a.file("1", "", A, 1)
	a.say("2", 2, "[报告 v2](<"+artifactHome+"/out/./a.md>)")
	a.file("2", "", A, 2)
	a.say("3", 3, "[B 的报告](<~/out/a.md>)")
	a.file("3", "", B, 3)
	ghost := a.file("g", "mac", A, 9)
	if _, err := saveSessionDeliveries(db, [3]string{"claude", "mac", ghost.Session},
		sessionDeliveries{list: []projectDelivery{{Path: "~/out/a.md", Title: "远端", At: artifactMinute(0).UnixMilli()}}}); err != nil {
		t.Fatal(err)
	}

	listA := a.get(A)
	if got, want := showArtifacts(listA), "报告 v2 ~/out/a.md <2>, x.csv /srv/data/x.csv <1>, 远端 ~/out/a.md@mac <g>"; got != want {
		t.Fatalf("A = %s\nwant %s", got, want)
	}
	if s := listA[0].Source; *s != (projectArtifactSource{Kind: "claude", Session: artifactSID("2"), Title: "会话 2"}) ||
		listA[0].At != "2026-12-01T08:02:00Z" || listA[2].Source.Machine != "mac" {
		t.Fatalf("A = %+v", listA)
	}
	listB := a.get(B)
	if got := showArtifacts(listB); got != "B 的报告 ~/out/a.md <3>" || listB[0].ID == listA[0].ID {
		t.Fatalf("B = %s (id %s, A's %s)", got, listB[0].ID, listA[0].ID)
	}
	// Unchanged sessions are not read again: what 1 says now waits for its next update.
	a.say("1", 1, "[后来](<~/out/later.md>)")
	if again := a.get(A); !reflect.DeepEqual(again, listA) {
		t.Fatalf("A again = %s; want the same, nothing read again", showArtifacts(again))
	}

	// By hand: files on this machine or a known one, under ~/ when in its home; one URL once.
	post := func(project string, body any) []projectArtifact {
		t.Helper()
		return a.call(http.MethodPost, project, body, http.StatusOK)
	}
	post(A, map[string]string{"path": " " + artifactHome + "/notes/n.md "})
	post(A, map[string]string{"path": "/Users/m/out/a.md", "machine": "mac", "title": "远端改名"})
	post(A, map[string]string{"url": " https://x.dev/a "})
	listA = post(A, map[string]string{"url": "https://x.dev/a", "title": "文档"})
	if got := showArtifacts(listA); !strings.HasSuffix(got, "报告 v2 ~/out/a.md <2>, x.csv /srv/data/x.csv <1>") ||
		!strings.Contains(got, "文档 https://x.dev/a") || !strings.Contains(got, "n.md ~/notes/n.md") ||
		!strings.Contains(got, "远端改名 ~/out/a.md@mac <g>") || len(listA) != 5 {
		t.Fatalf("A after adding = %s", got)
	}
	for _, bad := range []any{
		map[string]string{"path": "out/a.md"},
		map[string]string{"path": "~"},
		map[string]string{"path": "//intranet.example.com/app/report.pdf"},
		map[string]string{"path": "/x\x01"},
		map[string]string{"path": "/x", "machine": "nope"},
		map[string]string{"path": "/x", "url": "https://x.dev"},
		map[string]string{"title": "x"},
		map[string]string{"url": "ftp://x.dev"},
		map[string]string{"url": "https://x.dev", "title": strings.Repeat("长", 101)},
		map[string]string{"url": "https://x.dev", "title": "a\u202eb"},
		map[string]any{"pinned": true},
		map[string]any{"restore": true},
		map[string]any{"id": listA[0].ID},
		map[string]any{"id": listA[0].ID, "pinned": false, "remove": true},
		map[string]any{"id": listA[0].ID, "restore": true, "remove": true},
		map[string]any{"id": listA[0].ID, "restore": true, "pinned": true},
	} {
		a.call(http.MethodPost, A, bad, http.StatusBadRequest)
	}

	// Pins and removals name an artifact of this project only.
	id := func(list []projectArtifact, title string) string { t.Helper(); return artifactID(t, list, title) }
	report := id(listA, "报告 v2")
	a.call(http.MethodPost, A, map[string]any{"id": listB[0].ID, "pinned": true}, http.StatusNotFound)
	a.call(http.MethodPost, B, map[string]any{"id": report, "remove": true}, http.StatusNotFound)
	a.call(http.MethodPost, "nope", map[string]any{"id": report, "remove": true}, http.StatusNotFound)
	a.call(http.MethodGet, "nope", nil, http.StatusNotFound)
	post(A, map[string]any{"id": report, "pinned": true})
	listA = post(A, map[string]any{"id": id(listA, "n.md"), "pinned": true})
	if got := showArtifacts(listA); !strings.Contains(got, "报告 v2 ~/out/a.md <2> pinned, x.csv") || !strings.Contains(got, "n.md ~/notes/n.md pinned") {
		t.Fatalf("pinned, time kept: %s", got)
	}
	post(A, map[string]any{"id": id(listA, "n.md"), "pinned": false})

	// Removed: gone from A only, and stays gone when delivered again, until added again.
	listA = post(A, map[string]any{"id": report, "remove": true})
	if strings.Contains(showArtifacts(listA), "~/out/a.md <2>") || showArtifacts(a.get(B)) != "B 的报告 ~/out/a.md <3>" {
		t.Fatalf("after removing: A %s", showArtifacts(listA))
	}
	a.say("2", 5, "[再交付](<~/out/a.md>)")
	a.file("2", "", A, 5)
	if listA = a.get(A); strings.Contains(showArtifacts(listA), "~/out/a.md <2>") {
		t.Fatalf("delivered again after removal: %s", showArtifacts(listA))
	}
	listA = post(A, map[string]string{"path": "~/out/a.md"})
	if x := listA[0]; x.Title != "再交付" || x.Path != "~/out/a.md" || x.Pinned || x.Source == nil || x.Source.Title != "会话 2" || x.ID != report {
		t.Fatalf("added again = %+v", x)
	}

	// Moving a session takes its deliveries along; unclassified shows them nowhere.
	a.file("1", "", B, 6)
	if got, gotB := showArtifacts(a.get(A)), showArtifacts(a.get(B)); strings.Contains(got, "x.csv") || !strings.Contains(gotB, "x.csv /srv/data/x.csv <1>") {
		t.Fatalf("after moving 1 to B: A %s; B %s", got, gotB)
	}
	a.file("1", "", "", 7)
	if got, gotB := showArtifacts(a.get(A)), showArtifacts(a.get(B)); strings.Contains(got+gotB, "x.csv") {
		t.Fatalf("after unfiling 1: A %s; B %s", got, gotB)
	}

	// Everything is in the Hub's SQLite: the same after a restart.
	listA, listB = a.get(A), a.get(B)
	reopen := func() {
		t.Helper()
		h.srv.sup.db.Close()
		if h.srv.sup.db, err = openDB(filepath.Join(h.dir, "herd.db")); err != nil {
			t.Fatal(err)
		}
	}
	reopen()
	if again, againB := a.get(A), a.get(B); !reflect.DeepEqual(again, listA) || !reflect.DeepEqual(againB, listB) {
		t.Fatalf("after restart A %s\nwas %s\nB %s", showArtifacts(again), showArtifacts(listA), showArtifacts(againB))
	}

	// A database from before artifacts gains their tables and reads them afresh.
	a.say("2", 8, "[重启后](<~/out/late.md>)")
	if _, err := h.srv.sup.db.Exec(`DROP TABLE project_artifacts; DROP TABLE project_session_deliveries`); err != nil {
		t.Fatal(err)
	}
	reopen()
	if got := showArtifacts(a.get(A)); got != "重启后 ~/out/late.md <2>, 再交付 ~/out/a.md <2>" {
		t.Fatalf("after migrating A = %s", got)
	}
}

// Removed artifacts are listed apart, unpinned, with their title, time and
// source, and restored as they were, pin included: a delivery still follows its
// session, one added by hand stays. Rows removed before restores existed list
// and restore too (unpinned), a delivery only while a session of the project
// delivers it. Restoring names a removed artifact of this project only, and a
// bad request changes nothing.
func TestProjectArtifactsRestore(t *testing.T) {
	h := newTestAPIHub(t, "artifacts-restore")
	a := newArtifactSessions(t, h)
	db := h.srv.sup.db
	pa, err := createHubProject(db, hubProjectRequest{Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	pb, err := createHubProject(db, hubProjectRequest{Name: "B"})
	if err != nil {
		t.Fatal(err)
	}
	A, B := pa.ID, pb.ID
	a.say("0", 1, "[旧交付](<~/out/old.md>)")
	a.file("0", "", A, 1)
	a.say("1", 2, "[报告](<~/out/a.md>)")
	a.file("1", "", A, 2)
	a.say("2", 3, "[B 的](<~/out/b.md>)")
	a.file("2", "", B, 3)
	// As the version before restores left them: a delivery's row bare, and one
	// added by hand with its title and time but manual cleared; pins dropped.
	// ~/out/b.md only B's session delivers: A must not show it.
	if _, err := db.Exec(`INSERT INTO project_artifacts (project, machine, path, url, title, at, manual, pinned, removed) VALUES
		(?1, '', '~/out/old.md', '', '', 0, 0, 0, 1), (?1, '', '~/out/b.md', '', '', 0, 0, 0, 1),
		(?1, '', '', 'https://x.dev/old', '旧文档', ?2, 0, 0, 1)`, A, artifactMinute(0).UnixMilli()); err != nil {
		t.Fatal(err)
	}

	post := func(project string, body any) ([]projectArtifact, []projectArtifact) {
		t.Helper()
		return a.lists(http.MethodPost, project, body, http.StatusOK)
	}
	shown, removed := a.lists(http.MethodGet, A, nil, http.StatusOK)
	if got, gotR := showArtifacts(shown), showArtifacts(removed); got != "报告 ~/out/a.md <1>" || gotR != "旧交付 ~/out/old.md <0>, 旧文档 https://x.dev/old" ||
		removed[0].At != "2026-12-01T08:01:00Z" || removed[1].At != "2026-12-01T08:00:00Z" || removed[1].Source != nil {
		t.Fatalf("old removals: A %s; removed %s", got, gotR)
	}

	shown, _ = post(A, map[string]string{"url": "https://x.dev/doc", "title": "文档"})
	report, doc := artifactID(t, shown, "报告"), artifactID(t, shown, "文档")
	post(A, map[string]any{"id": report, "pinned": true})
	post(A, map[string]any{"id": doc, "pinned": true})
	post(A, map[string]any{"id": report, "remove": true})
	shown, removed = post(A, map[string]any{"id": doc, "remove": true})
	if got, gotR := showArtifacts(shown), showArtifacts(removed); got != "" ||
		gotR != "文档 https://x.dev/doc, 报告 ~/out/a.md <1>, 旧交付 ~/out/old.md <0>, 旧文档 https://x.dev/old" || removed[1].ID != report {
		t.Fatalf("after removing: A %s; removed %s", got, gotR)
	}
	// Delivered again while removed: still removed, at its latest delivery.
	a.say("1", 4, "[报告 v2](<~/out/a.md>)")
	a.file("1", "", A, 4)
	if _, removed = a.lists(http.MethodGet, A, nil, http.StatusOK); removed[1].Title != "报告 v2" || removed[1].At != "2026-12-01T08:04:00Z" {
		t.Fatalf("delivered again: removed %s", showArtifacts(removed))
	}

	_, removedB := post(B, map[string]any{"id": artifactID(t, a.get(B), "B 的"), "remove": true})
	beforeA, beforeR := a.lists(http.MethodGet, A, nil, http.StatusOK)
	beforeB := a.get(B)
	for _, bad := range []struct {
		project string
		body    map[string]any
		want    int
	}{
		{A, map[string]any{"id": removedB[0].ID, "restore": true}, http.StatusNotFound}, // B's
		{B, map[string]any{"id": report, "restore": true}, http.StatusNotFound},
		{"nope", map[string]any{"id": report, "restore": true}, http.StatusNotFound},
		{A, map[string]any{"id": report, "pinned": true}, http.StatusNotFound}, // removed: restore it first
		{A, map[string]any{"id": report, "remove": true}, http.StatusNotFound},
		{A, map[string]any{"id": report, "restore": true, "pinned": true}, http.StatusBadRequest},
		{A, map[string]any{"id": report, "restore": true, "remove": true}, http.StatusBadRequest},
	} {
		a.call(http.MethodPost, bad.project, bad.body, bad.want)
	}
	if afterA, afterR := a.lists(http.MethodGet, A, nil, http.StatusOK); !reflect.DeepEqual(afterA, beforeA) || !reflect.DeepEqual(afterR, beforeR) ||
		!reflect.DeepEqual(a.get(B), beforeB) {
		t.Fatalf("bad requests changed A %s; removed %s", showArtifacts(afterA), showArtifacts(afterR))
	}
	shown, _ = post(A, map[string]string{"url": "https://x.dev/keep"}) // shown: restoring it is not found
	a.call(http.MethodPost, A, map[string]any{"id": artifactID(t, shown, "https://x.dev/keep"), "restore": true}, http.StatusNotFound)
	post(A, map[string]any{"id": artifactID(t, shown, "https://x.dev/keep"), "remove": true})

	post(A, map[string]any{"id": report, "restore": true})
	post(A, map[string]any{"id": doc, "restore": true})
	post(A, map[string]any{"id": artifactID(t, beforeR, "旧交付"), "restore": true})
	shown, removed = post(A, map[string]any{"id": artifactID(t, beforeR, "旧文档"), "restore": true})
	if got, gotR := showArtifacts(shown), showArtifacts(removed); got != "文档 https://x.dev/doc pinned, 报告 v2 ~/out/a.md <1> pinned, 旧交付 ~/out/old.md <0>, 旧文档 https://x.dev/old" ||
		gotR != "https://x.dev/keep https://x.dev/keep" || shown[1].ID != report || shown[1].At != "2026-12-01T08:04:00Z" || shown[3].At != "2026-12-01T08:00:00Z" {
		t.Fatalf("restored: A %s; removed %s", got, gotR)
	}

	// Restored deliveries still follow their sessions; what was added by hand stays.
	a.file("0", "", B, 5)
	a.file("1", "", B, 5)
	if got, gotB := showArtifacts(a.get(A)), showArtifacts(a.get(B)); got != "文档 https://x.dev/doc pinned, 旧文档 https://x.dev/old" ||
		!strings.Contains(gotB, "报告 v2 ~/out/a.md <1>") || !strings.Contains(gotB, "旧交付 ~/out/old.md <0>") {
		t.Fatalf("after moving 0 and 1 to B: A %s; B %s", got, gotB)
	}
}

// A GET reads only the project's newest sessions, by when they talked; an
// older one is read once it talks again, not when only its app's time moves.
func TestProjectArtifactsReadNewest(t *testing.T) {
	h := newTestAPIHub(t, "artifacts-newest")
	a := newArtifactSessions(t, h)
	p, err := createHubProject(h.srv.sup.db, hubProjectRequest{Name: "P"})
	if err != nil {
		t.Fatal(err)
	}
	n := projectArtifactSessions + 2
	for i := range n {
		name := fmt.Sprint(i)
		a.say(name, i, fmt.Sprintf("[f%d](<~/f%d.md>)", i, i))
		a.file(name, "", p.ID, i)
	}
	if list := a.get(p.ID); len(list) != projectArtifactSessions || list[len(list)-1].Path != "~/f2.md" {
		t.Fatalf("first GET: %s", showArtifacts(list))
	}
	a.say("5", 5, "[g5](<~/g5.md>)") // 5 talked no later: not read again
	a.file("1", "", p.ID, n)         // 1's app time alone moved: not read
	if list := a.get(p.ID); len(list) != projectArtifactSessions || strings.Contains(showArtifacts(list), "~/f1.md") {
		t.Fatalf("after 1's app time moved: %s", showArtifacts(list))
	}
	a.say("0", n, "继续")
	if list := a.get(p.ID); len(list) != projectArtifactSessions+1 || list[len(list)-1].Path != "~/f0.md" || strings.Contains(showArtifacts(list), "g5") {
		t.Fatalf("after 0 is updated: %s", showArtifacts(list))
	}
}

// A session is read back past its newest page, here all tool calls, to what
// it delivered before them.
func TestProjectArtifactsReadBack(t *testing.T) {
	h := newTestAPIHub(t, "artifacts-back")
	a := newArtifactSessions(t, h)
	p, err := createHubProject(h.srv.sup.db, hubProjectRequest{Name: "P"})
	if err != nil {
		t.Fatal(err)
	}
	a.say("long", 1, "交互稿完成：[Home](<~/design/Home.html>)")
	a.say("long", 2, "实测截图 [首页](<~/design/shot.png>)")
	var calls []any // 300 tool calls: the newest page and two more hold nothing else
	for i := range 300 {
		calls = append(calls, []map[string]any{{"type": "tool_use", "id": fmt.Sprint("tu", i), "name": "Bash", "input": map[string]string{"command": "ls"}}})
	}
	a.turn("long", 3, calls...)
	a.file("long", "", p.ID, 3)
	if got := showArtifacts(a.get(p.ID)); got != "首页 ~/design/shot.png <long>, Home ~/design/Home.html <long>" {
		t.Fatalf("got %s", got)
	}
}

// Two reads of one session that began from the same stored list both last,
// each file at its latest delivery, whichever saves last; a bad stored row is
// read afresh.
func TestProjectArtifactsSaveMerges(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	k := [3]string{"claude", "", "s"}
	if _, err := saveSessionDeliveries(db, k, sessionDeliveries{updated: "u2", list: []projectDelivery{{Path: "/a.md", Title: "新", At: 2}, {Path: "/b.md", Title: "b", At: 2}}}); err != nil {
		t.Fatal(err)
	}
	got, err := saveSessionDeliveries(db, k, sessionDeliveries{updated: "u1", list: []projectDelivery{{Path: "/a.md", Title: "旧", At: 1}, {Path: "/c.md", Title: "c", At: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	want := []projectDelivery{{Path: "/a.md", Title: "新", At: 2, Prev: 1}, {Path: "/b.md", Title: "b", At: 2}, {Path: "/c.md", Title: "c", At: 1}}
	stored, err := loadSessionDeliveries(db, [][3]string{k})
	if err != nil || !reflect.DeepEqual(got.list, want) || !reflect.DeepEqual(stored[k].list, want) {
		t.Fatalf("saved %+v, stored %+v, %v\nwant %+v", got.list, stored[k].list, err, want)
	}
	if _, err := db.Exec(`UPDATE project_session_deliveries SET deliveries = 'bad'`); err != nil {
		t.Fatal(err)
	}
	if stored, err = loadSessionDeliveries(db, [][3]string{k}); err != nil || !reflect.DeepEqual(stored[k], sessionDeliveries{}) {
		t.Fatalf("bad row = %+v, %v; want it read afresh", stored[k], err)
	}
}

// A page's deliveries are kept cleaned, each file once at its latest time; a
// session still at work is read again next time.
func TestAddSessionDeliveries(t *testing.T) {
	s := &Server{home: "/home/u"}
	r := projectSessionRow{SessionRef: SessionRef{Kind: "claude", Session: "s"}, Updated: "2026-12-01T08:00:00Z", Status: candidateWork}
	at8 := artifactMinute(0).UnixMilli()
	got := s.addSessionDeliveries(r, sessionDeliveries{}, []projectDelivery{
		{Path: "/home/u/a.md", Title: " 两行\n标题 "}, {Path: "rel.md"}, {Path: "/b\x01"}, {Path: "/c.md", Title: "x\u202e", At: 5},
	})
	want := []projectDelivery{{Path: "~/a.md", Title: "两行 标题", At: at8}, {Path: "/c.md", At: 5}}
	if !reflect.DeepEqual(got.list, want) || got.updated != "" {
		t.Fatalf("got %+v", got)
	}
	r.Status = candidateRead
	got = s.addSessionDeliveries(r, got, []projectDelivery{{Path: "~/a.md", Title: "无时间"}, {Path: "/c.md", Title: "新", At: 9}})
	want = []projectDelivery{{Path: "~/a.md", Title: "两行 标题", At: at8}, {Path: "/c.md", Title: "新", At: 9, Prev: 5}}
	if !reflect.DeepEqual(got.list, want) || got.updated != r.Updated {
		t.Fatalf("again %+v", got)
	}
}

// A file a reply only listed again keeps its delivery's time: a stored time
// an earlier read took from that listing goes back once a read sees both
// replies, but a later delivery saved meanwhile stays.
func TestProjectArtifactsListedAgain(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := &Server{home: "/Users/u"}
	r := projectSessionRow{SessionRef: SessionRef{Kind: "claude", Session: "s"}, Updated: "2026-12-01T08:00:00Z", Status: candidateRead}
	k := [3]string{"claude", "", "s"}
	msgs := []*Message{
		{Kind: "assistant", Text: "已生成 [多目录项目](</Users/u/Old.png>)", StartedAt: 1},
		{Kind: "assistant", Text: "已生成 [深色模式](</Users/u/Dark.png>)", StartedAt: 2},
		{Kind: "assistant", Text: "你刚移除的两个产物都还在。\n\n- [深色模式](</Users/u/Dark.png>)\n- [多目录项目](</Users/u/Old.png>)", StartedAt: 3},
	}
	old := sessionDeliveries{updated: "u0", list: []projectDelivery{{Path: "~/Old.png", Title: "多目录项目", At: 3}, {Path: "~/Dark.png", Title: "深色模式", At: 3}}}
	if _, err := saveSessionDeliveries(db, k, old); err != nil {
		t.Fatal(err)
	}
	got := s.addSessionDeliveries(r, old, projectDeliveries(msgs))
	if got.list[0].At != 1 || got.list[1].At != 2 {
		t.Fatalf("read %+v; want the delivery times back", got.list)
	}
	// A newer read saves Dark.png delivered again first.
	if _, err := saveSessionDeliveries(db, k, sessionDeliveries{updated: "u1", list: []projectDelivery{{Path: "~/Dark.png", Title: "深色模式", At: 4}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := saveSessionDeliveries(db, k, got); err != nil {
		t.Fatal(err)
	}
	stored, err := loadSessionDeliveries(db, [][3]string{k})
	// Dark.png's earlier delivery is 2, not 3, the time the old read took from its listing.
	want := []projectDelivery{{Path: "~/Old.png", Title: "多目录项目", At: 1}, {Path: "~/Dark.png", Title: "深色模式", At: 4, Prev: 2}}
	if err != nil || !reflect.DeepEqual(stored[k].list, want) {
		t.Fatalf("stored %+v, %v\nwant %+v", stored[k].list, err, want)
	}
}

package calico

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestProjectReview(t *testing.T) {
	h := newTestAPIHub(t, "project-review")
	a := newArtifactSessions(t, h)
	s := h.srv
	s.home = t.TempDir()
	dir := filepath.Join(s.home, "reports")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	p, err := createHubProject(s.sup.db, hubProjectRequest{Name: "P"})
	if err != nil {
		t.Fatal(err)
	}
	ref := a.file("1", "", p.ID, 1)
	ref.Cwd = dir
	path := filepath.Join(dir, "report.html")
	write := func(m int, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		stamp := artifactMinute(m).Add(-time.Second)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	// Three completions before the first project page view. The second overwrites
	// the first, the third repeats identical bytes.
	for i, text := range []string{"<p>one</p>", "<p>two</p>", "<p>two</p>"} {
		write(i+1, text)
		a.say("1", i+1, "生成 [交付](./report.html)")
		v := AgentView{PaneID: "review", Name: "demo", Kind: "claude", IsAgent: true, Cwd: dir, Session: ref.Session, Status: workerStatusWorking}
		before := &PaneState{Agents: []AgentView{v}}
		v.Status = workerStatusDone
		s.markPaneTransitions(&PaneState{Agents: []AgentView{v}}, before, nil)
		deadline := time.Now().Add(5 * time.Second)
		for len(outputJobs) != 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond * 10)
		}
		var n int
		if err := s.sup.db.QueryRow("SELECT count(*) FROM project_output_versions").Scan(&n); err != nil || n != min(i+1, 2) {
			t.Fatalf("completion %d, before opening project: %d, %v", i, n, err)
		}
	}
	row := a.get(p.ID)[0]
	if row.Path != "~/reports/report.html" || row.Source.Session != ref.Session || row.PreviousAt == "" {
		t.Fatalf("bad row: %+v", row)
	}
	base := "/api/super/projects/" + p.ID + "/artifacts/" + row.ID + "/review"
	call := func(path string, body any, want int) []byte {
		t.Helper()
		method := http.MethodGet
		if body != nil {
			method = http.MethodPost
		}
		resp, raw := h.doOwner(method, path, body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: %d %s want %d", method, path, resp.StatusCode, raw, want)
		}
		return raw
	}
	versions := func() []outputVersion {
		var index struct{ Versions []outputVersion }
		if err := json.Unmarshal(call(base, nil, 200), &index); err != nil {
			t.Fatal(err)
		}
		return index.Versions
	}
	list := versions()
	if len(list) != 2 || list[1].Source.Session != ref.Session || list[0].Delivered != artifactMinute(2).UnixMilli() {
		t.Fatalf("bad versions: %+v", list)
	}
	old := list[1]
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	var content struct{ Data []byte }
	suffix := fmt.Sprintf("?version=%d", old.ID)
	if err := json.Unmarshal(call(base+suffix, nil, 200), &content); err != nil || string(content.Data) != "<p>one</p>" {
		t.Fatalf("lost original: %q %v", content.Data, err)
	}
	call(base, map[string]any{"capture": true}, 422)
	note := outputNote{ID: "n", Text: "Fix title", Anchor: outputAnchor{Tag: "p", Label: "one", X: .1, Y: .2}}
	req := map[string]any{"version": old.ID, "revision": 0, "notes": []outputNote{note}}
	call(base, req, 200)
	call(base, req, 409)
	if got := versions()[1]; got.Revision != 1 || len(got.Notes) != 1 || got.Notes[0] != note {
		t.Fatalf("draft: %+v", got)
	}
	req["action"], req["revision"] = "reserve", 1
	call(base, req, 200)
	if got := versions()[1]; !got.Notes[0].Check {
		t.Fatalf("no warning after interrupted reserve: %+v", got)
	}
	req["revision"] = 2
	call(base, req, 409)
	if _, err := s.sup.db.Exec("UPDATE project_output_versions SET sending=0 WHERE id=?", old.ID); err != nil {
		t.Fatal(err)
	}
	call(base, req, 409) // even after the lease expires
	req["action"] = "release"
	call(base, req, 200)
	if got := versions()[1]; got.Notes[0].Check {
		t.Fatalf("warning not cleared: %+v", got)
	}
	// An untrusted anchor cannot be persisted outside the document.
	note.Anchor.X = 2
	req["notes"], req["revision"] = []outputNote{note}, 3
	call(base, req, 400)
	write(5, "<p>three</p>")
	call(base, map[string]any{"capture": true}, 200)
	if v := versions(); len(v) != 3 || v[0].Delivered != 0 || v[0].Modified != artifactMinute(5).Add(-time.Second).UnixMilli() {
		t.Fatalf("manual save backdated: %+v", v)
	}
	// Another project's manually added file has its own notes and history,
	// even with the same path and shared content.
	q, err := createHubProject(s.sup.db, hubProjectRequest{Name: "Q"})
	if err != nil {
		t.Fatal(err)
	}
	other := a.call("POST", q.ID, map[string]any{"path": row.Path}, 200)[0]
	isolated := "/api/super/projects/" + q.ID + "/artifacts/" + other.ID + "/review"
	call(isolated+suffix, nil, 404)
	call(isolated, req, 404)
	var n int
	if err := s.sup.db.QueryRow("SELECT count(*) FROM project_output_blobs").Scan(&n); err != nil || n != 3 {
		t.Fatalf("shared content: %d %v", n, err)
	}
	a.call("POST", p.ID, map[string]any{"id": row.ID, "remove": true}, 200)
	call(base+suffix, nil, 404)
	a.call("POST", p.ID, map[string]any{"id": row.ID, "restore": true}, 200)
	call(base+suffix, nil, 200)
}

func TestProjectReplyOutputs(t *testing.T) {
	h := newTestAPIHub(t, "reply-outputs")
	a := newArtifactSessions(t, h)
	db := h.srv.sup.db
	p, err := createHubProject(db, hubProjectRequest{Name: "P"})
	if err != nil {
		t.Fatal(err)
	}
	real := t.TempDir()
	h.srv.home = filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(real, h.srv.home); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "out.html"), []byte("<p>current</p>"), 0600); err != nil {
		t.Fatal(err)
	}
	const path = "~/out.html"
	// The file has since been delivered by a second session on this machine.
	one := a.file("1", "", p.ID, 1)
	a.file("2", "", p.ID, 2)
	a.say("1", 1, "[one]("+path+")")
	a.say("2", 2, "[two]("+path+")")
	x := a.get(p.ID)[0]
	if x.Source.Session != artifactSID("2") {
		t.Fatalf("latest delivery: %+v", x)
	}
	var sid string
	if err := db.QueryRow("SELECT id FROM sessions WHERE native=?", one.Session).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	base := "/api/super/projects/" + p.ID
	check := func(saved int) {
		t.Helper()
		resp, raw := h.doOwner("GET", base+"/reply-outputs?sid="+sid, nil)
		var result struct {
			Outputs []struct {
				ID, Path string
				Saved    int
			}
			Homes []string
		}
		if resp.StatusCode != 200 || json.Unmarshal(raw, &result) != nil {
			t.Fatalf("index: %s", raw)
		}
		if saved < 0 {
			if len(result.Outputs) != 0 {
				t.Fatalf("unexpected outputs: %s", raw)
			}
			return
		}
		if len(result.Outputs) != 1 || result.Outputs[0].ID != x.ID || result.Outputs[0].Path != path ||
			result.Outputs[0].Saved != saved || !slices.Contains(result.Homes, real) {
			t.Fatalf("index: %s", raw)
		}
	}
	check(0)
	review := base + "/artifacts/" + x.ID + "/review?sid="
	if resp, raw := h.doOwner("POST", review+"unknown", map[string]any{"capture": true}); resp.StatusCode != 404 {
		t.Fatalf("wrong owner: %s", raw)
	}
	if resp, raw := h.doOwner("POST", review+sid, map[string]any{"capture": true}); resp.StatusCode != 200 {
		t.Fatalf("capture: %s", raw)
	}
	check(1)
	a.call("POST", p.ID, map[string]any{"id": x.ID, "remove": true}, 200)
	check(-1)
	a.call("POST", p.ID, map[string]any{"id": x.ID, "restore": true}, 200)
	a.file("1", "", "", 3)
	check(-1)
	if resp, raw := h.doOwner("GET", review+sid, nil); resp.StatusCode != 404 {
		t.Fatalf("stale inline review after moving the session: %s", raw)
	}
}

func TestProjectReviewBoundaries(t *testing.T) {
	s := &Server{home: t.TempDir()}
	dir := filepath.Join(s.home, "work")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.home, "outside.txt"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../outside.txt", filepath.Join(dir, "linked.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "changed.txt"), []byte("later"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), make([]byte, fileTextMax+1), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"~/outside.txt", "~/work/linked.txt", "~/work/changed.txt", "~/work/.hidden.txt"} {
		at := time.Now().UnixMilli() + 500
		if p == "~/work/changed.txt" {
			at = 1
		}
		if _, _, err := s.readOutput(t.Context(), projectArtifact{Path: p}, dir, at); !errors.Is(err, errOutputFile) {
			t.Fatalf("read %q: %v", p, err)
		}
	}
	if _, _, err := s.readOutput(t.Context(), projectArtifact{Path: "~/work/big.txt"}, dir, time.Now().UnixMilli()+500); !errors.Is(err, errOutputSize) {
		t.Fatalf("large: %v", err)
	}
	got := projectDeliveryScanIn("[one](./one.html) [two](<./two words.md>) [skip](./.secrets.txt) [src](./foo.js) [escape](./%2e%2e/foo.md)", true, "~/work")
	if len(got) != 2 || got[0].Path != "~/work/one.html" || got[1].Path != "~/work/two words.md" {
		t.Fatalf("relative: %+v", got)
	}
}

func TestProjectReviewExplicitNode(t *testing.T) {
	home, nodeHome := t.TempDir(), t.TempDir()
	node := httptest.NewServer((&Server{node: true, home: nodeHome}).NodeRoutes())
	t.Cleanup(node.Close)
	s := &Server{home: home, herdr: newHerdr(filepath.Join(home, "herdr.sock"), "hub", home)}
	s.herdr.remote["studio"] = &Machine{ID: "studio", Home: nodeHome, Online: true, client: projectDirTestClient(node)}
	for dir, text := range map[string]string{home: "local", nodeHome: "node"} {
		if err := os.WriteFile(filepath.Join(dir, "same.txt"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	artifact := projectArtifact{Path: "~/same.txt", Machine: "studio"}
	if _, _, err := s.readOutput(t.Context(), artifact, home, 1); err == nil {
		t.Fatal("auto-captured from node")
	}
	data, _, err := s.readOutput(t.Context(), artifact, "", 0)
	if err != nil || string(data) != "node" {
		t.Fatalf("node: %q, %v", data, err)
	}
	s.herdr.remote["studio"].Online = false
	if _, _, err := s.readOutput(t.Context(), artifact, "", 0); err == nil {
		t.Fatal("offline node fell back to local")
	}
}

func TestProjectReviewRetry(t *testing.T) {
	h := newTestAPIHub(t, "project-review-retry")
	a := newArtifactSessions(t, h)
	s, db := h.srv, h.srv.sup.db
	s.home = t.TempDir()
	dir := filepath.Join(s.home, "reports")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	at := artifactMinute(5)
	for _, name := range []string{"keep", "changed"} {
		path := filepath.Join(dir, name+".txt")
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	a.say("r", 5, "生成 [keep](./keep.txt) [changed](./changed.txt)")
	row := projectSessionRow{SessionRef: SessionRef{Kind: "claude", Session: artifactSID("r"), Cwd: "~/reports"}, Project: "pr", Updated: at.Format(time.RFC3339)}
	if _, err := db.Exec(`CREATE TRIGGER busy BEFORE INSERT ON project_output_versions BEGIN SELECT RAISE(ABORT,'busy'); END`); err != nil {
		t.Fatal(err)
	}
	s.readProjectDeliveries(t.Context(), []projectSessionRow{row}, map[sessionKey]sessionDeliveries{})
	load := func() map[sessionKey]sessionDeliveries {
		got, err := loadSessionDeliveries(db, []sessionKey{row.key()})
		if err != nil || got[row.key()].updated != row.Updated || len(got[row.key()].list) != 2 {
			t.Fatalf("delivery not saved: %+v %v", got, err)
		}
		return got
	}
	got := load()
	if got[row.key()].list[0].Pending != at.UnixMilli() {
		t.Fatalf("no retry: %+v", got)
	}
	if _, err := db.Exec(`DROP TRIGGER busy`); err != nil {
		t.Fatal(err)
	}
	later := at.Add(time.Minute)
	if err := os.Chtimes(filepath.Join(dir, "changed.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	s.readProjectDeliveries(t.Context(), []projectSessionRow{row}, got)
	for _, d := range load()[row.key()].list {
		if d.Pending != 0 {
			t.Fatalf("still pending: %+v", d)
		}
	}
	var path string
	var n int
	if err := db.QueryRow(`SELECT count(*),path FROM project_output_versions`).Scan(&n, &path); err != nil || n != 1 || path != "~/reports/keep.txt" {
		t.Fatalf("retry: %d %q %v", n, path, err)
	}
}

func TestProjectReviewTrim(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "versions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Only hash d can go. The others are annotated, shared with another
	// owner's annotated version, sending, or the incoming snapshot.
	for _, v := range []struct {
		hash, owner, notes string
		sending            int
	}{
		{"a", "1", "[{}]", 0}, {"b", "1", "[]", 0}, {"b", "2", "[{}]", 0}, {"c", "1", "[]", 10}, {"d", "1", "[]", 0}, {"e", "1", "[]", 0},
	} {
		if _, err := db.Exec(`INSERT OR IGNORE INTO project_output_blobs(hash,data) VALUES (?,zeroblob(10))`, v.hash); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO project_output_versions(owner,machine,path,hash,captured,modified,delivered,notes,sending) VALUES (?,'','x.txt',?,0,0,0,?,?)`, v.owner, v.hash, v.notes, v.sending); err != nil {
			t.Fatal(err)
		}
	}
	trim := func(limit int64) error {
		return inTx(db, func(tx *sql.Tx) error { return trimOutputStorage(t.Context(), tx, limit, "e") })
	}
	if err := trim(40); err != nil {
		t.Fatal(err)
	}
	if err := trim(30); !errors.Is(err, errOutputQuota) {
		t.Fatalf("protected bytes reclaimed: %v", err)
	}
	var hashes string
	if err := db.QueryRow(`SELECT group_concat(hash,'') FROM (SELECT hash FROM project_output_blobs ORDER BY hash)`).Scan(&hashes); err != nil || hashes != "abce" {
		t.Fatalf("retained: %s %v", hashes, err)
	}
}

func TestProjectReviewTrimDistinctPaths(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "versions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	save := func(hash, path string, at, limit int64) error {
		return inTx(db, func(tx *sql.Tx) error {
			if _, err := tx.Exec(`INSERT INTO project_output_blobs(hash,data) VALUES (?,zeroblob(10))`, hash); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO project_output_versions(owner,machine,path,hash,captured,modified,delivered) VALUES ('1','',?,?,?,0,0)`, path, hash, at); err != nil {
				return err
			}
			return trimOutputStorage(t.Context(), tx, limit, hash)
		})
	}
	expect := func(want string) {
		t.Helper()
		var got string
		if err := db.QueryRow(`SELECT group_concat(hash,'') FROM (SELECT hash FROM project_output_blobs ORDER BY hash)`).Scan(&got); err != nil || got != want {
			t.Fatalf("retained %q, want %q: %v", got, want, err)
		}
	}
	for i, p := range []string{"one", "two", "same", "same", "four"} {
		if err := save(string(rune('a'+i)), p, int64(i+1), 40); err != nil {
			t.Fatal(err)
		}
	}
	expect("abde") // superseded c before older a
	if err := save("f", "five", 0, 40); err != nil {
		t.Fatal(err)
	}
	expect("bdef") // a is now oldest, even with a clock skew on the incoming f
	if _, err := db.Exec(`UPDATE project_output_versions SET notes='[{}]'`); err != nil {
		t.Fatal(err)
	}
	if err := save("g", "six", 9, 40); !errors.Is(err, errOutputQuota) {
		t.Fatalf("protected storage: %v", err)
	}
	expect("bdef")
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM project_output_versions`).Scan(&n); err != nil || n != 4 {
		t.Fatalf("rolled-back version count: %d, %v", n, err)
	}
}

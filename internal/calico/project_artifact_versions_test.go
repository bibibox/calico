package calico

import (
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// artifactGroupsOf writes list's groups as their titles: "a,b | c,d", sorted.
func artifactGroupsOf(list []projectArtifact) string {
	by := map[string][]string{}
	for _, a := range list {
		if a.Group != "" {
			by[a.Group] = append(by[a.Group], a.Title)
		}
	}
	var out []string
	for _, titles := range by {
		slices.Sort(titles)
		out = append(out, strings.Join(titles, ","))
	}
	slices.Sort(out)
	return strings.Join(out, " | ")
}

// Versions of a file group on their own only when one session delivered them
// to one directory under one name and extension with distinct version numbers.
// By hand two groups join, and one artifact leaves its group for good, the rest
// staying together. A removed member is not shown but keeps its group; groups
// belong to one project and last a restart. A file delivered again at its path
// keeps only when it was delivered before; a reply listing it again is none.
func TestProjectArtifactVersions(t *testing.T) {
	h := newTestAPIHub(t, "artifact-versions")
	a := newArtifactSessions(t, h)
	pa, err := createHubProject(h.srv.sup.db, hubProjectRequest{Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	pb, err := createHubProject(h.srv.sup.db, hubProjectRequest{Name: "B"})
	if err != nil {
		t.Fatal(err)
	}
	A, B := pa.ID, pb.ID
	a.say("1", 1, "已生成 [报告](<~/out/r-v1.md>)、[无号](<~/out/r.md>)、[别处](<~/other/r-v2.md>)、[表](<~/out/r-v2.csv>)、[重1](<~/dup/d-v1.md>)、[重2](<~/dup/d-v01.md>)")
	a.say("1", 2, "已生成 [报告 v2](<~/out/r-v2.md>)")
	a.say("1", 3, "已更新 [报告 v2](<~/out/r-v2.md>)\n\n- [报告](<~/out/r-v1.md>)")
	a.file("1", "", A, 3)
	a.say("2", 2, "[第三版](<~/out/r-v3.md>)") // another session's
	a.file("2", "", A, 2)
	a.say("3", 4, "[B1](<~/out/r-v1.md>)", "[B2](<~/out/r-v2.md>)")
	a.file("3", "", B, 4)

	listA, listB := a.get(A), a.get(B)
	if got, gotB := artifactGroupsOf(listA), artifactGroupsOf(listB); got != "报告,报告 v2" || gotB != "B1,B2" {
		t.Fatalf("A groups %q, B groups %q", got, gotB)
	}
	id := func(list []projectArtifact, title string) string { t.Helper(); return artifactID(t, list, title) }
	v1, v2, v3 := id(listA, "报告"), id(listA, "报告 v2"), id(listA, "第三版")
	for _, x := range listA {
		if want := map[bool]string{true: "2026-12-01T08:02:00Z"}[x.ID == v2]; x.PreviousAt != want {
			t.Fatalf("%s previousAt %q, want %q", x.Title, x.PreviousAt, want)
		}
	}

	for _, bad := range []struct {
		body map[string]any
		want int
	}{
		{map[string]any{"id": v1, "linkWith": v1}, http.StatusBadRequest},
		{map[string]any{"id": v1, "linkWith": v3, "unlink": true}, http.StatusBadRequest},
		{map[string]any{"id": v1, "unlink": true, "remove": true}, http.StatusBadRequest},
		{map[string]any{"id": v1, "linkWith": v3, "pinned": true}, http.StatusBadRequest},
		{map[string]any{"linkWith": v3}, http.StatusBadRequest},
		{map[string]any{"id": v1, "group": "x"}, http.StatusBadRequest},
		{map[string]any{"id": v1, "linkWith": id(listB, "B1")}, http.StatusNotFound}, // B's
		{map[string]any{"id": "nope", "unlink": true}, http.StatusNotFound},
	} {
		a.call(http.MethodPost, A, bad.body, bad.want)
	}
	if again := a.get(A); !reflect.DeepEqual(again, listA) {
		t.Fatalf("bad requests changed A: %s", artifactGroupsOf(again))
	}

	post := func(body map[string]any) ([]projectArtifact, []projectArtifact) {
		t.Helper()
		return a.lists(http.MethodPost, A, body, http.StatusOK)
	}
	if shown, _ := post(map[string]any{"id": v3, "linkWith": v1}); artifactGroupsOf(shown) != "报告,报告 v2,第三版" {
		t.Fatalf("linked: %s", artifactGroupsOf(shown))
	}
	if shown, _ := post(map[string]any{"id": v2, "unlink": true}); artifactGroupsOf(shown) != "报告,第三版" || artifactGroupsOf(a.get(B)) != "B1,B2" {
		t.Fatalf("unlinked: A %s; B %s", artifactGroupsOf(shown), artifactGroupsOf(a.get(B)))
	}
	// A new version joins on its own; the one taken out stays out.
	a.say("1", 5, "[报告 v4](<~/out/r-v4.md>)")
	a.file("1", "", A, 5)
	if got := artifactGroupsOf(a.get(A)); got != "报告,报告 v4,第三版" {
		t.Fatalf("after v4: %s", got)
	}
	// Removing the member that joins the rest hides it only.
	if shown, removed := post(map[string]any{"id": v1, "remove": true}); artifactGroupsOf(shown) != "报告 v4,第三版" || artifactGroupsOf(removed) != "" {
		t.Fatalf("v1 removed: %s; removed %s", artifactGroupsOf(shown), artifactGroupsOf(removed))
	}
	a.call(http.MethodPost, A, map[string]any{"id": v3, "linkWith": v1}, http.StatusNotFound)
	if shown, _ := post(map[string]any{"id": v1, "restore": true}); artifactGroupsOf(shown) != "报告,报告 v4,第三版" {
		t.Fatalf("v1 restored: %s", artifactGroupsOf(shown))
	}

	reopen := func() {
		t.Helper()
		h.srv.sup.db.Close()
		if h.srv.sup.db, err = openDB(filepath.Join(h.dir, "herd.db")); err != nil {
			t.Fatal(err)
		}
	}
	listA = a.get(A)
	reopen()
	if again := a.get(A); !reflect.DeepEqual(again, listA) {
		t.Fatalf("after restart: %s, was %s", artifactGroupsOf(again), artifactGroupsOf(listA))
	}
	// A database from before groups gains their table and groups on its own only.
	if _, err := h.srv.sup.db.Exec(`DROP TABLE project_artifact_groups`); err != nil {
		t.Fatal(err)
	}
	reopen()
	if got := artifactGroupsOf(a.get(A)); got != "报告,报告 v2,报告 v4" {
		t.Fatalf("after migrating: %s", got)
	}
}

// Times keep their milliseconds; a whole second reads as before.
func TestProjectArtifactMillis(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	at := artifactMinute(0).UnixMilli()
	r := projectSessionRow{SessionRef: SessionRef{Kind: "claude", Session: "s"}}
	stored := map[[3]string]sessionDeliveries{{"claude", "", "s"}: {list: []projectDelivery{{Path: "/a.md", At: at + 600, Prev: at + 550}, {Path: "/b.md", At: at}}}}
	list, err := listProjectArtifacts(db, "p", []projectSessionRow{r}, stored)
	if err != nil || len(list) != 2 || list[0].At != "2026-12-01T08:00:00.6Z" || list[0].PreviousAt != "2026-12-01T08:00:00.55Z" || list[1].At != "2026-12-01T08:00:00Z" {
		t.Fatalf("%+v, %v", list, err)
	}
}

// Linking or unlinking with a list read before one of the two named was
// removed is not found and writes nothing; once restored, the same list links.
func TestProjectArtifactVersionsStale(t *testing.T) {
	h := newTestAPIHub(t, "artifact-versions-stale")
	a := newArtifactSessions(t, h)
	db := h.srv.sup.db
	p, err := createHubProject(db, hubProjectRequest{Name: "P"})
	if err != nil {
		t.Fatal(err)
	}
	a.call(http.MethodPost, p.ID, map[string]string{"url": "https://x.dev/a", "title": "a"}, http.StatusOK)
	stale := a.call(http.MethodPost, p.ID, map[string]string{"url": "https://x.dev/b", "title": "b"}, http.StatusOK)
	ia, ib := artifactID(t, stale, "a"), artifactID(t, stale, "b")
	a.call(http.MethodPost, p.ID, map[string]any{"id": ia, "remove": true}, http.StatusOK)
	rows := func() (n int) {
		t.Helper()
		if err := db.QueryRow(`SELECT count(*) FROM project_artifact_groups`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, req := range []projectArtifactRequest{{ID: ib, LinkWith: ia}, {ID: ia, LinkWith: ib}, {ID: ia, Unlink: true}} {
		if err := saveProjectArtifact(db, p.ID, &req, stale); !errors.Is(err, errProjectArtifactNotFound) || rows() != 0 {
			t.Fatalf("%+v on a stale list = %v, %d rows", req, err, rows())
		}
	}
	a.call(http.MethodPost, p.ID, map[string]any{"id": ia, "restore": true}, http.StatusOK)
	if err := saveProjectArtifact(db, p.ID, &projectArtifactRequest{ID: ib, LinkWith: ia}, stale); err != nil || rows() != 2 {
		t.Fatalf("after restoring = %v, %d rows", err, rows())
	}
}

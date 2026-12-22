package calico

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestProjectLinksAPI(t *testing.T) {
	s, sup, h := newMemoryTestServer(t)
	a, err := createHubProject(sup.db, hubProjectRequest{Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := createHubProject(sup.db, hubProjectRequest{Name: "B"})
	if err != nil {
		t.Fatal(err)
	}
	path := func(p string) string { return "/api/super/projects/" + p + "/links" }
	do := func(method, p, body, tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path(p), strings.NewReader(body))
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	// call returns the links on 200; any other status must carry an error.
	call := func(method, p string, body any, want int) []projectLink {
		t.Helper()
		raw, ok := body.(string)
		if !ok {
			bs, _ := json.Marshal(body)
			raw = string(bs)
		}
		rec := do(method, p, raw, s.token)
		var v struct {
			Links []projectLink `json:"links"`
			Error string        `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		if rec.Code != want || (want == http.StatusOK) == (v.Error != "") {
			t.Fatalf("%s %s %s = %d %s, want %d", method, p, raw, rec.Code, rec.Body.String(), want)
		}
		return v.Links
	}
	add := func(p, title, url string) []projectLink {
		t.Helper()
		return call(http.MethodPost, p, map[string]string{"title": title, "url": url}, http.StatusOK)
	}

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if rec := do(method, a.ID, `{"title":"x","url":"https://x.dev"}`, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s = %d, want 401", method, rec.Code)
		}
	}
	if rec := do(http.MethodGet, a.ID, "", s.token); strings.TrimSpace(rec.Body.String()) != `{"links":[]}` {
		t.Fatalf("empty = %d %s", rec.Code, rec.Body.String())
	}

	longTitle, longURL := strings.Repeat("链", 100), "https://x.dev/"+strings.Repeat("p", 4096-len("https://x.dev/"))
	add(a.ID, "  Docs  ", " https://docs.example.com/a?b=1#c ")
	add(a.ID, longTitle, longURL)
	got := add(a.ID, "本地", "HTTP://[::1]:8080/")
	bLinks := add(b.ID, "Board", "https://board.example.com")
	if len(got) != 3 || got[0].Title != "Docs" || got[0].URL != "https://docs.example.com/a?b=1#c" ||
		got[1].Title != longTitle || got[1].URL != longURL || got[2].Title != "本地" || len(bLinks) != 1 {
		t.Fatalf("A links %+v, B links %+v", got, bLinks)
	}
	ids := map[string]bool{}
	for _, l := range append(got, bLinks...) {
		if l.ID == "" || ids[l.ID] {
			t.Fatalf("link ids not unique: %+v %+v", got, bLinks)
		}
		ids[l.ID] = true
	}

	for _, bad := range []any{
		`not json`,
		map[string]string{"title": " ", "url": "https://x.dev"},
		map[string]string{"title": longTitle + "链", "url": "https://x.dev"},
		map[string]string{"title": "x", "url": " "},
		map[string]string{"title": "x", "url": longURL + "p"},
		map[string]string{"title": "x", "url": "ftp://x.dev"},
		map[string]string{"title": "x", "url": "javascript:alert(1)"},
		map[string]string{"title": "x", "url": "x.dev/a"},
		map[string]string{"title": "x", "url": "https://"},
		map[string]string{"title": "x", "url": "https:///a"},
		map[string]string{"title": "x", "url": "https://u:p@x.dev"},
		map[string]string{"title": "x", "url": "https://@x.dev"},
		map[string]string{"title": "x", "url": "https://x.dev/\x01"},
		map[string]string{"title": "a\tb", "url": "https://x.dev"},
		map[string]string{"title": "a\u202eb", "url": "https://x.dev"},
		map[string]string{"title": "a\x00b", "url": "https://x.dev"},
		"{\"title\":\"x\",\"url\":\"https://x.dev/\xff\"}", // invalid UTF-8 decodes to U+FFFD
		map[string]any{"remove": true},
		map[string]string{"id": got[0].ID, "title": "", "url": "https://x.dev"},
	} {
		call(http.MethodPost, a.ID, bad, http.StatusBadRequest)
	}

	// A link id only works under its own project.
	call(http.MethodPost, b.ID, map[string]string{"id": got[0].ID, "title": "x", "url": "https://x.dev"}, http.StatusNotFound)
	call(http.MethodPost, b.ID, map[string]any{"id": got[0].ID, "remove": true}, http.StatusNotFound)
	call(http.MethodPost, a.ID, map[string]any{"id": "nope", "remove": true}, http.StatusNotFound)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		call(method, "nope", map[string]string{"title": "x", "url": "https://x.dev"}, http.StatusNotFound)
	}

	// Edit keeps the link's place; remove drops only it.
	edited := call(http.MethodPost, a.ID, map[string]string{"id": got[1].ID, "title": " 短 ", "url": "https://short.dev"}, http.StatusOK)
	want := []projectLink{got[0], {got[1].ID, "短", "https://short.dev"}, got[2]}
	if !reflect.DeepEqual(edited, want) {
		t.Fatalf("edited %+v, want %+v", edited, want)
	}
	removed := call(http.MethodPost, a.ID, map[string]any{"id": got[0].ID, "remove": true}, http.StatusOK)
	if want = want[1:]; !reflect.DeepEqual(removed, want) {
		t.Fatalf("removed %+v, want %+v", removed, want)
	}
	call(http.MethodPost, a.ID, map[string]any{"id": got[0].ID, "remove": true}, http.StatusNotFound)
	if after := add(a.ID, "Last", "https://last.dev"); len(after) != 3 || after[2].Title != "Last" {
		t.Fatalf("add after remove %+v, want it last", after)
	}
	want = call(http.MethodGet, a.ID, "", http.StatusOK)

	// Saving the project leaves its links alone, and they survive reopening the DB.
	if _, err := updateHubProject(sup.db, a.ID, hubProjectRequest{Name: "A2"}); err != nil {
		t.Fatal(err)
	}
	sup.db.Close()
	if sup.db, err = openDB(filepath.Join(s.home, "herd.db")); err != nil {
		t.Fatal(err)
	}
	if again := call(http.MethodGet, a.ID, "", http.StatusOK); !reflect.DeepEqual(again, want) {
		t.Fatalf("after reopen %+v, want %+v", again, want)
	}
	if again := call(http.MethodGet, b.ID, "", http.StatusOK); !reflect.DeepEqual(again, bLinks) {
		t.Fatalf("B after reopen %+v, want %+v", again, bLinks)
	}
}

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

func TestSavedLinksAPI(t *testing.T) {
	s, sup, h := newMemoryTestServer(t)
	do := func(method, body, tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/super/links", strings.NewReader(body))
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	call := func(method, body string, want int) []savedLink {
		t.Helper()
		rec := do(method, body, s.token)
		var v struct {
			Links []savedLink `json:"links"`
			Error string      `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		if rec.Code != want || (want == http.StatusOK) == (v.Error != "") {
			t.Fatalf("%s %s = %d %s, want %d", method, body, rec.Code, rec.Body.String(), want)
		}
		return v.Links
	}
	post := func(body string) []savedLink { t.Helper(); return call(http.MethodPost, body, http.StatusOK) }

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if rec := do(method, `{"title":"x","url":"https://x.dev"}`, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s = %d, want 401", method, rec.Code)
		}
	}
	if rec := do(http.MethodGet, "", s.token); strings.TrimSpace(rec.Body.String()) != `{"links":[]}` {
		t.Fatalf("empty = %d %s", rec.Code, rec.Body.String())
	}

	// Newest first; the source shows only while its message is kept.
	if _, err := sup.db.Exec(`INSERT INTO entries (id, n, at, thread, data) VALUES ('e900001', 900001, 1, 'chat:main', '{}')`); err != nil {
		t.Fatal(err)
	}
	a := savedLink{"https://a.dev/p?x=1#s", "文档", "e900001", 1000}
	b := savedLink{"https://b.dev/", "看板", "", 2000}
	post(`{"url":"https://a.dev/p?x=1#s","title":" 文档 ","entry":"e900001","at":1000}`)
	if got, want := post(`{"url":"https://b.dev/","title":"看板","entry":"e900002","at":2000}`), []savedLink{b, a}; !reflect.DeepEqual(got, want) {
		t.Fatalf("saved %+v, want %+v", got, want)
	}

	// Saving again keeps the first title and time; another fragment is another link.
	post(`{"url":"https://a.dev/p?x=1#s","title":"别的叫法"}`)
	got := post(`{"url":"https://a.dev/p?x=1#t","title":"另一节","at":99999999999999}`)
	if now := sup.now().UnixMilli(); len(got) != 3 || got[0].Title != "另一节" || got[0].At > now || got[0].At < now-60_000 || got[2] != a {
		t.Fatalf("saved again %+v", got)
	}

	a.Title = "新名字"
	if got := post(`{"url":"https://a.dev/p?x=1#s","title":"新名字","rename":true}`); got[2] != a {
		t.Fatalf("renamed %+v, want %+v last", got, a)
	}
	call(http.MethodPost, `{"url":"https://gone.dev","title":"x","rename":true}`, http.StatusNotFound)

	// A removal is idempotent, and undoing it puts the link back in its place.
	post(`{"url":"https://b.dev/","remove":true}`)
	if got := post(`{"url":"https://b.dev/","remove":true}`); len(got) != 2 {
		t.Fatalf("removed %+v, want 2 left", got)
	}
	if got := post(`{"url":"https://b.dev/","title":"看板","at":2000}`); len(got) != 3 || got[1] != b {
		t.Fatalf("undone %+v, want %+v second", got, b)
	}

	for _, bad := range []string{
		`not json`,
		`{"url":"https://x.dev","title":" "}`,
		`{"url":"javascript:alert(1)","title":"x"}`,
		`{"url":"https://u:p@x.dev","title":"x"}`,
		`{"url":"https://x.dev","title":"x","entry":"1 OR 1"}`,
		`{"remove":true}`,
	} {
		call(http.MethodPost, bad, http.StatusBadRequest)
	}

	want := call(http.MethodGet, "", http.StatusOK)
	sup.db.Close()
	var err error
	if sup.db, err = openDB(filepath.Join(s.home, "herd.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := sup.db.Exec(`DELETE FROM entries WHERE id = 'e900001'`); err != nil {
		t.Fatal(err)
	}
	want[2].Entry = ""
	if again := call(http.MethodGet, "", http.StatusOK); !reflect.DeepEqual(again, want) {
		t.Fatalf("after reopen %+v, want %+v", again, want)
	}
}

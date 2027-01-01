package calico

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

func sessionsTestAgent(id, status string) AgentView {
	return AgentView{PaneID: id, WorkspaceID: "w1", Name: "agent " + id, Kind: "codex", Status: status,
		Cwd: "/tmp/sessions-sync", Title: "a task with a title long enough to weigh something", IsAgent: true}
}

func sessionsTestState(agents ...AgentView) *PaneState {
	return &PaneState{OK: true, Agents: agents, Shells: []AgentView{}, Machines: []Machine{}, Todo: []PendingItem{}}
}

func jsonObject(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("not a JSON object: %v: %s", err, b)
	}
	return m
}

func sessionsGET(t *testing.T, target, token string, versioned bool, inm string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if versioned {
		req.Header.Set(sessionsHeader, "1")
	}
	if inm != "" {
		req.Header.Set("If-None-Match", inm)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

// strongETag is resp's ETag less the W/ apiGzip gives a compressed one.
func strongETag(resp *http.Response) string {
	return strings.TrimPrefix(resp.Header.Get("ETag"), "W/")
}

// variesBySessions tells whether resp's Vary names the page's header.
func variesBySessions(resp *http.Response) bool {
	for _, v := range resp.Header.Values("Vary") {
		for _, tok := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), sessionsHeader) {
				return true
			}
		}
	}
	return false
}

// applyStateDelta is the page's side of a state_delta on the full state base.
func applyStateDelta(t *testing.T, base, delta map[string]any) map[string]any {
	t.Helper()
	byPane := map[string]any{}
	for _, a := range base["agents"].([]any) {
		byPane[a.(map[string]any)["pane_id"].(string)] = a
	}
	for _, id := range delta["remove"].([]any) {
		delete(byPane, id.(string))
	}
	for _, a := range delta["upsert"].([]any) {
		byPane[a.(map[string]any)["pane_id"].(string)] = a
	}
	agents := []any{}
	for _, id := range delta["order"].([]any) {
		a, ok := byPane[id.(string)]
		if !ok {
			t.Fatalf("order names %v, which neither the base nor upsert has", id)
		}
		agents = append(agents, a)
	}
	out := maps.Clone(delta["meta"].(map[string]any))
	out["agents"], out["stream"], out["revision"] = agents, delta["stream"], delta["revision"]
	return out
}

// The state's versions: the public JSON plus stream and revision, the same
// content keeping its version; the delta on the version before gives the full
// one; none from or to a failed list, none no smaller than the full state,
// none where a pane repeats. A page gets a delta only right after the version
// it has, in the same stream.
func TestStateFramesVersionAndDelta(t *testing.T) {
	t.Parallel()
	a, b, c := sessionsTestAgent("w1:p1", "idle"), sessionsTestAgent("w1:p2", "idle"), sessionsTestAgent("w1:p3", "working")
	f1 := nextStateFrame(nil, sessionsTestState(a, b, c))
	full1 := jsonObject(t, f1.body)
	if f1.stream == "" || f1.revision != 1 || f1.delta != nil || full1["stream"] != f1.stream || full1["revision"] != float64(1) ||
		len(full1["agents"].([]any)) != 3 || f1.etag != jsonContentETag(f1.body) {
		t.Fatalf("first version: %s", f1.body)
	}
	if raw := jsonObject(t, f1.raw); raw["stream"] != nil || raw["revision"] != nil || raw["ok"] != true || f1.rawETag != jsonContentETag(f1.raw) {
		t.Fatalf("the public state: %s", f1.raw)
	}
	if nextStateFrame(f1, sessionsTestState(a, b, c)) != f1 {
		t.Fatal("the same content keeps its version")
	}

	b.Status = "working"
	st2 := sessionsTestState(sessionsTestAgent("w1:p4", "idle"), a, b)
	st2.Todo, st2.TodoCount = []PendingItem{{ID: "ask:w1:p2", Kind: "ask", PaneID: "w1:p2"}}, 1
	f2 := nextStateFrame(f1, st2)
	if f2.stream != f1.stream || f2.revision != 2 || f2.delta == nil {
		t.Fatalf("second version: stream %q revision %d delta %s", f2.stream, f2.revision, f2.delta)
	}
	d := jsonObject(t, f2.delta)
	var upserted []any
	for _, u := range d["upsert"].([]any) {
		upserted = append(upserted, u.(map[string]any)["pane_id"])
	}
	meta := d["meta"].(map[string]any)
	_, metaAgents := meta["agents"]
	_, metaStream := meta["stream"]
	_, metaRevision := meta["revision"]
	if d["stream"] != f1.stream || d["revision"] != float64(2) || d["base"] != float64(1) ||
		!reflect.DeepEqual(upserted, []any{"w1:p4", "w1:p2"}) || !reflect.DeepEqual(d["remove"], []any{"w1:p3"}) ||
		!reflect.DeepEqual(d["order"], []any{"w1:p4", "w1:p1", "w1:p2"}) ||
		metaAgents || metaStream || metaRevision || meta["ok"] != true || meta["todo_count"] != float64(1) {
		t.Fatalf("delta: %s", f2.delta)
	}
	if got, want := applyStateDelta(t, full1, d), jsonObject(t, f2.body); !reflect.DeepEqual(got, want) {
		t.Fatalf("the delta on version 1:\n%v\nwant version 2:\n%v", got, want)
	}

	failed := &PaneState{Error: "herdr unavailable", Agents: []AgentView{}, Shells: []AgentView{}, Machines: []Machine{}, Todo: []PendingItem{}}
	f3 := nextStateFrame(f2, failed)
	f4 := nextStateFrame(f3, st2)
	if f3.revision != 3 || f3.delta != nil || f4.revision != 4 || f4.delta != nil {
		t.Fatalf("a failed list lists nothing: delta to it %s, from it %s", f3.delta, f4.delta)
	}
	all := sessionsTestState(sessionsTestAgent("w1:p4", "working"), sessionsTestAgent("w1:p1", "working"), sessionsTestAgent("w1:p2", "idle"))
	if f5 := nextStateFrame(f4, all); f5.revision != 5 || f5.delta != nil {
		t.Fatalf("every agent changed, a delta no smaller than the state: %s", f5.delta)
	}
	dup := nextStateFrame(f4, sessionsTestState(a, a))
	if dup.agents != nil || dup.delta != nil || nextStateFrame(dup, sessionsTestState(a)).delta != nil {
		t.Fatal("a pane listed twice: no delta to or from it")
	}

	g1 := nextStateFrame(nil, sessionsTestState(a, b, c))
	g2 := nextStateFrame(g1, sessionsTestState(a, b))
	g3 := nextStateFrame(g2, sessionsTestState(a))
	other := nextStateFrame(nil, sessionsTestState(a))
	for _, tc := range []struct {
		name    string
		f, sent *stateFrame
		event   string
		data    []byte
	}{
		{"first", g1, nil, "state", g1.body},
		{"next", g2, g1, "state_delta", g2.delta},
		{"had", g2, g2, "", nil},
		{"one skipped", g3, g1, "state", g3.body},
		{"another stream", other, g3, "state", other.body},
		{"back on the first", g3, other, "state", g3.body},
	} {
		if ev, data := stateEvent(tc.f, tc.sent); ev != tc.event || string(data) != string(tc.data) {
			t.Errorf("%s: %q %s", tc.name, ev, data)
		}
	}
}

// The page's state over the real handlers: each /api/events?sessions=1
// connection starts from a full state, whatever state_etag it has, then takes
// the next version as its delta, the full version's ETag the event id; the
// public stream keeps the public state. A GET with the header gives the
// version the events have, 304 under its ETag.
func TestSessionsStateEventsAndGET(t *testing.T) {
	t.Parallel()
	srv := &Server{token: "tok", home: t.TempDir(), isolated: true} // no herdr: the state is what the test commits
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)
	bc := srv.broadcaster()
	_, unsub := bc.subscribe(srv)
	defer unsub()
	bc.mu.Lock()
	gen := bc.gen
	bc.mu.Unlock()

	a, b := sessionsTestAgent("w1:p1", "idle"), sessionsTestAgent("w1:p2", "idle")
	f1 := nextStateFrame(nil, sessionsTestState(a, b))
	bc.commitSnapshot(gen, false, nil, false, nil, f1)
	isState := func(f sseFrame) bool { return f.event == "state" || f.event == "state_delta" }
	page, _ := startSSETestReader(t, ts.URL+"/api/events?sessions=1&state_etag="+url.QueryEscape(f1.etag), "tok")
	public, _ := startSSETestReader(t, ts.URL+"/api/events", "tok")
	if got := waitSSEFrame(t, page, 3*time.Second, isState, "the page's first state"); got.event != "state" || got.id != f1.etag || got.data != string(f1.body) {
		t.Fatalf("the page's first: %+v", got)
	}
	if got := waitSSEFrame(t, public, 3*time.Second, isState, "the public state"); got.event != "state" || got.id != f1.rawETag || got.data != string(f1.raw) {
		t.Fatalf("the public first: %+v", got)
	}

	b.Status = "working"
	f2 := nextStateFrame(f1, sessionsTestState(a, b))
	bc.commitSnapshot(gen, false, nil, false, nil, f2)
	if got := waitSSEFrame(t, page, 3*time.Second, isState, "the page's delta"); got.event != "state_delta" || got.id != f2.etag || got.data != string(f2.delta) {
		t.Fatalf("the page's next: %+v", got)
	}
	if got := waitSSEFrame(t, public, 3*time.Second, isState, "the public next state"); got.event != "state" || got.id != f2.rawETag || got.data != string(f2.raw) {
		t.Fatalf("the public next: %+v", got)
	}

	resp, body := sessionsGET(t, ts.URL+"/api/state", "tok", true, "")
	if resp.StatusCode != http.StatusOK || strongETag(resp) != f2.etag || string(body) != string(f2.body) || !variesBySessions(resp) {
		t.Fatalf("GET: %d %q %v %s", resp.StatusCode, resp.Header.Get("ETag"), resp.Header.Values("Vary"), body)
	}
	if resp, _ := sessionsGET(t, ts.URL+"/api/state", "tok", true, f2.etag); resp.StatusCode != http.StatusNotModified || !variesBySessions(resp) {
		t.Fatalf("GET under its ETag: %d %v", resp.StatusCode, resp.Header.Values("Vary"))
	}
}

// A Hub that keeps no run: the page's GET waits on the first version and
// leaves no run behind. A GET without the header is the public state.
func TestSessionsStateGETWaitsForTheFirstVersion(t *testing.T) {
	t.Parallel()
	srv, _, _, _, ts := newBroadcasterTestServer(t, 0, time.Hour)
	resp, body := sessionsGET(t, ts.URL+"/api/state", "tok", true, "")
	var st struct {
		OK       bool        `json:"ok"`
		Agents   []AgentView `json:"agents"`
		Stream   string      `json:"stream"`
		Revision uint64      `json:"revision"`
	}
	if err := json.Unmarshal(body, &st); err != nil || resp.StatusCode != http.StatusOK || !st.OK || len(st.Agents) == 0 ||
		st.Stream == "" || st.Revision != 1 || strongETag(resp) != jsonContentETag(body) {
		t.Fatalf("GET: %d %s", resp.StatusCode, body)
	}
	bc := srv.broadcaster()
	bc.mu.Lock()
	running := bc.running
	bc.mu.Unlock()
	if running {
		t.Fatal("the GET's run outlived it")
	}
	resp, body = sessionsGET(t, ts.URL+"/api/state", "tok", false, "")
	if m := jsonObject(t, body); resp.StatusCode != http.StatusOK || m["ok"] != true || m["stream"] != nil || m["revision"] != nil || !variesBySessions(resp) {
		t.Fatalf("the public GET: %d %v %s", resp.StatusCode, resp.Header.Values("Vary"), body)
	}
}

// A list the page polls: a query begun before the one whose answer it holds,
// ending later, gets that answer; the same content keeps its version.
func TestListVersionOlderQueryEndsLate(t *testing.T) {
	t.Parallel()
	var v listVersion
	older, newer := v.begin(), v.begin()
	first := v.settle(newer, []byte(`{"sessions":["new"]}`))
	if f := v.settle(older, []byte(`{"sessions":["old"]}`)); string(f.body) != string(first.body) || f.etag != first.etag {
		t.Fatalf("an older answer ending late: %s", f.body)
	}
	m := jsonObject(t, first.body)
	if s, _ := m["stream"].(string); s == "" || m["revision"] != float64(1) || first.etag != jsonContentETag(first.body) {
		t.Fatalf("first version: %s", first.body)
	}
	if f := v.settle(v.begin(), []byte(`{"sessions":["new"]}`)); f.etag != first.etag {
		t.Fatal("the same content keeps its version")
	}
	second := v.settle(v.begin(), []byte(`{"sessions":["old"]}`))
	if m2 := jsonObject(t, second.body); m2["stream"] != m["stream"] || m2["revision"] != float64(2) || m2["sessions"].([]any)[0] != "old" {
		t.Fatalf("next version: %s", second.body)
	}
}

// /api/external and /api/history: versioned for the page's header, each in a
// scope of its own, 304 under its version's ETag; the public lists without it.
func TestSessionListsOverHTTP(t *testing.T) {
	h := newTestAPIHub(t, "hub")
	externalCache.Lock()
	externalCache.snapshot.Store(&externalSnapshot{at: time.Now(), list: []*External{}, sources: map[string]string{sourceTerminal: sampleFresh}})
	externalCache.Unlock()
	t.Cleanup(forgetExternalSessions)
	history.Lock()
	prevList, prevLoaded := history.list, history.loaded
	history.list, history.loaded = []*Ended{{ID: "h1", Kind: "codex", Cwd: "/tmp/h", Session: "s1", Ended: time.Now().Add(-time.Hour)}}, true
	history.Unlock()
	t.Cleanup(func() {
		history.Lock()
		history.list, history.loaded = prevList, prevLoaded
		history.Unlock()
	})
	get := func(path string, versioned bool, inm string) (int, string, map[string]any) {
		t.Helper()
		resp, body := sessionsGET(t, h.http.URL+path, h.token, versioned, inm)
		if !variesBySessions(resp) {
			t.Fatalf("%s (header %v, If-None-Match %q): %d, Vary %v", path, versioned, inm, resp.StatusCode, resp.Header.Values("Vary"))
		}
		var m map[string]any
		if resp.StatusCode == http.StatusOK {
			m = jsonObject(t, body)
		}
		return resp.StatusCode, resp.Header.Get("ETag"), m
	}

	_, extTag, ext := get("/api/external", true, "")
	_, histTag, hist := get("/api/history", true, "")
	_, extListed := ext["sessions"]
	if !extListed || ext["sources"] == nil || ext["revision"] != float64(1) || ext["stream"] == nil ||
		len(hist["sessions"].([]any)) != 1 || hist["revision"] != float64(1) || hist["stream"] == nil || hist["stream"] == ext["stream"] {
		t.Fatalf("versioned lists: ext %v, hist %v", ext, hist)
	}
	for path, tag := range map[string]string{"/api/external": extTag, "/api/history": histTag} {
		if code, _, _ := get(path, true, tag); code != http.StatusNotModified {
			t.Fatalf("%s under its version's ETag: %d", path, code)
		}
		if code, _, m := get(path, false, ""); code != http.StatusOK || m["stream"] != nil || m["revision"] != nil {
			t.Fatalf("%s without the header: %d %v", path, code, m)
		}
	}

	history.Lock()
	history.list = append(history.list, &Ended{ID: "h2", Kind: "codex", Cwd: "/tmp/h", Session: "s2", Ended: time.Now()})
	history.Unlock()
	if code, _, m := get("/api/history", true, histTag); code != http.StatusOK || m["revision"] != float64(2) || m["stream"] != hist["stream"] {
		t.Fatalf("history moved: %d %v", code, m)
	}
	if code, _, _ := get("/api/external", true, extTag); code != http.StatusNotModified {
		t.Fatalf("external keeps its version as history moves: %d", code)
	}
}

// A page holds the exact base through its validator; any other reader gets
// the full list, even if it is only one version behind and doesn't opt in.
func TestSidebarListDelta(t *testing.T) {
	t.Parallel()
	var v listVersion
	row := func(id string) map[string]any {
		return map[string]any{"id": id, "title": strings.Repeat("read the history ", 8), "actions": map[string]any{"read": true}}
	}
	data := map[string]any{
		"sessions": []any{row("first"), row("b"), row("c"), row("last")},
		"archived": []any{}, "roots": []any{row("root")}, "pending": true,
	}
	get := func(tag string, delta bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set(sessionsHeader, "1")
		r.Header.Set("If-None-Match", tag)
		if delta {
			r.Header.Set(listDeltaHeader, "1")
		}
		w := httptest.NewRecorder()
		writeList(w, r, &v, func() any { return data })
		return w
	}
	tag := get("", false).Header().Get("ETag")
	changed := row("first")
	delete(changed, "actions")
	data["sessions"] = []any{row("last"), row("b"), row("c"), changed}
	data["archived"], data["pending"] = []any{row("d")}, false
	w := get("W/"+tag, true)
	d := jsonObject(t, w.Body.Bytes())
	want := map[string]any{
		"sessions": []any{[]any{float64(3), float64(1)}, []any{float64(1), float64(2)}, changed},
		"archived": []any{row("d")}, "pending": false,
	}
	if d["base"] != float64(1) || d["revision"] != float64(2) || !reflect.DeepEqual(d["patch"], want) || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("delta: %v, %s", w.Header(), w.Body)
	}
	next := w.Header().Get("ETag")
	if rec := get(next, true); rec.Code != 304 || rec.Body.Len() != 0 {
		t.Fatalf("validator after delta: %d %s", rec.Code, rec.Body)
	}
	if rec := get(tag, true); rec.Body.String() != w.Body.String() {
		t.Fatalf("a second tab with the same base: %s", rec.Body)
	}
	for _, rec := range []*httptest.ResponseRecorder{get(tag, false), get(tag+`, "another"`, true)} {
		full := jsonObject(t, rec.Body.Bytes())
		if stripWeakETagPrefix(next) != rec.Header().Get("ETag") || d["stream"] != full["stream"] || !reflect.DeepEqual(full["sessions"], data["sessions"]) {
			t.Fatalf("expected a full snapshot: %s", rec.Body)
		}
	}
	data["sessions"] = []any{row("b"), row("c")}
	if rec := get(tag, true); jsonObject(t, rec.Body.Bytes())["sessions"] == nil {
		t.Fatalf("skipped a revision: %s", rec.Body)
	}
	if rec := get(next, true); !strings.Contains(rec.Body.String(), `"sessions":[[1,2]]`) {
		t.Fatalf("removal: %s", rec.Body)
	}
}

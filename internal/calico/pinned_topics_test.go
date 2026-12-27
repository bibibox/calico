package calico

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

type topicPinTestEnv struct {
	dir string
	db  *sql.DB
	srv *Server
	sp  *Super
	mux *http.ServeMux
}

func newTopicPinTestEnv(t *testing.T) *topicPinTestEnv {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{token: "test-tok", home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	mux := http.NewServeMux()
	srv.superRoutes(mux)
	return &topicPinTestEnv{dir: dir, db: db, srv: srv, sp: sp, mux: mux}
}

func (e *topicPinTestEnv) call(method, path string, body any) *httptest.ResponseRecorder {
	var rd *bytes.Reader
	switch v := body.(type) {
	case nil:
		rd = bytes.NewReader(nil)
	case string:
		rd = bytes.NewReader([]byte(v))
	default:
		b, _ := json.Marshal(v)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Authorization", "Bearer test-tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func decodeTopicPinResp(t *testing.T, rec *httptest.ResponseRecorder) (ok bool, pinned bool, topic string, topics []string) {
	t.Helper()
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode raw response: %v (body=%s)", err, rec.Body.String())
	}
	if _, exists := raw["pinned_topics"]; !exists {
		t.Fatalf("response missing pinned_topics field: %s", rec.Body.String())
	}
	if raw["pinned_topics"] == nil {
		t.Fatalf("response pinned_topics must be JSON array, got null: %s", rec.Body.String())
	}
	var out struct {
		OK           bool     `json:"ok"`
		Pinned       bool     `json:"pinned"`
		Topic        string   `json:"topic"`
		PinnedTopics []string `json:"pinned_topics"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response struct: %v", err)
	}
	return out.OK, out.Pinned, out.Topic, out.PinnedTopics
}

func assertJSONArrayField(t *testing.T, body []byte, field string, want []string) {
	t.Helper()
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("unmarshal raw JSON: %v (body=%s)", err, string(body))
	}
	val, ok := raw[field]
	if !ok {
		t.Fatalf("JSON missing field %q: %s", field, string(body))
	}
	arr, ok := val.([]any)
	if !ok {
		t.Fatalf("JSON field %q = %T (%v), want JSON array", field, val, val)
	}
	got := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("JSON field %q element = %T, want string", field, item)
		}
		got = append(got, s)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("JSON field %q = %v, want %v", field, got, want)
	}
}

func TestPinnedTopicsEmptyJSONContract(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)

	supRec := env.call(http.MethodGet, "/api/super", nil)
	if supRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super = %d: %s", supRec.Code, supRec.Body.String())
	}
	assertJSONArrayField(t, supRec.Body.Bytes(), "pinned_topics", []string{})

	nbRec := env.call(http.MethodGet, "/api/super/notebook", nil)
	if nbRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/notebook = %d: %s", nbRec.Code, nbRec.Body.String())
	}
	assertJSONArrayField(t, nbRec.Body.Bytes(), "pinned_topics", []string{})
}

func TestPinnedTopicsPinUnpinToggleIdempotentAndOrder(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)

	ch, unsub := env.sp.subscribe()
	defer unsub()
	drainSub := func() {
		for {
			select {
			case <-ch:
			default:
				return
			}
		}
	}
	expectSubFired := func(desc string) {
		t.Helper()
		select {
		case <-ch:
		default:
			t.Fatalf("%s: expected SSE subscriber notification", desc)
		}
	}
	expectSubQuiet := func(desc string) {
		t.Helper()
		select {
		case <-ch:
			t.Fatalf("%s: unexpected SSE subscriber notification on no-op/error", desc)
		default:
		}
	}

	// Validation: empty, whitespace-only, and malformed JSON return 400 without side effects.
	for _, tc := range []struct {
		name string
		body any
	}{
		{"empty", map[string]any{"topic": ""}},
		{"whitespace", map[string]any{"topic": "  \t\n  ", "pinned": true}},
		{"malformed", "{bad-json"},
	} {
		drainSub()
		rec := env.call(http.MethodPost, "/api/super/topics/pin", tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400 (body=%s)", tc.name, rec.Code, rec.Body.String())
		}
		expectSubQuiet(tc.name)
	}

	// Explicit pin=true preserves pin order and trims outer whitespace.
	drainSub()
	rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Alpha", "pinned": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("pin Alpha status = %d: %s", rec.Code, rec.Body.String())
	}
	ok, pinned, topic, list := decodeTopicPinResp(t, rec)
	if !ok || !pinned || topic != "Alpha" || !slices.Equal(list, []string{"Alpha"}) {
		t.Fatalf("pin Alpha resp = ok:%v pinned:%v topic:%q list:%v", ok, pinned, topic, list)
	}
	expectSubFired("pin Alpha")

	rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "  Beta  ", "pinned": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("pin Beta status = %d", rec.Code)
	}
	_, pinned, topic, list = decodeTopicPinResp(t, rec)
	if !pinned || topic != "Beta" || !slices.Equal(list, []string{"Alpha", "Beta"}) {
		t.Fatalf("pin Beta resp = pinned:%v topic:%q list:%v", pinned, topic, list)
	}
	expectSubFired("pin Beta")

	rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Gamma", "pinned": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("pin Gamma status = %d", rec.Code)
	}
	_, _, _, list = decodeTopicPinResp(t, rec)
	if !slices.Equal(list, []string{"Alpha", "Beta", "Gamma"}) {
		t.Fatalf("pin Gamma list = %v, want [Alpha Beta Gamma]", list)
	}
	expectSubFired("pin Gamma")

	// Duplicate pin=true is idempotent: preserves original order, adds no duplicates, and stays quiet on SSE.
	drainSub()
	for _, dup := range []string{"Beta", "  Alpha  "} {
		rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": dup, "pinned": true})
		if rec.Code != http.StatusOK {
			t.Fatalf("duplicate pin %q status = %d", dup, rec.Code)
		}
		_, pinned, _, list = decodeTopicPinResp(t, rec)
		if !pinned || !slices.Equal(list, []string{"Alpha", "Beta", "Gamma"}) {
			t.Fatalf("duplicate pin %q = pinned:%v list:%v", dup, pinned, list)
		}
		expectSubQuiet("duplicate pin " + dup)
	}

	// Both /api/super and /api/super/notebook reflect the pinned topics stably.
	assertJSONArrayField(t, env.call(http.MethodGet, "/api/super", nil).Body.Bytes(), "pinned_topics", []string{"Alpha", "Beta", "Gamma"})
	assertJSONArrayField(t, env.call(http.MethodGet, "/api/super/notebook", nil).Body.Bytes(), "pinned_topics", []string{"Alpha", "Beta", "Gamma"})

	// Explicit unpin=false removes only the target topic and keeps remaining order.
	drainSub()
	rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Beta", "pinned": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("unpin Beta status = %d", rec.Code)
	}
	_, pinned, _, list = decodeTopicPinResp(t, rec)
	if pinned || !slices.Equal(list, []string{"Alpha", "Gamma"}) {
		t.Fatalf("unpin Beta = pinned:%v list:%v", pinned, list)
	}
	expectSubFired("unpin Beta")

	// Repeat unpin=false is idempotent and quiet.
	drainSub()
	rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Beta", "pinned": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("repeat unpin Beta status = %d", rec.Code)
	}
	_, pinned, _, list = decodeTopicPinResp(t, rec)
	if pinned || !slices.Equal(list, []string{"Alpha", "Gamma"}) {
		t.Fatalf("repeat unpin Beta = pinned:%v list:%v", pinned, list)
	}
	expectSubQuiet("repeat unpin Beta")

	// Omitting pinned toggles ON (appending to tail) and then toggles OFF.
	drainSub()
	rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Beta"})
	if rec.Code != http.StatusOK {
		t.Fatalf("toggle on Beta status = %d", rec.Code)
	}
	_, pinned, _, list = decodeTopicPinResp(t, rec)
	if !pinned || !slices.Equal(list, []string{"Alpha", "Gamma", "Beta"}) {
		t.Fatalf("toggle on Beta = pinned:%v list:%v", pinned, list)
	}
	expectSubFired("toggle on Beta")

	rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "  Alpha  "})
	if rec.Code != http.StatusOK {
		t.Fatalf("toggle off Alpha status = %d", rec.Code)
	}
	_, pinned, topic, list = decodeTopicPinResp(t, rec)
	if pinned || topic != "Alpha" || !slices.Equal(list, []string{"Gamma", "Beta"}) {
		t.Fatalf("toggle off Alpha = pinned:%v topic:%q list:%v", pinned, topic, list)
	}
	expectSubFired("toggle off Alpha")

	// Clear remaining topics via toggle and verify JSON empty array [].
	env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Gamma"})
	rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Beta"})
	_, pinned, _, list = decodeTopicPinResp(t, rec)
	if pinned || len(list) != 0 {
		t.Fatalf("cleared list = pinned:%v list:%v, want empty", pinned, list)
	}
	assertJSONArrayField(t, env.call(http.MethodGet, "/api/super", nil).Body.Bytes(), "pinned_topics", []string{})
	assertJSONArrayField(t, env.call(http.MethodGet, "/api/super/notebook", nil).Body.Bytes(), "pinned_topics", []string{})
}

func TestPinnedTopicsCapTruncationAndSQLiteNormalization(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)

	const total = maxPinnedTopics + 5
	for i := 1; i <= total; i++ {
		name := fmt.Sprintf("topic-%02d", i)
		rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": name, "pinned": true})
		if rec.Code != http.StatusOK {
			t.Fatalf("pin %s status = %d: %s", name, rec.Code, rec.Body.String())
		}
	}

	want := make([]string, 0, maxPinnedTopics)
	for i := total - maxPinnedTopics + 1; i <= total; i++ {
		want = append(want, fmt.Sprintf("topic-%02d", i))
	}
	assertJSONArrayField(t, env.call(http.MethodGet, "/api/super", nil).Body.Bytes(), "pinned_topics", want)
	assertJSONArrayField(t, env.call(http.MethodGet, "/api/super/notebook", nil).Body.Bytes(), "pinned_topics", want)

	// State.trim also enforces maxPinnedTopics while retaining the newest tail.
	st := defaultState(env.dir)
	for i := 1; i <= total; i++ {
		st.PinnedTopics = append(st.PinnedTopics, fmt.Sprintf("topic-%02d", i))
	}
	st.trim()
	if !slices.Equal(st.PinnedTopics, want) {
		t.Fatalf("State.trim() pinned_topics = %v, want %v", st.PinnedTopics, want)
	}

	// Dirty kv["pinned_topics"] in SQLite (blanks, outer spaces, duplicates, >cap) is normalized on loadState.
	dirty := []string{"", "   ", "  dup  ", "dup"}
	for i := 1; i <= maxPinnedTopics+3; i++ {
		dirty = append(dirty, fmt.Sprintf("  keep-%02d ", i))
	}
	dirty = append(dirty, "keep-05") // duplicate must not shift order or count twice
	raw, _ := json.Marshal(dirty)
	if _, err := env.db.Exec(`INSERT INTO kv(k,v) VALUES('pinned_topics',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, string(raw)); err != nil {
		t.Fatal(err)
	}
	reloaded, err := loadState(env.db, env.dir)
	if err != nil {
		t.Fatal(err)
	}
	// Unique sequence before cap: dup, keep-01..keep-53 (54 items) -> last 50 are keep-04..keep-53.
	wantLoaded := make([]string, 0, maxPinnedTopics)
	for i := 4; i <= maxPinnedTopics+3; i++ {
		wantLoaded = append(wantLoaded, fmt.Sprintf("keep-%02d", i))
	}
	if !slices.Equal(reloaded.PinnedTopics, wantLoaded) {
		t.Fatalf("normalized reload pinned_topics = %v, want %v", reloaded.PinnedTopics, wantLoaded)
	}

	// Malformed JSON in kv["pinned_topics"] degrades safely to empty without failing loadState.
	if _, err := env.db.Exec(`INSERT INTO kv(k,v) VALUES('pinned_topics',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, "{corrupt"); err != nil {
		t.Fatal(err)
	}
	reloadedBad, err := loadState(env.db, env.dir)
	if err != nil {
		t.Fatalf("loadState with corrupt pinned_topics: %v", err)
	}
	if len(reloadedBad.PinnedTopics) != 0 {
		t.Fatalf("corrupt pinned_topics = %v, want empty", reloadedBad.PinnedTopics)
	}
}

func TestPinnedTopicsPersistenceAcrossRestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "herd.db")

	newEnvFromPath := func() (*topicPinTestEnv, func()) {
		db, err := openDB(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		st, err := loadState(db, dir)
		if err != nil {
			db.Close()
			t.Fatal(err)
		}
		srv := &Server{token: "test-tok", home: dir, web: fstest.MapFS{}}
		sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
		srv.sup = sp
		mux := http.NewServeMux()
		srv.superRoutes(mux)
		return &topicPinTestEnv{dir: dir, db: db, srv: srv, sp: sp, mux: mux}, func() { db.Close() }
	}

	env1, close1 := newEnvFromPath()
	for _, tp := range []string{"Design", "Release", "Metrics"} {
		if rec := env1.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": tp, "pinned": true}); rec.Code != http.StatusOK {
			close1()
			t.Fatalf("pin %s = %d", tp, rec.Code)
		}
	}
	if rec := env1.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Release", "pinned": false}); rec.Code != http.StatusOK {
		close1()
		t.Fatalf("unpin Release = %d", rec.Code)
	}
	close1()

	// Reopen DB from disk into a brand-new Hub instance.
	env2, close2 := newEnvFromPath()
	want := []string{"Design", "Metrics"}
	if !slices.Equal(env2.sp.st.PinnedTopics, want) {
		close2()
		t.Fatalf("reloaded State.PinnedTopics = %v, want %v", env2.sp.st.PinnedTopics, want)
	}
	assertJSONArrayField(t, env2.call(http.MethodGet, "/api/super", nil).Body.Bytes(), "pinned_topics", want)
	assertJSONArrayField(t, env2.call(http.MethodGet, "/api/super/notebook", nil).Body.Bytes(), "pinned_topics", want)

	// Unpin everything on restarted Hub, then restart again to verify deletion sticks.
	for _, tp := range want {
		if rec := env2.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": tp, "pinned": false}); rec.Code != http.StatusOK {
			close2()
			t.Fatalf("unpin %s = %d", tp, rec.Code)
		}
	}
	close2()

	env3, close3 := newEnvFromPath()
	defer close3()
	assertJSONArrayField(t, env3.call(http.MethodGet, "/api/super", nil).Body.Bytes(), "pinned_topics", []string{})
	assertJSONArrayField(t, env3.call(http.MethodGet, "/api/super/notebook", nil).Body.Bytes(), "pinned_topics", []string{})
}

func TestPinnedTopicsSSEBroadcast(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	// Use a long poll interval so updates can only arrive via immediate SSE broadcast.
	env.srv.broadcaster().pollInterval = 10 * time.Second

	ts := httptest.NewServer(env.mux)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/super/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test-tok")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/super/events = %d", resp.StatusCode)
	}

	type sseMsg struct {
		id    string
		event string
		data  string
	}
	events := make(chan sseMsg, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		var cur sseMsg
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if cur.event != "" || cur.data != "" {
					events <- cur
					cur = sseMsg{}
				}
			case strings.HasPrefix(line, "id: "):
				cur.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				cur.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				cur.data = strings.TrimPrefix(line, "data: ")
			}
		}
		close(events)
	}()

	waitSuperTopics := func(want []string) string {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case msg, ok := <-events:
				if !ok {
					t.Fatalf("SSE stream closed before receiving pinned_topics=%v", want)
				}
				if msg.event != "super" {
					continue
				}
				var sv superView
				if err := json.Unmarshal([]byte(msg.data), &sv); err != nil {
					t.Fatalf("unmarshal SSE super payload: %v", err)
				}
				if slices.Equal(sv.PinnedTopics, want) {
					return msg.id
				}
			case <-deadline:
				t.Fatalf("timed out waiting for SSE super event with pinned_topics=%v", want)
			}
		}
	}

	// 1) Initial SSE snapshot reports empty pinned_topics [].
	id0 := waitSuperTopics([]string{})

	// 2) Pinning a topic immediately triggers an SSE broadcast with the new list and ETag.
	if rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Launch Checklist", "pinned": true}); rec.Code != http.StatusOK {
		t.Fatalf("pin status = %d: %s", rec.Code, rec.Body.String())
	}
	id1 := waitSuperTopics([]string{"Launch Checklist"})
	if id1 == "" || id1 == id0 {
		t.Fatalf("expected SSE ETag to advance on pin: id0=%q id1=%q", id0, id1)
	}

	// 3) Toggling it off immediately triggers an SSE broadcast returning to [].
	if rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Launch Checklist"}); rec.Code != http.StatusOK {
		t.Fatalf("toggle off status = %d: %s", rec.Code, rec.Body.String())
	}
	id2 := waitSuperTopics([]string{})
	if id2 == "" || id2 == id1 {
		t.Fatalf("expected SSE ETag to advance on unpin: id1=%q id2=%q", id1, id2)
	}
}

func TestPinnedTopicsCaseInsensitiveMatchAndDedup(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)

	ch, unsub := env.sp.subscribe()
	defer unsub()
	drainSub := func() {
		for {
			select {
			case <-ch:
			default:
				return
			}
		}
	}
	expectSubQuiet := func(desc string) {
		t.Helper()
		select {
		case <-ch:
			t.Fatalf("%s: unexpected SSE notification", desc)
		default:
		}
	}
	expectSubFired := func(desc string) {
		t.Helper()
		select {
		case <-ch:
		default:
			t.Fatalf("%s: expected SSE notification", desc)
		}
	}

	// Pin "Example", then retry with different casing — must deduplicate idempotently without SSE.
	drainSub()
	rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Example", "pinned": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("pin Example status = %d: %s", rec.Code, rec.Body.String())
	}
	_, pinned, _, list := decodeTopicPinResp(t, rec)
	if !pinned || !slices.Equal(list, []string{"Example"}) {
		t.Fatalf("pin Example = pinned:%v list:%v", pinned, list)
	}
	expectSubFired("pin Example")

	drainSub()
	for _, variant := range []string{"example", "  EXAMPLE  ", "eXaMpLe"} {
		rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": variant, "pinned": true})
		if rec.Code != http.StatusOK {
			t.Fatalf("duplicate pin %q status = %d", variant, rec.Code)
		}
		_, pinned, _, list = decodeTopicPinResp(t, rec)
		if !pinned || !slices.Equal(list, []string{"Example"}) {
			t.Fatalf("duplicate pin %q = pinned:%v list:%v, want [Example]", variant, pinned, list)
		}
		expectSubQuiet("duplicate case variant " + variant)
	}

	// Unpin using lowercase "example" removes "Example".
	drainSub()
	rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "example", "pinned": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("unpin example status = %d: %s", rec.Code, rec.Body.String())
	}
	_, pinned, _, list = decodeTopicPinResp(t, rec)
	if pinned || len(list) != 0 {
		t.Fatalf("unpin example = pinned:%v list:%v, want empty", pinned, list)
	}
	expectSubFired("unpin example")
	assertJSONArrayField(t, env.call(http.MethodGet, "/api/super", nil).Body.Bytes(), "pinned_topics", []string{})

	// Toggle on "Example", then toggle off with "EXAMPLE".
	rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Example"})
	if rec.Code != http.StatusOK {
		t.Fatalf("toggle on Example = %d", rec.Code)
	}
	rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "  EXAMPLE  "})
	if rec.Code != http.StatusOK {
		t.Fatalf("toggle off EXAMPLE = %d", rec.Code)
	}
	_, pinned, _, list = decodeTopicPinResp(t, rec)
	if pinned || len(list) != 0 {
		t.Fatalf("toggle off EXAMPLE = pinned:%v list:%v, want empty", pinned, list)
	}

	// Dirty state with multiple case-equivalent entries removes all variants on unpin and normalizes on reload.
	env.sp.mu.Lock()
	env.sp.st.PinnedTopics = []string{"Example", "example", "EXAMPLE", "Beta", "  beta "}
	env.sp.mu.Unlock()

	rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "eXaMpLe", "pinned": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("unpin dirty case variants status = %d: %s", rec.Code, rec.Body.String())
	}
	_, pinned, _, list = decodeTopicPinResp(t, rec)
	if pinned || !slices.Equal(list, []string{"Beta"}) {
		t.Fatalf("after unpinning dirty variants = pinned:%v list:%v, want [Beta]", pinned, list)
	}
	reloaded, err := loadState(env.db, env.dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reloaded.PinnedTopics, []string{"Beta"}) {
		t.Fatalf("reloaded pinned_topics = %v, want [Beta]", reloaded.PinnedTopics)
	}
}

func TestPinnedTopicsSaveFailureRollsBackNoSSEAndReturns500(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	env.srv.broadcaster().pollInterval = 10 * time.Second

	// Seed one persisted pinned topic before injecting save failures.
	if rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Existing", "pinned": true}); rec.Code != http.StatusOK {
		t.Fatalf("seed pin Existing = %d: %s", rec.Code, rec.Body.String())
	}

	// Open a live SSE stream and drain its initial snapshot.
	ts := httptest.NewServer(env.mux)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/super/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test-tok")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	sseTopics := make(chan []string, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		var event, data string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if event == "super" && data != "" {
					var sv superView
					if err := json.Unmarshal([]byte(data), &sv); err == nil {
						sseTopics <- sv.PinnedTopics
					}
				}
				event, data = "", ""
			case strings.HasPrefix(line, "event: "):
				event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				data = strings.TrimPrefix(line, "data: ")
			}
		}
		close(sseTopics)
	}()

	select {
	case initial := <-sseTopics:
		if !slices.Equal(initial, []string{"Existing"}) {
			t.Fatalf("initial SSE pinned_topics = %v, want [Existing]", initial)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial SSE snapshot")
	}

	subCh, unsub := env.sp.subscribe()
	defer unsub()
	sseGenBefore := env.sp.sseGeneration()

	// Inject SQLite save error on pin and unpin.
	env.sp.mu.Lock()
	env.sp.flushSaveFn = func(db *sql.DB, st *State, deletedTimers []string, cache *flushCache) (map[string]string, error) {
		return nil, errors.New("simulated sqlite write failure")
	}
	env.sp.mu.Unlock()

	rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "ShouldFail", "pinned": true})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("failed pin status = %d, want 500 (body=%s)", rec.Code, rec.Body.String())
	}

	recUnpin := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "existing", "pinned": false})
	if recUnpin.Code != http.StatusInternalServerError {
		t.Fatalf("failed unpin status = %d, want 500 (body=%s)", recUnpin.Code, recUnpin.Body.String())
	}

	// In-memory state, HTTP views, SQLite, and SSE must all remain at ["Existing"].
	env.sp.mu.Lock()
	gotMem := slices.Clone(env.sp.st.PinnedTopics)
	env.sp.mu.Unlock()
	if !slices.Equal(gotMem, []string{"Existing"}) {
		t.Fatalf("in-memory pinned_topics after save failure = %v, want [Existing]", gotMem)
	}
	assertJSONArrayField(t, env.call(http.MethodGet, "/api/super", nil).Body.Bytes(), "pinned_topics", []string{"Existing"})
	assertJSONArrayField(t, env.call(http.MethodGet, "/api/super/notebook", nil).Body.Bytes(), "pinned_topics", []string{"Existing"})

	if gotGen := env.sp.sseGeneration(); gotGen != sseGenBefore {
		t.Fatalf("sseGeneration advanced on failed save: before=%d after=%d", sseGenBefore, gotGen)
	}
	select {
	case <-subCh:
		t.Fatal("subscriber unexpectedly notified after save failure")
	default:
	}
	select {
	case got := <-sseTopics:
		t.Fatalf("unexpected SSE super event emitted after save failure: %v", got)
	case <-time.After(120 * time.Millisecond):
	}

	reloaded, err := loadState(env.db, env.dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reloaded.PinnedTopics, []string{"Existing"}) {
		t.Fatalf("reloaded SQLite pinned_topics after save failure = %v, want [Existing]", reloaded.PinnedTopics)
	}

	// Verify Super.mu is NOT held during SQLite I/O and that recovery succeeds once save works again.
	entered := make(chan struct{})
	release := make(chan struct{})
	env.sp.mu.Lock()
	env.sp.flushSaveFn = func(db *sql.DB, st *State, deletedTimers []string, cache *flushCache) (map[string]string, error) {
		close(entered)
		<-release
		return saveStateCachedWithSearchDelta(db, st, deletedTimers, cache)
	}
	env.sp.mu.Unlock()

	pinRespCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		pinRespCh <- env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Recovered", "pinned": true})
	}()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for PinTopic save hook")
	}

	// Concurrent GET /api/super must stay unblocked while DB write is in progress
	// and must not leak the uncommitted pinned topic before commit.
	readDone := make(chan []byte, 1)
	go func() {
		readDone <- env.call(http.MethodGet, "/api/super", nil).Body.Bytes()
	}()
	select {
	case body := <-readDone:
		assertJSONArrayField(t, body, "pinned_topics", []string{"Existing"})
	case <-time.After(500 * time.Millisecond):
		t.Fatal("GET /api/super blocked while PinTopic was waiting on SQLite I/O")
	}

	close(release)
	select {
	case recOK := <-pinRespCh:
		if recOK.Code != http.StatusOK {
			t.Fatalf("recovered pin status = %d: %s", recOK.Code, recOK.Body.String())
		}
		_, pinned, _, list := decodeTopicPinResp(t, recOK)
		if !pinned || !slices.Equal(list, []string{"Existing", "Recovered"}) {
			t.Fatalf("recovered pin resp = pinned:%v list:%v", pinned, list)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for recovered PinTopic response")
	}

	select {
	case got := <-sseTopics:
		if !slices.Equal(got, []string{"Existing", "Recovered"}) {
			t.Fatalf("SSE after recovered pin = %v, want [Existing Recovered]", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE broadcast after recovered pin")
	}
}

func TestPinnedTopicsSurviveHistoryPruningAndCap(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	env := newTopicPinTestEnv(t)
	env.sp.nowFn = func() time.Time { return now }

	entries := make([]*Entry, 0, 320)
	seq := 0
	nextID := func() string {
		seq++
		return fmt.Sprintf("e%d", seq)
	}

	// 1) Very old historical topic (>48h ago, far outside the last-200 entry tail).
	oldRoot := nextID()
	entries = append(entries,
		&Entry{ID: oldRoot, Role: "user", Thread: mainThread, Topic: "Legacy Migration", Text: "Plan legacy migration", At: now.Add(-72 * time.Hour)},
		&Entry{ID: nextID(), Role: "calico", Thread: mainThread, Topic: "Legacy Migration", Text: "Drafted migration steps", At: now.Add(-71 * time.Hour), Re: &Quote{Entry: oldRoot, Who: "you", Text: "Plan legacy migration"}},
		&Entry{ID: nextID(), Role: "calico", Thread: mainThread, Topic: "Legacy Migration", Text: "Migration archived", At: now.Add(-70 * time.Hour), Re: &Quote{Entry: oldRoot, Who: "you", Text: "Plan legacy migration"}},
	)

	// 2) 35 recent off-window topics (within 24h) to exercise the full projection.
	for i := 1; i <= 35; i++ {
		tp := fmt.Sprintf("Recent-%02d", i)
		rid := nextID()
		baseAt := now.Add(-time.Duration(36-i) * 15 * time.Minute)
		entries = append(entries,
			&Entry{ID: rid, Role: "user", Thread: mainThread, Topic: tp, Text: "Start " + tp, At: baseAt},
			&Entry{ID: nextID(), Role: "calico", Thread: mainThread, Topic: tp, Text: "Update " + tp, At: baseAt.Add(time.Minute), Re: &Quote{Entry: rid, Who: "you", Text: "Start " + tp}},
			&Entry{ID: nextID(), Role: "calico", Thread: mainThread, Topic: tp, Text: "Done " + tp, At: baseAt.Add(2 * time.Minute), Re: &Quote{Entry: rid, Who: "you", Text: "Start " + tp}},
		)
	}

	// 3) 210 recent filler messages so Legacy Migration is before both cutStart and old200Floor.
	for i := 1; i <= 210; i++ {
		role := "user"
		if i%2 == 0 {
			role = "calico"
		}
		entries = append(entries, &Entry{
			ID:     nextID(),
			Role:   role,
			Thread: mainThread,
			Text:   fmt.Sprintf("Filler #%d", i),
			At:     now.Add(-time.Duration(211-i) * time.Second),
		})
	}

	env.sp.mu.Lock()
	env.sp.st.Entries = entries
	env.sp.st.Seq = seq
	env.sp.mu.Unlock()

	getSuperTopics := func() []SuperTopicView {
		t.Helper()
		rec := env.call(http.MethodGet, "/api/super", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/super = %d: %s", rec.Code, rec.Body.String())
		}
		var sv superView
		if err := json.Unmarshal(rec.Body.Bytes(), &sv); err != nil {
			t.Fatalf("decode superView: %v", err)
		}
		return sv.Topics
	}
	hasTopic := func(views []SuperTopicView, name string) bool {
		for _, v := range views {
			if strings.EqualFold(v.Topic, name) {
				return true
			}
		}
		return false
	}

	// The browser owns its display budget. The snapshot still carries the
	// recent conversations for navigation and sorting.
	before := getSuperTopics()
	if hasTopic(before, "Legacy Migration") || !hasTopic(before, "Recent-01") || !hasTopic(before, "Recent-35") {
		t.Fatal("expected recent topics and no expired unpinned topic")
	}
	// Pin both using mismatched casing + outer whitespace.
	for _, pt := range []string{"  legacy migration ", "recent-01"} {
		if rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": pt, "pinned": true}); rec.Code != http.StatusOK {
			t.Fatalf("pin %q status = %d: %s", pt, rec.Code, rec.Body.String())
		}
	}

	assertPinned := func(views []SuperTopicView, name string) {
		t.Helper()
		if !slices.ContainsFunc(views, func(v SuperTopicView) bool { return v.Topic == name && v.Pinned }) {
			t.Fatalf("missing pin for %q in Topics", name)
		}
	}
	afterPin := getSuperTopics()
	assertPinned(afterPin, "Legacy Migration")
	assertPinned(afterPin, "Recent-01")

	// When more than 30 topics are pinned, every pinned historical topic still survives.
	for i := 2; i <= 32; i++ {
		tp := fmt.Sprintf("recent-%02d", i)
		if rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": tp, "pinned": true}); rec.Code != http.StatusOK {
			t.Fatalf("pin %q status = %d", tp, rec.Code)
		}
	}
	afterMany := getSuperTopics()
	assertPinned(afterMany, "Legacy Migration")
	for i := 1; i <= 32; i++ {
		assertPinned(afterMany, fmt.Sprintf("Recent-%02d", i))
	}

	// Unpinning Legacy Migration (case-insensitively) invalidates cache and drops it again.
	if rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "LEGACY MIGRATION", "pinned": false}); rec.Code != http.StatusOK {
		t.Fatalf("unpin LEGACY MIGRATION = %d", rec.Code)
	}
	afterUnpin := getSuperTopics()
	if hasTopic(afterUnpin, "Legacy Migration") {
		t.Fatalf("expected unpinned Legacy Migration to be pruned again")
	}
}

func TestPinnedTopicsLegacyPrefixAutoHealingAndDedup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "herd.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Seed SQLite with polluted legacy prefixes written before upgrade.
	polluted := []string{
		"t:血缘v2技术方案",
		"T:Alpha",
		"topic:alpha",
		"Alpha",
		"r:e123",
		"R:e456",
		"root:e789",
		"task:tk1",
		"worker:wk1",
		"t:   ",
		"  topic:Beta  ",
	}
	raw, _ := json.Marshal(polluted)
	if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES('pinned_topics',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, string(raw)); err != nil {
		t.Fatal(err)
	}

	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	wantHealed := []string{"血缘v2技术方案", "Alpha", "Beta"}
	if !slices.Equal(st.PinnedTopics, wantHealed) {
		t.Fatalf("loadState healed pinned_topics = %v, want %v", st.PinnedTopics, wantHealed)
	}

	// Verify SQLite kv['pinned_topics'] was self-healed on disk too.
	var storedRaw string
	if err := db.QueryRow(`SELECT v FROM kv WHERE k='pinned_topics'`).Scan(&storedRaw); err != nil {
		t.Fatal(err)
	}
	var stored []string
	if err := json.Unmarshal([]byte(storedRaw), &stored); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stored, wantHealed) {
		t.Fatalf("persisted self-healed kv pinned_topics = %v, want %v", stored, wantHealed)
	}

	srv := &Server{token: "test-tok", home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	mux := http.NewServeMux()
	srv.superRoutes(mux)
	env := &topicPinTestEnv{dir: dir, db: db, srv: srv, sp: sp, mux: mux}

	assertJSONArrayField(t, env.call(http.MethodGet, "/api/super", nil).Body.Bytes(), "pinned_topics", wantHealed)
	assertJSONArrayField(t, env.call(http.MethodGet, "/api/super/notebook", nil).Body.Bytes(), "pinned_topics", wantHealed)

	// Invalid legacy key-only prefixes are rejected with 400.
	for _, bad := range []string{"r:e123", "R:e456", "root:e789", "task:tk1", "worker:wk1", "t:  ", "topic:"} {
		rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": bad, "pinned": true})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("pin %q status = %d, want 400 (body=%s)", bad, rec.Code, rec.Body.String())
		}
	}

	// Pinning with legacy t: prefix strips prefix cleanly before persisting.
	rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "t:Gamma", "pinned": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("pin t:Gamma status = %d: %s", rec.Code, rec.Body.String())
	}
	ok, pinned, topic, list := decodeTopicPinResp(t, rec)
	if !ok || !pinned || topic != "Gamma" || !slices.Equal(list, []string{"血缘v2技术方案", "Alpha", "Beta", "Gamma"}) {
		t.Fatalf("pin t:Gamma = ok:%v pinned:%v topic:%q list:%v", ok, pinned, topic, list)
	}

	// Unpinning with legacy T: prefix matches and removes the clean topic.
	rec = env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "T:血缘v2技术方案", "pinned": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("unpin T:血缘v2技术方案 status = %d: %s", rec.Code, rec.Body.String())
	}
	_, pinned, topic, list = decodeTopicPinResp(t, rec)
	if pinned || topic != "血缘v2技术方案" || !slices.Equal(list, []string{"Alpha", "Beta", "Gamma"}) {
		t.Fatalf("unpin T:血缘v2技术方案 = pinned:%v topic:%q list:%v", pinned, topic, list)
	}
}

func TestPinnedTopicsReorderPersistence(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)

	for _, tp := range []string{"Alpha", "Beta", "Gamma", "Delta", "Epsilon"} {
		rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": tp, "pinned": true})
		if rec.Code != http.StatusOK {
			t.Fatalf("pin %s status = %d: %s", tp, rec.Code, rec.Body.String())
		}
	}

	// Reorder visible subset (plus an unknown topic which must be ignored); unlisted "Epsilon" stays at tail.
	rec := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{
		"order": []string{"Gamma", "Alpha", "UnknownTopic", "Delta", "Beta"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("reorder status = %d: %s", rec.Code, rec.Body.String())
	}
	want := []string{"Gamma", "Alpha", "Delta", "Beta", "Epsilon"}
	assertJSONArrayField(t, rec.Body.Bytes(), "pinned_topics", want)
	assertJSONArrayField(t, env.call(http.MethodGet, "/api/super", nil).Body.Bytes(), "pinned_topics", want)

	// Reload from SQLite and verify exact persisted order survives restart.
	reloaded, err := loadState(env.db, env.dir)
	if err != nil {
		t.Fatalf("loadState after reorder: %v", err)
	}
	if !slices.Equal(reloaded.PinnedTopics, want) {
		t.Fatalf("reloaded pinned_topics = %v, want %v", reloaded.PinnedTopics, want)
	}

	// Empty body (neither topic nor order) still returns 400.
	bad := env.call(http.MethodPost, "/api/super/topics/pin", map[string]any{})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("empty pin body status = %d, want 400", bad.Code)
	}
}

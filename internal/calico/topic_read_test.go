package calico

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

// newTopicReadEnv has topics A (e1, Calico's reply e2) and B (e3, card e4).
func newTopicReadEnv(t *testing.T) *topicPinTestEnv {
	t.Helper()
	env := newTopicPinTestEnv(t)
	sp, now := env.sp, time.Now()
	add := func(role, topic, re string, opts ...string) {
		e := &Entry{ID: sp.st.nextID("e"), Thread: mainThread, Role: role, Topic: topic, Text: role + " " + topic, Options: opts, At: now.Add(-time.Hour)}
		if re != "" {
			e.Re = &Quote{Entry: re, Who: "你"}
		}
		sp.st.Entries = append(sp.st.Entries, e)
	}
	add("user", "A", "")
	add("calico", "A", "e1")
	add("user", "B", "")
	add("calico", "B", "e3", "yes", "no")
	sp.dirty = true
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	return env
}

func (env *topicPinTestEnv) read(t *testing.T, body map[string]any) chatReadView {
	t.Helper()
	rec := env.call("POST", "/api/chat/read", body)
	var view chatReadView
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &view) != nil {
		t.Fatalf("read %v = %d: %s", body, rec.Code, rec.Body.String())
	}
	return view
}

// dots are the topics /api/super shows unread, by name or else title.
func (env *topicPinTestEnv) dots(t *testing.T) string {
	t.Helper()
	var view struct{ Topics []SuperTopicView }
	rec := env.call("GET", "/api/super", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, g := range view.Topics {
		if g.Unread {
			out = append(out, firstNonEmpty(g.Topic, g.Title))
		}
	}
	slices.Sort(out)
	return fmt.Sprint(out)
}

// restart goes on with what SQLite kept.
func (env *topicPinTestEnv) restart(t *testing.T) {
	t.Helper()
	st, err := loadState(env.db, env.dir)
	if err != nil {
		t.Fatal(err)
	}
	env.sp.mu.Lock()
	env.sp.st, env.sp.saved = st, nil
	env.sp.dirtyGen++
	env.sp.broadcastSSELocked()
	env.sp.mu.Unlock()
}

func (env *topicPinTestEnv) wantDots(t *testing.T, step, want string) {
	t.Helper()
	if got := env.dots(t); got != want {
		t.Fatalf("%s: unread %s, want %s", step, got, want)
	}
	env.restart(t)
	if got := env.dots(t); got != want {
		t.Fatalf("%s, after a restart: unread %s, want %s", step, got, want)
	}
}

// The timeline and every topic are read apart, by whatever a page or a human
// write reports, also across a restart.
func TestTopicReadsLeaveOtherTopicsUnread(t *testing.T) {
	t.Parallel()
	env := newTopicReadEnv(t)
	env.wantDots(t, "never read", "[]")
	env.read(t, map[string]any{"entry_id": "e1"})
	env.wantDots(t, "read up to e1", "[A B]")

	view := env.read(t, map[string]any{"entry_id": "e4", "timeline_only": true})
	if view.LastReadEntryID != "e4" || view.TopicReadFloor != "e1" || len(view.TopicReadCursors) != 0 {
		t.Fatalf("timeline read = %+v, want its cursor alone at e4", view)
	}
	env.wantDots(t, "timeline read", "[A B]")

	view = env.read(t, map[string]any{"entry_id": "e2", "topic_keys": []string{"a", "e1"}})
	if view.TopicReadCursors["a"] != "e2" || view.TopicReadCursors["e1"] != "e2" || view.TopicReadFloor != "e1" {
		t.Fatalf("topic read = %+v, want A's cursors at e2", view)
	}
	env.wantDots(t, "A read below the timeline's cursor", "[B]")

	// Picking B's card on the web reads it. So does quoting it from Feishu.
	if rec := env.call("POST", "/api/super/say", map[string]any{"text": "yes", "re": "e4", "pick": true}); rec.Code != 200 {
		t.Fatalf("pick = %d: %s", rec.Code, rec.Body.String())
	}
	env.wantDots(t, "B's card picked", "[]")

	env.sp.mu.Lock()
	for _, topic := range []string{"A", "B"} {
		e := env.sp.addEntryLocked("calico", mainThread, "more on "+topic, "", "")
		e.Topic = topic
	}
	quoted := env.sp.st.Entries[len(env.sp.st.Entries)-1].ID
	env.sp.mu.Unlock()
	env.sp.flush()
	env.wantDots(t, "news in both", "[A B]")
	sink := &managerSink{mgr: newIntegrationManager(env.sp, env.db, nil), kind: feishuKind}
	if err := sink.EmitHuman(t.Context(), HumanEvent{DedupKey: "dm", Text: "thanks", ReEntryID: quoted}); err != nil {
		t.Fatal(err)
	}
	if last := env.sp.st.Entries[len(env.sp.st.Entries)-1]; last.Role != "user" || env.sp.LastReadEntryID() != last.ID {
		t.Fatalf("a direct message must move the timeline's cursor to itself: %s, %s", last.ID, env.sp.LastReadEntryID())
	}
	env.wantDots(t, "B answered from Feishu", "[A]")

	// A page from before topics had cursors reports the timeline alone: all is read.
	view = env.read(t, map[string]any{"entry_id": env.sp.LastReadEntryID()})
	if view.TopicReadFloor != view.LastReadEntryID || len(view.TopicReadCursors) != 0 {
		t.Fatalf("read all = %+v, want every topic read up to it", view)
	}
	env.wantDots(t, "all read", "[]")

	for _, bad := range []map[string]any{{"entry_id": "e4", "topic_key": " "}, {"entry_id": "e4", "topic_keys": []string{"worker:x"}}} {
		if rec := env.call("POST", "/api/chat/read", bad); rec.Code != 400 {
			t.Fatalf("read %v = %d, want 400", bad, rec.Code)
		}
	}
}

// A read topic stays read when it is merged into another, its latest row moves
// to a new one, or more news in it is read later.
func TestTopicReadsSurviveReorganizing(t *testing.T) {
	t.Parallel()
	env := newTopicReadEnv(t)
	organize := func(body map[string]any) {
		t.Helper()
		if rec := env.call("POST", topicOrganizePath, body); rec.Code != 200 {
			t.Fatalf("organize %v = %d: %s", body, rec.Code, rec.Body.String())
		}
	}
	env.read(t, map[string]any{"entry_id": "e1"})
	env.read(t, map[string]any{"entry_id": "e2", "topic": true, "advance": true})
	env.sp.mu.Lock()
	other := env.sp.addEntryLocked("user", mainThread, "something else", "", "").ID
	env.sp.mu.Unlock()
	env.sp.flush()
	env.read(t, map[string]any{"entry_id": other, "topic_key": "B"}) // up to a row that is not B's
	env.wantDots(t, "both read", "[]")
	organize(map[string]any{"from": "B", "to": "A"})
	env.wantDots(t, "B merged into A", "[]")
	organize(map[string]any{"to": "C", "entries": []string{"e4"}})
	env.wantDots(t, "e4 moved to C", "[]")

	var news []string
	for range 5 {
		env.sp.mu.Lock()
		e := env.sp.addEntryLocked("calico", mainThread, "more", "", "")
		e.Topic, news = "C", append(news, e.ID)
		env.sp.mu.Unlock()
		env.sp.flush()
		env.wantDots(t, "news in C", "[C]")
		env.read(t, map[string]any{"entry_id": e.ID, "topic": true})
	}
	cursors := env.read(t, map[string]any{"entry_id": news[4], "timeline_only": true}).TopicReadCursors
	if cursors[news[4]] == "" || slices.ContainsFunc(news[:4], func(id string) bool { return cursors[id] != "" }) {
		t.Fatalf("cursors %v, want of %v the latest alone", cursors, news)
	}
	env.wantDots(t, "C read", "[]")
}

// A Hub from before topics had cursors read them up to the timeline's cursor
// and by the rows past it.
func TestTopicReadsUpgrade(t *testing.T) {
	t.Parallel()
	env := newTopicReadEnv(t)
	for k, v := range map[string]string{"last_read_entry_id": "e1", readAheadKV: `["e4"]`} {
		if _, err := env.db.Exec(upsertKVSQL, k, v); err != nil {
			t.Fatal(err)
		}
	}
	env.restart(t)
	env.wantDots(t, "upgraded", "[A]")
	// The timeline's cursor passes e4: its row leaves the list, B stays read and A unread.
	if view := env.read(t, map[string]any{"entry_id": "e4", "timeline_only": true}); view.TopicReadFloor != "e1" || len(view.ReadEntryIDs) != 0 {
		t.Fatalf("timeline read = %+v, want the floor kept at e1", view)
	}
	env.wantDots(t, "timeline read after the upgrade", "[A]")
	// A single untitled message is the timeline's alone.
	env.sp.mu.Lock()
	lone := env.sp.addEntryLocked("calico", mainThread, "by the way", "", "")
	env.sp.mu.Unlock()
	env.sp.flush()
	env.wantDots(t, "an untitled message", "[A by the way]")
	env.read(t, map[string]any{"entry_id": lone.ID, "timeline_only": true})
	env.wantDots(t, "the timeline read past it", "[A]")
	env.read(t, map[string]any{"entry_id": "e2", "topic": true, "advance": true})
	env.wantDots(t, "A read", "[]")
}

// Past the cap the oldest cursors give way to the floor: what was read stays so.
func TestTopicReadCursorsCap(t *testing.T) {
	t.Parallel()
	st := &State{LastReadEntryID: "e1"}
	for i := range maxTopicReadCursors + 50 {
		st.readTopics(fmt.Sprintf("e%d", i+10), fmt.Sprintf("topic %d", i))
	}
	if n := len(st.topicReads.cursors); n != maxTopicReadCursors || st.topicReads.floor != "e59" || st.LastReadEntryID != "e1" {
		t.Fatalf("%d cursors over floor %s, timeline %s; want %d over e59, e1", n, st.topicReads.floor, st.LastReadEntryID, maxTopicReadCursors)
	}
	for i := range maxTopicReadCursors + 50 {
		id := fmt.Sprintf("e%d", i+10)
		if g := (&SuperTopicView{Topic: fmt.Sprintf("Topic %d", i), RootID: id, LatestID: id, LatestRole: "calico"}); topicUnread(g, st) {
			t.Fatalf("%s was read and looks unread again", g.Topic)
		}
	}
}

// Two pages reading different topics, a human writing and the Hub saving at
// once lose none of the reads.
func TestTopicReadsFromTwoPages(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	const topics = 12
	for i := range topics {
		sp.st.Entries = append(sp.st.Entries, &Entry{ID: sp.st.nextID("e"), Thread: mainThread, Role: "calico", Topic: fmt.Sprintf("T%02d", i), Text: "news", At: time.Now().Add(-time.Hour)})
	}
	sp.st.Entries = append(sp.st.Entries, &Entry{ID: sp.st.nextID("e"), Thread: mainThread, Role: "calico", Topic: "unread", Text: "news", At: time.Now()})
	sp.dirty = true
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(upsertKVSQL, "last_read_entry_id", "e1"); err != nil {
		t.Fatal(err)
	}
	env.restart(t)
	var wg sync.WaitGroup
	for page := range 2 {
		wg.Go(func() {
			for i := page; i < topics; i += 2 {
				env.read(t, map[string]any{"entry_id": fmt.Sprintf("e%d", i+1), "topic": true, "advance": page == 0})
				env.read(t, map[string]any{"entry_id": fmt.Sprintf("e%d", i+1), "timeline_only": true})
			}
		})
	}
	wg.Go(func() {
		for i := range topics {
			if rec := env.call("POST", "/api/super/say", map[string]any{"text": fmt.Sprintf("message %d", i), "topic": "mine"}); rec.Code != 200 {
				t.Errorf("say = %d: %s", rec.Code, rec.Body.String())
			}
			sp.flush()
		}
	})
	wg.Wait()
	env.wantDots(t, "both pages done", "[unread]")
}

package calico

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

type topicPagingResponse struct {
	Topic    SuperTopicView `json:"topic"`
	Entries  []*Entry       `json:"entries"`
	HasOlder *bool          `json:"has_older"`
	HasNewer *bool          `json:"has_newer"`
}

func addTopicPagingEntry(st *State, topic, thread, parent string) string {
	id := st.nextID("e")
	e := &Entry{ID: id, Role: "user", Thread: thread, Topic: topic,
		Text: "Sample message " + id, At: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(st.Seq) * time.Hour)}
	if parent != "" {
		e.Role = "calico"
		e.Re = &Quote{Entry: parent}
	}
	st.Entries = append(st.Entries, e)
	return id
}

func readTopicPaging(t *testing.T, env *topicPinTestEnv, query string, want []string, total int, older, newer bool) topicPagingResponse {
	t.Helper()
	got := topicTestDecode[topicPagingResponse](t, env.call(http.MethodGet, "/api/super/topics/view?"+query, nil))
	ids := make([]string, 0, len(got.Entries))
	for _, e := range got.Entries {
		if e == nil || e.Text == "" {
			t.Fatalf("page contains an unhydrated entry: %+v", got.Entries)
		}
		ids = append(ids, e.ID)
	}
	if !slices.Equal(ids, want) || !slices.Equal(got.Topic.EntryIDs, want) || got.Topic.TotalCount != total {
		t.Fatalf("query %q: entries=%v topic=%+v, want IDs=%v total=%d", query, ids, got.Topic, want, total)
	}
	if got.HasOlder == nil || got.HasNewer == nil || *got.HasOlder != older || *got.HasNewer != newer {
		t.Fatalf("query %q: older=%v newer=%v, want %t/%t", query, got.HasOlder, got.HasNewer, older, newer)
	}
	for i := 1; i < len(ids); i++ {
		if idNum(ids[i-1]) >= idNum(ids[i]) {
			t.Fatalf("page is not in ascending ID order: %v", ids)
		}
	}
	return got
}

func TestSuperTopicPagingColdAndWarmWindows(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	st := env.sp.st
	const topic = "Sample review"
	var ids []string
	for i := 0; i < 4; i++ {
		thread := mainThread
		if i == 0 {
			thread = ""
		}
		ids = append(ids, addTopicPagingEntry(st, topic, thread, ""))
	}
	private := []string{addTopicPagingEntry(st, topic, "worker:sample", "")}
	for i := 0; i < 650; i++ {
		addTopicPagingEntry(st, "Other work", mainThread, "")
	}
	for i := 0; i < 7; i++ {
		ids = append(ids, addTopicPagingEntry(st, topic, mainThread, ""))
	}
	private = append(private, addTopicPagingEntry(st, topic, "chat:separate", ""))
	env.sp.dirty = true
	if err := env.sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(st.Entries, func(e *Entry) bool { return e.ID == ids[0] }) ||
		!slices.ContainsFunc(st.Entries, func(e *Entry) bool { return e.ID == ids[len(ids)-1] }) {
		t.Fatal("fixture must contain both cold and in-memory topic entries")
	}
	for _, tc := range []struct {
		name, query  string
		start, end   int
		older, newer bool
	}{
		{"latest by name", "topic=" + url.QueryEscape(topic), 8, 11, true, false},
		{"latest anchor", "entry=" + ids[10], 8, 11, true, false},
		{"middle anchor", "entry=" + ids[5], 4, 7, true, true},
		{"earliest anchor", "entry=" + ids[0], 0, 3, false, true},
		{"before cursor", "entry=" + ids[5] + "&before=" + ids[3], 0, 3, false, true},
		{"after cursor", "entry=" + ids[5] + "&after=" + ids[7], 8, 11, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			readTopicPaging(t, env, tc.query+"&limit=3", ids[tc.start:tc.end], len(ids), tc.older, tc.newer)
		})
	}
	for _, id := range private {
		if rec := env.call(http.MethodGet, "/api/super/topics/view?entry="+id+"&limit=3", nil); rec.Code != http.StatusNotFound {
			t.Fatalf("entry in another thread: status=%d body=%s", rec.Code, rec.Body.String())
		}
	}

	// Alternate directions, taking the next cursor from the accumulated window.
	query := "entry=" + ids[5] + "&limit=3"
	window := readTopicPaging(t, env, query, ids[4:7], len(ids), true, true).Topic.EntryIDs
	for lo, hi := 4, 7; lo > 0 || hi < len(ids); {
		if lo > 0 {
			start := max(0, lo-3)
			page := readTopicPaging(t, env, query+"&before="+window[0], ids[start:lo], len(ids), start > 0, true)
			window = append(page.Topic.EntryIDs, window...)
			lo = start
		}
		if hi < len(ids) {
			end := min(len(ids), hi+3)
			page := readTopicPaging(t, env, query+"&after="+window[len(window)-1], ids[hi:end], len(ids), true, end < len(ids))
			window = append(window, page.Topic.EntryIDs...)
			hi = end
		}
	}
	if !slices.Equal(window, ids) {
		t.Fatalf("lost or duplicated messages: %v", window)
	}
}

func TestSuperTopicPagingShortTopic(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	const topic = "Small review"
	// A title derived from message text must not shadow a named topic.
	addTopicPagingEntry(env.sp.st, "", mainThread, "")
	env.sp.st.Entries[len(env.sp.st.Entries)-1].Text = topic
	ids := []string{addTopicPagingEntry(env.sp.st, topic, mainThread, ""), addTopicPagingEntry(env.sp.st, topic, mainThread, "")}
	for _, query := range []string{"topic=" + url.QueryEscape(topic), "entry=" + ids[0], "entry=" + ids[1]} {
		readTopicPaging(t, env, query+"&limit=3", ids, len(ids), false, false)
	}
}

func TestSuperTopicPagingReplyInheritance(t *testing.T) {
	t.Parallel()
	for _, named := range []bool{false, true} {
		t.Run(fmt.Sprintf("named=%t", named), func(t *testing.T) {
			env := newTopicPinTestEnv(t)
			st := env.sp.st
			topic := ""
			if named {
				topic = "Shared review"
			}
			ids := []string{addTopicPagingEntry(st, topic, mainThread, "")}
			ids = append(ids, addTopicPagingEntry(st, "", mainThread, ids[0]))
			for i := 0; i < 650; i++ {
				addTopicPagingEntry(st, "Other work", mainThread, "")
			}
			for i := 0; i < 5; i++ {
				ids = append(ids, addTopicPagingEntry(st, "", mainThread, ids[len(ids)-1]))
			}
			var switched []string
			if named {
				switched = append(switched, addTopicPagingEntry(st, "Separate review", mainThread, ids[3]))
				switched = append(switched, addTopicPagingEntry(st, "", mainThread, switched[0]))
			}
			env.sp.dirty = true
			if err := env.sp.flushErr(); err != nil {
				t.Fatal(err)
			}
			readTopicPaging(t, env, "entry="+ids[0]+"&limit=3", ids[:3], len(ids), false, true)
			readTopicPaging(t, env, "entry="+ids[3]+"&limit=3", ids[2:5], len(ids), true, true)
			readTopicPaging(t, env, "entry="+ids[6]+"&limit=3", ids[4:], len(ids), true, false)
			readTopicPaging(t, env, "entry="+ids[6]+"&before="+ids[4]+"&limit=3", ids[1:4], len(ids), true, true)
			readTopicPaging(t, env, "entry="+ids[0]+"&after="+ids[2]+"&limit=3", ids[3:6], len(ids), true, true)
			if named {
				readTopicPaging(t, env, "topic="+url.QueryEscape(topic)+"&limit=3", ids[4:], len(ids), true, false)
				readTopicPaging(t, env, "entry="+switched[1]+"&limit=3", switched, len(switched), false, false)
			}
		})
	}
}

func TestSuperTopicPagingColdUnnamedPinnedTitle(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	st := env.sp.st
	const title = "Sample notebook review"
	ids := []string{addTopicPagingEntry(st, "", "", "")}
	st.Entries[len(st.Entries)-1].Text = title
	for i := 0; i < 8; i++ {
		ids = append(ids, addTopicPagingEntry(st, "", mainThread, ids[len(ids)-1]))
	}
	st.PinnedTopics = []string{title}
	for i := 0; i < 650; i++ {
		addTopicPagingEntry(st, "Other work", mainThread, "")
	}
	// A newer body match must not replace the chain with the matching title.
	foreign := addTopicPagingEntry(st, "", mainThread, "")
	st.Entries[len(st.Entries)-1].Text = "Unrelated discussion\n" + title
	private := addTopicPagingEntry(st, "", "worker:sample", "")
	st.Entries[len(st.Entries)-1].Text = title
	env.sp.dirty = true
	if err := env.sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(st.Entries, func(e *Entry) bool { return slices.Contains(ids, e.ID) }) {
		t.Fatal("the entire pinned chain must be outside the working set")
	}
	hits := env.sp.Search(mainThread, title, 20).Results
	if !slices.ContainsFunc(hits, func(hit SearchHit) bool {
		return hit.ID == ids[0] && hit.Topic == "" && hit.Title == ""
	}) || slices.ContainsFunc(hits, func(hit SearchHit) bool { return hit.ID == private }) {
		t.Fatalf("fixture must search the unnamed main-chat root: %+v", hits)
	}
	query := "topic=" + url.QueryEscape(title) + "&limit=3"
	for _, tc := range []struct {
		name, cursor string
		start, end   int
		older, newer bool
	}{
		{"latest", "", 6, 9, true, false},
		{"older", "&before=" + ids[6], 3, 6, true, true},
		{"newer", "&after=" + ids[5], 6, 9, true, false},
		{"first", "&before=" + ids[3], 0, 3, false, true},
		{"before first", "&before=" + ids[0], 0, 0, false, true},
		{"after last", "&after=" + ids[8], 9, 9, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := readTopicPaging(t, env, query+tc.cursor, ids[tc.start:tc.end], len(ids), tc.older, tc.newer)
			if got.Topic.Topic != "" || got.Topic.Title != title || got.Topic.RootID != ids[0] ||
				got.Topic.LatestID != ids[8] || got.Topic.ReplyCount != len(ids)-1 {
				t.Fatalf("wrong cold-chain summary: %+v", got.Topic)
			}
			for i := max(1, tc.start); i < tc.end; i++ {
				if got.Topic.ParentIDs[ids[i]] != ids[i-1] {
					t.Fatalf("missing reply parent for %s: %+v", ids[i], got.Topic.ParentIDs)
				}
			}
		})
	}
	if rec := env.call(http.MethodGet, "/api/super/topics/view?"+query+"&after="+foreign, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("foreign cursor: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestEntriesReplyTargetIndexUpgrade(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	for i, data := range []string{`{}`, `{"re":{"entry":null}}`, `{"re":{"entry":""}}`, `{"re":{"entry":"e1"}}`} {
		topicTestExec(t, env.db, `INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,0,'chat:main',?)`, fmt.Sprintf("e%d", i+1), i+1, data)
	}
	topicTestExec(t, env.db, `DROP INDEX entries_reply_target`)
	topicTestExec(t, env.db, `CREATE INDEX entries_reply_target ON entries(json_extract(data,'$.re.entry'))
		WHERE json_valid(data) AND json_extract(data,'$.re.entry') IS NOT NULL`)
	schemaVersion := func() int {
		t.Helper()
		var version int
		if err := env.db.QueryRow(`PRAGMA schema_version`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		return version
	}
	before := schemaVersion()
	if err := migrateDB(env.db); err != nil {
		t.Fatal(err)
	}
	upgraded := schemaVersion()
	if upgraded != before+2 {
		t.Fatalf("legacy index must be dropped and recreated once: schema %d -> %d", before, upgraded)
	}
	if err := migrateDB(env.db); err != nil {
		t.Fatal(err)
	}
	if got := schemaVersion(); got != upgraded {
		t.Fatalf("upgraded index was rebuilt: schema %d -> %d", upgraded, got)
	}
	const query = `SELECT id FROM entries INDEXED BY entries_reply_target
		WHERE json_valid(data) AND json_extract(data,'$.re.entry') IS NOT NULL AND json_extract(data,'$.re.entry') != ''`
	var id string
	if err := env.db.QueryRow(query).Scan(&id); err != nil || id != "e4" {
		t.Fatalf("nonempty reply targets: id=%q err=%v", id, err)
	}
	if plan := explainPlanString(t, env.sp, query); !strings.Contains(plan, "entries_reply_target") {
		t.Fatalf("nonempty reply scan did not use the partial index: %s", plan)
	}
	// The narrowed index cannot answer a query that also needs empty targets.
	if rows, err := env.db.Query(`SELECT id FROM entries INDEXED BY entries_reply_target
		WHERE json_valid(data) AND json_extract(data,'$.re.entry') IS NOT NULL`); err == nil {
		rows.Close()
		t.Fatal("reply index still includes empty targets")
	}
	plan := explainPlanString(t, env.sp, topicMembersQuery, `[]`, `["e1"]`)
	if !strings.Contains(plan, "SEARCH e USING INDEX entries_reply_target") {
		t.Fatalf("recursive history lookup lost its reply index: %s", plan)
	}
}

func TestTopicHistoryMemberIndexes(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	plan := explainPlanString(t, env.sp, topicMembersQuery, `["Notes"]`, `["e1"]`)
	for _, index := range []string{"SEARCH entries USING INDEX entries_topic_at", "entries_topic_null", "SEARCH e USING INDEX entries_reply_target"} {
		if !strings.Contains(plan, index) {
			t.Fatalf("topic history did not use %s: %s", index, plan)
		}
	}
}

func TestSuperTopicPagingLimitsAndLiveOverlay(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	st := env.sp.st
	var ids []string
	for i := 0; i < maxTopicPageSize+1; i++ {
		ids = append(ids, addTopicPagingEntry(st, "Notebook", mainThread, ""))
	}
	env.sp.dirty = true
	if err := env.sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	// A legacy row may lack a materialized topic. The last entry has yet to flush.
	topicTestExec(t, env.db, "UPDATE entries SET topic=NULL WHERE id=?", ids[0])
	st.Entries = st.Entries[1:]
	ids = append(ids, addTopicPagingEntry(st, "NOTEBOOK", mainThread, ""))
	foreign := addTopicPagingEntry(st, "Other", mainThread, "")
	readTopicPaging(t, env, "topic=notebook", ids[len(ids)-topicPageSize:], len(ids), true, false)
	readTopicPaging(t, env, "entry="+ids[0]+"&limit=5000", ids[:maxTopicPageSize], len(ids), false, true)
	for _, invalid := range []string{"limit=0", "limit=x", "before=bad", "after=" + foreign, "before=" + ids[1] + "&after=" + ids[2]} {
		if rec := env.call(http.MethodGet, "/api/super/topics/view?topic=notebook&"+invalid, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid query %q returned %d", invalid, rec.Code)
		}
	}
}

func TestSuperTopicPagingWarmCacheUnnamedColdRootHotReply(t *testing.T) {
	t.Parallel()
	t.Run("unnamed cold root with hot reply", func(t *testing.T) {
		t.Parallel()
		env := newTopicPinTestEnv(t)
		st := env.sp.st
		const title = "Cold root warm reply"
		ids := []string{addTopicPagingEntry(st, "", mainThread, "")}
		st.Entries[len(st.Entries)-1].Text = title
		for i := 0; i < 3; i++ {
			ids = append(ids, addTopicPagingEntry(st, "", mainThread, ids[len(ids)-1]))
		}
		for i := 0; i < 650; i++ {
			addTopicPagingEntry(st, "Other work", mainThread, "")
		}
		for i := 0; i < 2; i++ {
			ids = append(ids, addTopicPagingEntry(st, "", mainThread, ids[len(ids)-1]))
		}
		env.sp.dirty = true
		if err := env.sp.flushErr(); err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(st.Entries, func(e *Entry) bool { return e.ID == ids[0] }) ||
			!slices.ContainsFunc(st.Entries, func(e *Entry) bool { return e.ID == ids[len(ids)-1] }) {
			t.Fatal("fixture must have a cold root outside the working set and a hot reply inside it")
		}
		// Warm topicsCache via /api/super before querying /api/super/topics/view.
		if rec := env.call(http.MethodGet, "/api/super", nil); rec.Code != http.StatusOK {
			t.Fatalf("warm /api/super: status=%d body=%s", rec.Code, rec.Body.String())
		}
		env.sp.topicsMu.Lock()
		builds := env.sp.topicsCache.builds
		env.sp.topicsMu.Unlock()
		if builds != 1 {
			t.Fatalf("topicsCache should be warm after /api/super: builds=%d", builds)
		}

		query := "topic=" + url.QueryEscape(title) + "&limit=3"
		for _, tc := range []struct {
			name, cursor string
			start, end   int
			older, newer bool
		}{
			{"first warm request", "", 3, 6, true, false},
			{"repeated warm request", "", 3, 6, true, false},
			{"page before to cold root", "&before=" + ids[3], 0, 3, false, true},
			{"page after to hot tail", "&after=" + ids[2], 3, 6, true, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got := readTopicPaging(t, env, query+tc.cursor, ids[tc.start:tc.end], len(ids), tc.older, tc.newer)
				if got.Topic.Topic != "" || got.Topic.Title != title || got.Topic.RootID != ids[0] ||
					got.Topic.LatestID != ids[len(ids)-1] || got.Topic.ReplyCount != len(ids)-1 {
					t.Fatalf("wrong warm-cache unnamed chain summary: %+v", got.Topic)
				}
				for i := max(1, tc.start); i < tc.end; i++ {
					if got.Topic.ParentIDs[ids[i]] != ids[i-1] {
						t.Fatalf("missing reply parent for %s: %+v", ids[i], got.Topic.ParentIDs)
					}
				}
			})
		}
		env.sp.topicsMu.Lock()
		afterBuilds := env.sp.topicsCache.builds
		env.sp.topicsMu.Unlock()
		if afterBuilds != builds {
			t.Fatalf("topicsCache should have stayed warm: builds %d -> %d", builds, afterBuilds)
		}
	})

	for _, namedHot := range []bool{false, true} {
		t.Run(fmt.Sprintf("explicit named topic priority/namedHot=%t", namedHot), func(t *testing.T) {
			t.Parallel()
			env := newTopicPinTestEnv(t)
			st := env.sp.st
			const title = "Shared title priority"
			var namedIDs []string
			for i := 0; i < 4; i++ {
				namedIDs = append(namedIDs, addTopicPagingEntry(st, title, mainThread, ""))
			}
			unnamedRoot := addTopicPagingEntry(st, "", mainThread, "")
			st.Entries[len(st.Entries)-1].Text = title
			unnamedMid := addTopicPagingEntry(st, "", mainThread, unnamedRoot)
			for i := 0; i < 650; i++ {
				addTopicPagingEntry(st, "Other work", mainThread, "")
			}
			addTopicPagingEntry(st, "", mainThread, unnamedMid)
			if namedHot {
				namedIDs = append(namedIDs, addTopicPagingEntry(st, title, mainThread, ""))
			}
			env.sp.dirty = true
			if err := env.sp.flushErr(); err != nil {
				t.Fatal(err)
			}
			if rec := env.call(http.MethodGet, "/api/super", nil); rec.Code != http.StatusOK {
				t.Fatalf("warm /api/super: status=%d body=%s", rec.Code, rec.Body.String())
			}
			query := "topic=" + url.QueryEscape(title) + "&limit=2"
			tailStart := len(namedIDs) - 2
			for i := 0; i < 2; i++ {
				got := readTopicPaging(t, env, query, namedIDs[tailStart:], len(namedIDs), true, false)
				if got.Topic.Topic != title || got.Topic.RootID != namedIDs[0] {
					t.Fatalf("pass %d: expected explicit named topic, got %+v", i+1, got.Topic)
				}
			}
			prevStart := max(0, tailStart-2)
			got := readTopicPaging(t, env, query+"&before="+namedIDs[tailStart], namedIDs[prevStart:tailStart], len(namedIDs), prevStart > 0, true)
			if got.Topic.Topic != title || got.Topic.RootID != namedIDs[0] {
				t.Fatalf("before page: expected explicit named topic, got %+v", got.Topic)
			}
		})
	}
}

func TestSuperTopicViewWorkerOnlyTopicReturns200(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	st := env.sp.st
	originID := addTopicPagingEntry(st, "MainDev", mainThread, "")
	createdAt := time.Date(2026, 12, 26, 1, 10, 0, 0, time.UTC)
	st.Workers["impl-circle-phase1"] = &Worker{
		Name:        "impl-circle-phase1",
		Topic:       "CirclePhase1",
		OriginEntry: originID,
		Status:      workerStatusWaiting,
		CreatedAt:   createdAt,
	}
	env.sp.dirty = true
	if err := env.sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	// Worker-only topic whose origin entry lives under a different topic returns 200 with empty entries.
	rec := env.call(http.MethodGet, "/api/super/topics/view?topic="+url.QueryEscape("CirclePhase1")+"&tail=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("worker-only topic GET = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	got := topicTestDecode[topicPagingResponse](t, rec)
	if got.Topic.RootID != "topic:circlephase1" {
		t.Fatalf("root_id = %q, want %q", got.Topic.RootID, "topic:circlephase1")
	}
	if got.Topic.Topic != "CirclePhase1" || got.Topic.Title != "CirclePhase1" {
		t.Fatalf("topic/title = %q/%q, want CirclePhase1", got.Topic.Topic, got.Topic.Title)
	}
	if got.Entries == nil || len(got.Entries) != 0 {
		t.Fatalf("entries = %#v, want empty non-nil slice", got.Entries)
	}
	if got.HasOlder == nil || *got.HasOlder || got.HasNewer == nil || *got.HasNewer {
		t.Fatalf("has_older=%v has_newer=%v, want both false", got.HasOlder, got.HasNewer)
	}
	if !slices.Equal(got.Topic.Workers, []string{"impl-circle-phase1"}) {
		t.Fatalf("workers = %v, want [impl-circle-phase1]", got.Topic.Workers)
	}
	if !slices.Equal(got.Topic.ActiveWorkers, []string{"impl-circle-phase1"}) {
		t.Fatalf("active_workers = %v, want [impl-circle-phase1]", got.Topic.ActiveWorkers)
	}
	if got.Topic.TotalCount != 0 || got.Topic.ReplyCount != 0 {
		t.Fatalf("counts = %d/%d, want 0/0", got.Topic.TotalCount, got.Topic.ReplyCount)
	}

	// Cursor paging against an empty worker-only topic still returns 404.
	if cursorRec := env.call(http.MethodGet, "/api/super/topics/view?topic="+url.QueryEscape("CirclePhase1")+"&before="+originID, nil); cursorRec.Code != http.StatusNotFound {
		t.Fatalf("worker-only topic with cursor = %d, want 404: %s", cursorRec.Code, cursorRec.Body.String())
	}

	// Truly missing topic (no entries, no workers) still returns 404.
	if missRec := env.call(http.MethodGet, "/api/super/topics/view?topic="+url.QueryEscape("NoSuchTopic"), nil); missRec.Code != http.StatusNotFound {
		t.Fatalf("missing topic GET = %d, want 404: %s", missRec.Code, missRec.Body.String())
	}
}

func TestSuperTopicViewWorkerOnlyFilteringStateCasingAndClosed(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	st := env.sp.st
	originID := addTopicPagingEntry(st, "MainDev", mainThread, "")
	t1 := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 26, 1, 10, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 26, 1, 20, 0, 0, time.UTC)
	t4 := time.Date(2026, 12, 26, 1, 30, 0, 0, time.UTC)

	// 1) Cross-thread only topic must NOT leak into main-thread topic view (404).
	st.Workers["off-thread-wk"] = &Worker{
		Name:      "off-thread-wk",
		Topic:     "OffThreadOnly",
		Thread:    "peer:remote:t1",
		Status:    workerStatusWorking,
		CreatedAt: t2,
	}

	// 2) Mixed topic with cross-thread worker, ignored worker names, ended error,
	//    hibernating waiting, stopped blocked, and ReportAt ordering + casing fidelity.
	st.Workers["wk-peer-err"] = &Worker{
		Name:      "wk-peer-err",
		Topic:     "CirclePhase1",
		Thread:    "peer:remote:t1",
		Status:    workerStatusError,
		CreatedAt: t4,
		ReportAt:  t4,
	}
	st.Workers[routerName] = &Worker{
		Name:      routerName,
		Topic:     "CirclePhase1",
		Thread:    mainThread,
		Status:    workerStatusBlocked,
		CreatedAt: t4,
		ReportAt:  t4,
	}
	st.Workers["calico"] = &Worker{
		Name:      "calico",
		Topic:     "CirclePhase1",
		Thread:    mainThread,
		Status:    workerStatusWorking,
		CreatedAt: t4,
	}
	st.Workers["wk-ended-err"] = &Worker{
		Name:        "wk-ended-err",
		Topic:       "CirclePhase1",
		Thread:      mainThread,
		OriginEntry: originID,
		Status:      workerStatusError,
		Ended:       true,
		CreatedAt:   t1,
		ReportAt:    t3, // Newer ReportAt than wk-hib-wait's CreatedAt (t2)
	}
	st.Workers["wk-hib-wait"] = &Worker{
		Name:        "wk-hib-wait",
		Topic:       "circlephase1",
		Thread:      mainThread,
		OriginEntry: originID,
		Status:      workerStatusWaiting,
		Hibernating: true,
		CreatedAt:   t2,
	}
	st.Workers["wk-stop-blk"] = &Worker{
		Name:        "wk-stop-blk",
		Topic:       "circlephase1",
		Thread:      mainThread,
		OriginEntry: originID,
		Status:      workerStatusBlocked,
		Stopped:     true,
		CreatedAt:   t1,
	}

	// 3) Closed worker-only topic (ended worker only, archived in ClosedTopics) keeps Closed=true.
	st.Workers["wk-closed-done"] = &Worker{
		Name:        "wk-closed-done",
		Topic:       "ArchivedSpec",
		Thread:      mainThread,
		OriginEntry: originID,
		Status:      workerStatusDone,
		Ended:       true,
		CreatedAt:   t1,
		ReportAt:    t2,
	}
	st.ClosedTopics = map[string]string{
		"circlephase1": "",
		"archivedspec": "",
	}

	// 4) Active worker on a topic that is also in ClosedTopics auto-revives (Closed=false, ActiveWorkers populated).
	st.Workers["wk-live-blocked"] = &Worker{
		Name:        "wk-live-blocked",
		Topic:       "LiveBlockedTopic",
		Thread:      mainThread,
		OriginEntry: originID,
		Status:      workerStatusBlocked,
		CreatedAt:   t1,
		ReportAt:    t2,
	}
	st.ClosedTopics["liveblockedtopic"] = ""

	env.sp.dirty = true
	if err := env.sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	// Cross-thread only topic must 404.
	if rec := env.call(http.MethodGet, "/api/super/topics/view?topic="+url.QueryEscape("OffThreadOnly")+"&tail=1", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("off-thread-only topic GET = %d, want 404: %s", rec.Code, rec.Body.String())
	}

	// Query with lowercase "circlephase1":
	// - ignores peer thread worker & ignored names ("router", "calico")
	// - ended error, hibernating waiting, stopped blocked are NOT active and NOT stuck
	// - snapshotMessagesLocked copies ReportAt so LatestAt==t3 (not t2 or t4)
	// - canonical casing "CirclePhase1" from newest-ReportAt worker wins over lowercase query
	// - Closed==true because ClosedTopics has "circlephase1" and ActiveWorkers is empty
	rec := env.call(http.MethodGet, "/api/super/topics/view?topic="+url.QueryEscape("circlephase1")+"&tail=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mixed worker-only topic GET = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	got := topicTestDecode[topicPagingResponse](t, rec)
	if got.Topic.Topic != "CirclePhase1" || got.Topic.Title != "CirclePhase1" {
		t.Fatalf("casing fidelity: topic/title = %q/%q, want CirclePhase1", got.Topic.Topic, got.Topic.Title)
	}
	wantWorkers := []string{"wk-ended-err", "wk-hib-wait", "wk-stop-blk"}
	if !slices.Equal(got.Topic.Workers, wantWorkers) {
		t.Fatalf("workers = %v, want %v", got.Topic.Workers, wantWorkers)
	}
	if len(got.Topic.ActiveWorkers) != 0 {
		t.Fatalf("active_workers = %v, want empty (ended/hibernating/stopped must not be active)", got.Topic.ActiveWorkers)
	}
	if got.Topic.Stuck {
		t.Fatalf("stuck = true, want false (ended error / stopped blocked / off-thread error must not mark stuck)")
	}
	if !got.Topic.LatestAt.Equal(t3) {
		t.Fatalf("latest_at = %v, want %v (ReportAt of wk-ended-err, excluding off-thread t4)", got.Topic.LatestAt, t3)
	}
	if !got.Topic.WorkerLinks["wk-ended-err"].MentionAt.Equal(t3) || !got.Topic.WorkerLinks["wk-hib-wait"].MentionAt.Equal(t2) {
		t.Fatalf("worker link MentionAt mismatch: ended-err=%v hib-wait=%v, want %v/%v",
			got.Topic.WorkerLinks["wk-ended-err"].MentionAt, got.Topic.WorkerLinks["wk-hib-wait"].MentionAt, t3, t2)
	}
	if !got.Topic.Closed {
		t.Fatalf("closed = false, want true for closed worker-only topic with no active workers")
	}

	// Closed worker-only topic queried with wrong case preserves canonical casing and Closed=true.
	archRec := env.call(http.MethodGet, "/api/super/topics/view?topic="+url.QueryEscape("archivedspec")+"&tail=1", nil)
	if archRec.Code != http.StatusOK {
		t.Fatalf("archived worker-only topic GET = %d, want 200: %s", archRec.Code, archRec.Body.String())
	}
	archGot := topicTestDecode[topicPagingResponse](t, archRec)
	if archGot.Topic.Topic != "ArchivedSpec" || !archGot.Topic.Closed {
		t.Fatalf("archived topic = %q closed=%v, want ArchivedSpec / true", archGot.Topic.Topic, archGot.Topic.Closed)
	}

	// Live blocked worker sets ActiveWorkers, Stuck=true, and overrides Closed=false.
	liveRec := env.call(http.MethodGet, "/api/super/topics/view?topic="+url.QueryEscape("liveblockedtopic")+"&tail=1", nil)
	if liveRec.Code != http.StatusOK {
		t.Fatalf("live blocked worker-only topic GET = %d, want 200: %s", liveRec.Code, liveRec.Body.String())
	}
	liveGot := topicTestDecode[topicPagingResponse](t, liveRec)
	if liveGot.Topic.Topic != "LiveBlockedTopic" {
		t.Fatalf("live topic = %q, want LiveBlockedTopic", liveGot.Topic.Topic)
	}
	if !slices.Equal(liveGot.Topic.ActiveWorkers, []string{"wk-live-blocked"}) || !liveGot.Topic.Stuck || liveGot.Topic.Closed {
		t.Fatalf("live blocked topic active=%v stuck=%v closed=%v, want [wk-live-blocked]/true/false",
			liveGot.Topic.ActiveWorkers, liveGot.Topic.Stuck, liveGot.Topic.Closed)
	}
}

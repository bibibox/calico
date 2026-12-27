package calico

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestLiveTopicSignalsAndRankCooldown(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		view     SuperTopicView
		wantSigs []string
		wantRank int
	}{
		{
			name:     "71h silent named topic stays live",
			view:     SuperTopicView{Topic: "Warm Note", LatestAt: now.Add(-71 * time.Hour)},
			wantSigs: []string{"recent_72h"},
			wantRank: 8,
		},
		{
			name:     "exact 72h boundary stays live",
			view:     SuperTopicView{Topic: "Edge Note", LatestAt: now.Add(-72 * time.Hour)},
			wantSigs: []string{"recent_72h"},
			wantRank: 8,
		},
		{
			name:     "73h silent named topic cools out",
			view:     SuperTopicView{Topic: "Cold Note", LatestAt: now.Add(-73 * time.Hour)},
			wantSigs: nil,
			wantRank: 99,
		},
		{
			name:     "73h unread-only topic cools out",
			view:     SuperTopicView{Topic: "Old Patrol", Unread: true, LatestAt: now.Add(-73 * time.Hour)},
			wantSigs: nil,
			wantRank: 99,
		},
		{
			name:     "71h unread topic stays live",
			view:     SuperTopicView{Topic: "Fresh Notice", Unread: true, LatestAt: now.Add(-71 * time.Hour)},
			wantSigs: []string{"unread", "recent_72h"},
			wantRank: 7,
		},
		{
			name:     "10d pending opt stays live and keeps unread signal",
			view:     SuperTopicView{Topic: "Opt Decision", PendingKind: "opt", Unread: true, LatestAt: now.Add(-10 * 24 * time.Hour)},
			wantSigs: []string{"pending:opt", "unread"},
			wantRank: 1,
		},
		{
			name:     "10d pending check stays live",
			view:     SuperTopicView{Topic: "Draft Check", PendingKind: "check", LatestAt: now.Add(-10 * 24 * time.Hour)},
			wantSigs: []string{"pending:check"},
			wantRank: 2,
		},
		{
			name:     "10d active worker stays live",
			view:     SuperTopicView{Topic: "Long Job", ActiveWorkers: []string{"wk-1"}, LatestAt: now.Add(-10 * 24 * time.Hour)},
			wantSigs: []string{"worker"},
			wantRank: 3,
		},
		{
			name:     "10d waiting timer stays live",
			view:     SuperTopicView{Topic: "Deferred Work", HasWaitingTimer: true, LatestAt: now.Add(-10 * 24 * time.Hour)},
			wantSigs: []string{"waiting"},
			wantRank: 4,
		},
		{
			name:     "10d open task stays live",
			view:     SuperTopicView{Topic: "Open Task", Progress: &topicProgress{TaskID: "t1", Total: 2, Done: 1}, LatestAt: now.Add(-10 * 24 * time.Hour)},
			wantSigs: []string{"task"},
			wantRank: 5,
		},
		{
			name:     "10d pinned topic stays live",
			view:     SuperTopicView{Topic: "Pinned Item", Pinned: true, LatestAt: now.Add(-10 * 24 * time.Hour)},
			wantSigs: []string{"pinned"},
			wantRank: 6,
		},
		{
			name:     "closed topic within 72h stays out",
			view:     SuperTopicView{Topic: "Done Topic", Closed: true, LatestAt: now.Add(-1 * time.Hour)},
			wantSigs: nil,
			wantRank: 99,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sigs, rank := liveTopicSignalsAndRank(tc.view, now)
			if !slices.Equal(sigs, tc.wantSigs) || rank != tc.wantRank {
				t.Fatalf("liveTopicSignalsAndRank(%q) = (%v, %d), want (%v, %d)",
					tc.view.Topic, sigs, rank, tc.wantSigs, tc.wantRank)
			}
		})
	}
}

func TestTopicLiveCooldownSearchAndReopen(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	sp.mu.Lock()
	add := func(role, topic, text string, age time.Duration, opts []string) *Entry {
		e := &Entry{
			ID: sp.st.nextID("e"), Role: role, Thread: mainThread, Topic: topic,
			Text: text, At: now.Add(-age), Options: opts,
		}
		sp.st.Entries = append(sp.st.Entries, e)
		return e
	}
	// Warm (<72h) and cold (>72h) silent named topics.
	add("user", "Warm Topic", "Active discussion 71h ago", 71*time.Hour, nil)
	coldEntry := add("user", "Cold Topic", "Unique needle cooldown-history-marker", 73*time.Hour, nil)
	// 10d unread-only notification with no substantial signals must cool out.
	add("calico", "Old Patrol Notice", "Routine status digest from 10 days ago", 10*24*time.Hour, nil)
	// Substantial signals >72h must all stay live.
	add("calico", "Old Pending Opt", "Pick option?", 96*time.Hour, []string{"A", "B"})
	workerRoot := add("user", "Old Active Worker", "Run long build", 96*time.Hour, nil)
	sp.st.Workers["wk-old"] = &Worker{
		Name: "wk-old", Thread: mainThread, Topic: "Old Active Worker",
		OriginEntry: workerRoot.ID, Status: workerStatusWorking, CreatedAt: now.Add(-96 * time.Hour),
	}
	add("user", "Old Pinned", "Pinned roadmap topic", 120*time.Hour, nil)
	sp.st.PinnedTopics = []string{"Old Pinned"}
	add("user", "Old Task", "Task-backed topic", 120*time.Hour, nil)
	add("user", "Old Waiting", "Timer-backed topic", 120*time.Hour, nil)
	sp.st.Timers = append(sp.st.Timers, &Timer{
		ID: sp.st.nextID("m"), Spec: "in 2d", Thread: mainThread, Topic: "Old Waiting",
		Text: "Revisit Old Waiting", Enabled: true, NextRun: now.Add(48 * time.Hour),
	})
	sp.changedLocked()
	sp.mu.Unlock()

	tasksDir := filepath.Join(sp.memDir(), "tasks")
	if err := os.MkdirAll(tasksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tasksDir, "old-task.md"), []byte("# Old Task\nTopic: Old Task\nStill open.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	// 1) Check live list via HTTP API.
	liveRes := topicTestDecode[topicLiveResult](t, env.call(http.MethodGet, topicListPath+"?live=1", nil))
	liveByTopic := map[string]liveTopicItem{}
	for _, it := range liveRes.Live {
		liveByTopic[it.Topic] = it
	}
	for _, want := range []string{"Warm Topic", "Old Pending Opt", "Old Active Worker", "Old Pinned", "Old Task", "Old Waiting"} {
		if _, ok := liveByTopic[want]; !ok {
			t.Fatalf("expected %q in live list, got %+v", want, liveRes.Live)
		}
	}
	if !slices.Contains(liveByTopic["Warm Topic"].Signals, "recent_72h") {
		t.Fatalf("Warm Topic signals = %v, want recent_72h", liveByTopic["Warm Topic"].Signals)
	}
	for _, unwanted := range []string{"Cold Topic", "Old Patrol Notice"} {
		if _, leaked := liveByTopic[unwanted]; leaked {
			t.Fatalf("expected %q to cool out of live list, got %+v", unwanted, liveByTopic[unwanted])
		}
	}

	// 2) History is preserved: non-live topic list and search still find Cold Topic.
	allRes := topicTestDecode[topicListResult](t, env.call(http.MethodGet, topicListPath, nil))
	if !slices.ContainsFunc(allRes.Topics, func(row topicSummary) bool { return row.Topic == "Cold Topic" }) {
		t.Fatalf("Cold Topic missing from full topic ls: %+v", allRes.Topics)
	}
	searchRes := topicTestDecode[SearchResult](t, env.call(http.MethodGet, "/api/super/search?q=cooldown-history-marker", nil))
	if !slices.ContainsFunc(searchRes.Results, func(hit SearchHit) bool { return hit.ID == coldEntry.ID }) {
		t.Fatalf("Cold Topic entry %s not searchable after cooldown: %+v", coldEntry.ID, searchRes.Results)
	}

	// 3) Posting a new message to the cooled-down topic brings it back into live.
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries, &Entry{
		ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Topic: "Cold Topic",
		Text: "Reopening this topic", At: now,
	})
	sp.changedLocked()
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	reopened := sp.listLiveTopics(context.Background(), 50)
	if !slices.ContainsFunc(reopened.Live, func(it liveTopicItem) bool {
		return it.Topic == "Cold Topic" && slices.Contains(it.Signals, "recent_72h")
	}) {
		t.Fatalf("Cold Topic did not return to live after new message: %+v", reopened.Live)
	}
}

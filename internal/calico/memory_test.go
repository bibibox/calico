package calico

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRecentActiveTopicsWindow45MainlinePriorityAndByteBudget(t *testing.T) {
	t.Parallel()

	t.Run("retains >=3-msg mainline and live-worker topics ahead of 45 newer one-offs", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		sp := &Super{s: &Server{home: dir}, dir: dir, st: defaultState(dir), subs: map[chan struct{}]bool{}}
		now := time.Now()

		sp.mu.Lock()
		// 5 older mainline topics (each >=3 messages within last 24h, older than the 45 one-offs).
		var wantMainline []string
		for m := 1; m <= 5; m++ {
			tp := fmt.Sprintf("主线话题%02d", m)
			wantMainline = append(wantMainline, tp)
			for k := 0; k < 3; k++ {
				role := "user"
				if k%2 == 1 {
					role = "calico"
				}
				e := sp.addEntryLocked(role, mainThread, fmt.Sprintf("%s msg %d", tp, k), "", "")
				e.At = now.Add(-time.Duration(10-m)*time.Hour + time.Duration(k)*time.Minute)
				e.Topic = tp
			}
		}
		// 1 older live-worker topic with only 1 chat message.
		liveEntry := sp.addEntryLocked("user", mainThread, "启动长跑任务", "", "")
		liveEntry.At = now.Add(-12 * time.Hour)
		liveEntry.Topic = "在跑工人主线"
		sp.st.Workers["wk-mainline"] = &Worker{
			Name:      "wk-mainline",
			Thread:    mainThread,
			Kind:      "codex",
			Status:    "working",
			CreatedAt: now.Add(-12 * time.Hour),
			Topic:     "在跑工人主线",
		}
		// 45 newer 1-2 message one-off chats that would otherwise evict every older topic.
		for i := 1; i <= 45; i++ {
			tp := fmt.Sprintf("闲聊%02d", i)
			e1 := sp.addEntryLocked("user", mainThread, "一次性提问", "", "")
			e1.At = now.Add(-time.Duration(50-i) * time.Minute)
			e1.Topic = tp
			if i%2 == 0 {
				e2 := sp.addEntryLocked("calico", mainThread, "一次性回答", "", "")
				e2.At = now.Add(-time.Duration(50-i)*time.Minute + 10*time.Second)
				e2.Topic = tp
			}
		}
		got := sp.recentActiveTopicsLocked(now)
		sp.mu.Unlock()

		if len(got) != recentTopicsMax {
			t.Fatalf("got %d active topics, want %d: %v", len(got), recentTopicsMax, got)
		}
		for _, want := range append(wantMainline, "在跑工人主线") {
			if !slices.Contains(got, want) {
				t.Fatalf("mainline/live-worker topic %q was evicted from Active topics: %v", want, got)
			}
		}
		// Remaining 39 slots must be the newest 39 one-offs (闲聊07..闲聊45), dropping oldest 闲聊01..闲聊06.
		if !slices.Contains(got, "闲聊45") || !slices.Contains(got, "闲聊07") {
			t.Fatalf("expected newest 39 one-offs retained, got: %v", got)
		}
		for _, dropped := range []string{"闲聊01", "闲聊06"} {
			if slices.Contains(got, dropped) {
				t.Fatalf("oldest one-off %q should be dropped when crowded by mainline topics: %v", dropped, got)
			}
		}
		// Output stays newest-first (闲聊45 first, oldest retained 在跑工人主线 last).
		if got[0] != "闲聊45" || got[len(got)-1] != "在跑工人主线" {
			t.Fatalf("expected newest-first ordering: first=%q last=%q", got[0], got[len(got)-1])
		}
	})

	t.Run("SQLite fallback deduplicates in-memory IDs and counts trimmed 24h mainline accurately", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		db, err := openDB(filepath.Join(dir, "herd.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		st, err := loadState(db, dir)
		if err != nil {
			t.Fatal(err)
		}
		sp := &Super{s: &Server{home: dir}, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
		now := time.Now()

		sp.mu.Lock()
		// 1 message trimmed to SQLite + 2 messages still in memory = 3 total -> mainline!
		m1 := sp.addEntryLocked("user", mainThread, "跨盘主线第1条", "", "")
		m1.At = now.Add(-6 * time.Hour)
		m1.Topic = "跨盘主线"
		// 2-message topic trimmed to SQLite (must NOT be double-counted to >=3).
		c1 := sp.addEntryLocked("user", mainThread, "旧闲聊1", "", "")
		c1.At = now.Add(-5 * time.Hour)
		c1.Topic = "旧双条闲聊"
		c2 := sp.addEntryLocked("calico", mainThread, "旧闲聊2", "", "")
		c2.At = now.Add(-5*time.Hour + time.Minute)
		c2.Topic = "旧双条闲聊"

		// Push 560 untagged burst events so m1/c1/c2 flush out of the 600-entry in-memory window.
		for i := 0; i < 560; i++ {
			e := sp.addEntryLocked("calico", mainThread, fmt.Sprintf("filler %d", i), "", "")
			e.At = now.Add(-4*time.Hour + time.Duration(i)*time.Second)
		}
		// Add the 2 in-memory messages for 跨盘主线 (total 3 with SQLite row m1)
		// and a 2-msg in-memory topic (also present in SQLite after flush -> must NOT double-count to 4!).
		m2 := sp.addEntryLocked("calico", mainThread, "跨盘主线第2条", "", "")
		m2.At = now.Add(-3 * time.Hour)
		m2.Topic = "跨盘主线"
		m3 := sp.addEntryLocked("user", mainThread, "跨盘主线第3条", "", "")
		m3.At = now.Add(-3*time.Hour + time.Minute)
		m3.Topic = "跨盘主线"

		d1 := sp.addEntryLocked("user", mainThread, "内存双条1", "", "")
		d1.At = now.Add(-2*time.Hour - 10*time.Minute)
		d1.Topic = "内存双条闲聊"
		d2 := sp.addEntryLocked("calico", mainThread, "内存双条2", "", "")
		d2.At = now.Add(-2*time.Hour - 9*time.Minute)
		d2.Topic = "内存双条闲聊"

		// Add 45 newer 1-msg topics to crowd out any non-mainline older topic.
		for i := 1; i <= 45; i++ {
			e := sp.addEntryLocked("calico", mainThread, fmt.Sprintf("new %d", i), "", "")
			e.At = now.Add(-time.Duration(46-i) * time.Minute)
			e.Topic = fmt.Sprintf("新话题%02d", i)
		}
		sp.mu.Unlock()
		sp.flush()

		sp.mu.Lock()
		got := sp.recentActiveTopicsLocked(now)
		sp.mu.Unlock()

		if len(got) != recentTopicsMax {
			t.Fatalf("got %d topics, want %d", len(got), recentTopicsMax)
		}
		if !slices.Contains(got, "跨盘主线") {
			t.Fatalf("3-msg cross-SQLite mainline topic must be retained, got: %v", got)
		}
		if slices.Contains(got, "内存双条闲聊") {
			t.Fatalf("2-msg in-memory topic must NOT be double-counted into mainline via SQLite: %v", got)
		}
		if slices.Contains(got, "旧双条闲聊") {
			t.Fatalf("2-msg trimmed casual topic should be evicted ahead of newer topics: %v", got)
		}
	})

	t.Run("enforces compact byte budget in messages.md even for max-length titles", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		sp := &Super{s: &Server{home: dir}, dir: dir, st: defaultState(dir), subs: map[chan struct{}]bool{}}
		now := time.Now()
		sp.mu.Lock()
		for i := 1; i <= 50; i++ {
			e := sp.addEntryLocked("calico", mainThread, "long topic", "", "")
			e.At = now.Add(-time.Duration(51-i) * time.Minute)
			e.Topic = fmt.Sprintf("%02d-%s", i, strings.Repeat("长标题", 18))
		}
		sp.mu.Unlock()

		sp.writeMessages()
		b, err := os.ReadFile(filepath.Join(sp.memDir(), "messages.md"))
		if err != nil {
			t.Fatalf("read messages.md: %v", err)
		}
		var activeLine string
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "Active topics (last 24h") {
				activeLine = line
				break
			}
		}
		if activeLine == "" {
			t.Fatalf("missing Active topics line:\n%s", string(b))
		}
		_, rhs, ok := strings.Cut(activeLine, ": ")
		if !ok {
			t.Fatalf("malformed Active topics line: %q", activeLine)
		}
		if len(rhs) > recentTopicsMaxBytes {
			t.Fatalf("Active topics payload %d bytes exceeded budget %d: %s", len(rhs), recentTopicsMaxBytes, rhs)
		}
		if !strings.HasPrefix(rhs, "50-") {
			t.Fatalf("newest topic should remain first under byte budget, got: %q", rhs[:min(40, len(rhs))])
		}
	})
}

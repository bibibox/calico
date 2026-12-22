package calico

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestInboxPagesCoverAllQueuedTriggers(t *testing.T) {
	for _, backlog := range []int{17, 120, 121, 500} {
		t.Run(fmt.Sprint(backlog), func(t *testing.T) {
			sp, db, call := newPendingTestEnv(t)
			const worker = "worker"
			now := sp.now()
			sp.st.Workers[worker] = &Worker{Name: worker, Status: workerStatusGone, Stopped: true, Ended: true}
			oldQueued := make(map[string]bool, backlog)
			oldText := strings.Repeat("旧", 1_000)
			for i := 0; i < backlog; i++ {
				id := sp.st.nextID("t")
				target := routerName
				if i == 0 {
					target = worker
				}
				oldQueued[id] = true
				tr := &Trigger{ID: id, Source: "router", Status: "queued", Thread: mainThread, At: now, Text: oldText,
					Targets: []string{target}, Meta: map[string]string{triggerMetaSummary: "hidden", triggerMetaKind: "example"}}
				sp.st.Triggers = append(sp.st.Triggers, tr)
			}
			for i := 0; i < 700; i++ {
				status := "delivered"
				if i == 699 {
					status = "queued"
				}
				sp.st.Triggers = append(sp.st.Triggers, &Trigger{ID: sp.st.nextID("t"), Thread: mainThread, Source: "chat",
					Status: status, At: now.Add(time.Duration(i) * time.Second)})
			}
			sp.changedLocked()
			if err := sp.flushErr(); err != nil {
				t.Fatal(err)
			}
			restored, err := loadState(db, sp.dir)
			if err != nil {
				t.Fatal(err)
			}
			sp.st = restored

			count := func() int {
				t.Helper()
				res := call(http.MethodGet, "/api/super", nil)
				var summary struct{ Queued int }
				if err := json.Unmarshal(res.Body.Bytes(), &summary); err != nil || res.Code != http.StatusOK {
					t.Fatalf("super state = %d, %v", res.Code, err)
				}
				return summary.Queued
			}
			if got := count(); got != backlog+1 {
				t.Fatalf("sidebar queue count after restart = %d, want %d", got, backlog+1)
			}

			// The oldest trigger is already outside the 600-row working set.
			sp.mu.Lock()
			sp.routeQueuedTriggersLocked(&tickPlan{})
			sp.mu.Unlock()
			if err := sp.flushErr(); err != nil {
				t.Fatal(err)
			}
			restored, err = loadState(db, sp.dir)
			if err != nil {
				t.Fatal(err)
			}
			sp.st = restored
			if got := count(); got != backlog {
				t.Fatalf("sidebar queue count after cleanup and restart = %d, want %d", got, backlog)
			}
			if tr := sp.findTriggerLocked("t1"); tr == nil || tr.Status != "ignored" {
				t.Fatalf("cleanup must persist the terminal trigger: %+v", tr)
			}

			n, queued, latest := 0, 0, int64(sp.st.Seq+1)
			for cursor := ""; ; {
				path := "/api/super/triggers"
				if cursor != "" {
					path += "?before=" + url.QueryEscape(cursor)
				}
				res := call(http.MethodGet, path, nil)
				var page struct {
					Triggers   []Trigger
					NextBefore string `json:"next_before"`
				}
				if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil || res.Code != http.StatusOK {
					t.Fatalf("inbox page = %d, %v", res.Code, err)
				}
				if len(page.Triggers) > 240 || res.Header().Get("ETag") == "" {
					t.Fatalf("inbox page of %d rows has missing ETag or exceeds the cap", len(page.Triggers))
				}
				n += len(page.Triggers)
				for _, tr := range page.Triggers {
					id := idNum(tr.ID)
					if id >= latest {
						t.Fatalf("duplicate or out-of-order trigger %s (preceding number %d)", tr.ID, latest)
					}
					latest = id
					if tr.Status == "queued" {
						queued++
					}
					if oldQueued[tr.ID] && (tr.Status != "queued" || utf8.RuneCountInString(tr.Text) > 601 ||
						tr.Meta[triggerMetaKind] != "example" || tr.Meta[triggerMetaSummary] != "") {
						t.Fatalf("old trigger preview was not kept or clipped: %+v", tr)
					}
				}
				if page.NextBefore == "" {
					break
				}
				if len(page.Triggers) != 240 || page.NextBefore != page.Triggers[len(page.Triggers)-1].ID {
					t.Fatalf("invalid continuation %q for page of %d triggers", page.NextBefore, len(page.Triggers))
				}
				cursor = page.NextBefore
			}
			if n != 120+backlog-1 || queued != count() {
				t.Fatalf("inbox returned %d rows with %d queued, sidebar shows %d queued", n, queued, count())
			}
		})
	}
}

func TestInboxRejectsInvalidCursor(t *testing.T) {
	_, _, call := newPendingTestEnv(t)
	for _, cursor := range []string{"e12", "t0", "tt1", "t-1", "t+1", "t9223372036854775808"} {
		res := call(http.MethodGet, "/api/super/triggers?before="+url.QueryEscape(cursor), nil)
		if res.Code != http.StatusBadRequest {
			t.Errorf("before=%q: got %d, want 400", cursor, res.Code)
		}
	}
}

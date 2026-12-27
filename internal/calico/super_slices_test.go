package calico

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// fillSuperSlices reads one "super" event after another as the page does.
func fillSuperSlices(t *testing.T, view map[string]any, had map[string]any) map[string]any {
	t.Helper()
	for field, id := range map[string]string{"pinned": "", "workers": "name", "entries": "", "topics": "root_id", "threads": "", "ended_worker_index": ""} {
		if view[field+"_unchanged"] == true {
			if view[field] != nil {
				t.Fatalf("%s is both sent and marked unchanged", field)
			}
			list := slices.Clone(had[field].([]any))
			patch, _ := view[field+"_patch"].([]any)
			for _, row := range patch {
				i := slices.IndexFunc(list, func(r any) bool { return r.(map[string]any)[id] == row.(map[string]any)[id] })
				list[i] = row
			}
			view[field] = list
		}
		delete(view, field+"_unchanged")
		delete(view, field+"_patch")
	}
	return view
}

func decodeView(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("%v in %s", err, raw)
	}
	return v
}

// Whatever changes between two events, a stream's events read in turn give
// the whole view each time: those of a page that asks for every slice's marks
// (slices=1), and those of an older one, which are never told of a mark it
// doesn't know. The whole is json.Marshal's.
func TestSuperEventsAddUpToTheView(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	v := superView{Pinned: []PinnedItem{}, Pending: []PendingItem{}, PinnedTopics: []string{}, Workers: []*Worker{}, Entries: mainEntries{}}
	id := 0
	change := map[string]func(){
		"router": func() { v.Router.Status = fmt.Sprint("s", r.IntN(9)) },
		"entry": func() {
			id++
			v.Entries = append(slices.Clone(v.Entries), &Entry{ID: fmt.Sprint("e", id), Text: `<&> "x"`, At: at})
		},
		"new worker": func() {
			id++
			v.Workers = append([]*Worker{{Name: fmt.Sprint("w", id), CreatedAt: at}}, v.Workers...)
		},
		"worker": func() {
			if len(v.Workers) > 0 {
				v.Workers = slices.Clone(v.Workers)
				i := r.IntN(len(v.Workers))
				w := *v.Workers[i]
				w.Status = fmt.Sprint("s", r.IntN(9))
				v.Workers[i] = &w
			}
		},
		"worker gone": func() {
			if len(v.Workers) > 3 {
				v.Workers = slices.Delete(slices.Clone(v.Workers), 1, 2)
			}
		},
		"pin": func() {
			if v.Pinned = append(slices.Clone(v.Pinned), PinnedItem{ID: fmt.Sprint("e", id)}); len(v.Pinned) > 3 {
				v.Pinned = []PinnedItem{}
			}
		},
		"new topic": func() {
			id++
			v.Topics = append([]SuperTopicView{{RootID: fmt.Sprint("e", id), LatestID: "e1", Topic: "t"}}, v.Topics...)
		},
		"topic": func() {
			if len(v.Topics) > 0 {
				v.Topics = slices.Clone(v.Topics)
				v.Topics[r.IntN(len(v.Topics))].Title = fmt.Sprint("t", r.IntN(9))
			}
		},
		"no topics": func() { v.Topics, v.Threads = nil, nil },
		"thread":    func() { v.Threads = []SuperTopicView{{RootID: fmt.Sprint("e", r.IntN(9))}} },
		"ended": func() {
			v.EndedWorkerIndex = []EndedWorkerIndexEntry{{Name: fmt.Sprint("w", r.IntN(3)), CreatedAt: at.Unix()}}
		},
	}
	kinds := slices.Sorted(maps.Keys(change))

	type reader struct {
		cur  superCursor
		view map[string]any
	}
	page, old := &reader{cur: superCursor{all: true}}, &reader{}
	var prevIdx []EndedWorkerIndexEntry
	var prevIdxJSON []byte
	marks := map[string]int{}
	for step := range 600 {
		for range 1 + r.IntN(2) {
			change[kinds[r.IntN(len(kinds))]]()
		}
		p, err := marshalSuperView(&v, prevIdx, prevIdxJSON)
		if err != nil {
			t.Fatal(err)
		}
		prevIdx, prevIdxJSON = v.EndedWorkerIndex, p.slices[len(p.slices)-1].raw
		if whole, _ := json.Marshal(v); string(whole) != string(p.fullJSON) {
			t.Fatalf("step %d: the whole view\n%s\nis not json.Marshal's\n%s", step, p.fullJSON, whole)
		}
		snap := stateSnapshot{hasSuper: true, superJSON: p.fullJSON, superBaseJSON: p.baseJSON, superSlices: p.slices, superETag: jsonContentETag(p.fullJSON)}
		if r.IntN(4) == 0 {
			continue // a snapshot no stream got to
		}
		for _, rd := range []*reader{page, old} {
			ev := rd.cur.next(snap)
			if ev == nil {
				continue // the same view again
			}
			got := decodeView(t, ev)
			for _, f := range []string{"pinned", "workers", "entries"} {
				if rd == old && got[f] == nil {
					t.Fatalf("step %d: an older page is not sent %s: %s", step, f, ev)
				}
			}
			for k := range got {
				if rd == page && (strings.HasSuffix(k, "_unchanged") || strings.HasSuffix(k, "_patch")) {
					marks[k]++
				}
			}
			rd.view = fillSuperSlices(t, got, rd.view)
			if want := decodeView(t, p.fullJSON); !reflect.DeepEqual(rd.view, want) {
				t.Fatalf("step %d: the event\n%s\nleaves the reader with\n%v\nnot\n%v", step, ev, rd.view, want)
			}
		}
	}
	for _, k := range []string{"pinned_unchanged", "workers_unchanged", "workers_patch", "entries_unchanged", "topics_unchanged", "topics_patch", "threads_unchanged", "ended_worker_index_unchanged"} {
		if marks[k] == 0 {
			t.Errorf("no event used %s", k)
		}
	}
}

// A stream opened with the ETag of the view the page has starts from it; the
// same URL opened again by the browser after a drop, by when the page has
// moved on, starts whole even if the view is back to what the ETag names.
func TestSuperETagVouchesForAFreshStreamOnly(t *testing.T) {
	p, _ := marshalSuperView(&superView{Workers: []*Worker{{Name: "w1"}}}, nil, nil)
	snap := stateSnapshot{hasSuper: true, superJSON: p.fullJSON, superBaseJSON: p.baseJSON, superSlices: p.slices, superETag: jsonContentETag(p.fullJSON)}
	open := func(lastID string) superCursor {
		r := httptest.NewRequest(http.MethodGet, "/api/events?slices=1&super_etag="+strings.ReplaceAll(snap.superETag, `"`, "%22"), nil)
		if lastID != "" {
			r.Header.Set("Last-Event-ID", lastID)
		}
		return newSuperCursor(r)
	}
	if c := open(""); c.next(snap) != nil {
		t.Fatal("sent the page what it vouched for")
	}
	if c := open(`"other"`); string(c.next(snap)) != string(p.fullJSON) {
		t.Fatal("a reconnect did not start whole")
	}
}

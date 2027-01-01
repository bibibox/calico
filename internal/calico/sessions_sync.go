package calico

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"hash/maphash"
	"net/http"
	"strconv"
	"sync"

	fastjson "github.com/segmentio/encoding/json"
)

// The local page reads its session lists versioned: GET /api/state,
// /api/external, /api/history and /api/super/project-sessions?sidebar=1
// with X-Calico-Sessions: 1, and
// /api/events?sessions=1. A full snapshot is the public JSON plus stream (one
// run of its source, never reused) and revision (its changes of content in
// that stream), for each scope separately. Requests without
// them, as other Hubs, the CLI and nodes make, get the public JSON as before.
const sessionsHeader = "X-Calico-Sessions"

// wantsSessions tells whether r asks for the versioned form; either answer
// varies by the header.
func wantsSessions(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Add("Vary", sessionsHeader)
	return r.Header.Get(sessionsHeader) == "1"
}

func newStreamID() string {
	var b [12]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// withVersion is the JSON object raw with stream and revision added.
func withVersion(raw []byte, stream string, rev uint64) []byte {
	out := make([]byte, 0, len(raw)+len(stream)+40)
	out = append(out, raw[:len(raw)-1]...)
	if len(raw) > 2 {
		out = append(out, ',')
	}
	out = append(out, `"stream":"`...)
	out = append(out, stream...)
	out = append(out, `","revision":`...)
	out = strconv.AppendUint(out, rev, 10)
	return append(out, '}')
}

// writeVersioned answers a full snapshot under its ETag, 304 when the page has it.
func writeVersioned(w http.ResponseWriter, r *http.Request, body []byte, etag string) {
	w.Header().Set("ETag", etag)
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-cache")
	}
	if etagMatches(r, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(body)
}

// ---------------------------------------------------------------- state

// stateFrame is one version of the broadcaster's state, built once when its
// content changes and shared by every reader.
type stateFrame struct {
	raw     []byte // the public state JSON
	rawETag string
	ok      bool

	stream   string
	revision uint64
	body     []byte // raw with stream and revision: the page's full snapshot
	etag     string // body's, the id of either event that brings it
	delta    []byte // state_delta from revision-1; nil when only body will do

	ids    []string          // the agents' panes, in order
	agents map[string][]byte // each agent's JSON (within raw) by pane; nil when a pane repeats
}

// stateMeta is a state's JSON less its agents: this field hides PaneState's.
type stateMeta struct {
	*PaneState
	Agents *struct{} `json:"agents,omitempty"`
}

type stateDelta struct {
	Stream   string            `json:"stream"`
	Revision uint64            `json:"revision"`
	Base     uint64            `json:"base"`
	Upsert   []json.RawMessage `json:"upsert"`
	Remove   []string          `json:"remove"`
	Order    []string          `json:"order"`
	Meta     json.RawMessage   `json:"meta"`
}

// nextStateFrame is st as the version after prev (nil: a run's first, in a
// stream of its own), or prev itself when st shows the same.
func nextStateFrame(prev *stateFrame, st *PaneState) *stateFrame {
	meta, err := json.Marshal(stateMeta{PaneState: st})
	if err != nil {
		return prev
	}
	parts := make([][]byte, len(st.Agents))
	n := len(meta) + len(`,"agents":[]`) + len(parts)
	for i := range st.Agents {
		if parts[i], err = json.Marshal(&st.Agents[i]); err != nil {
			return prev
		}
		n += len(parts[i])
	}
	f := &stateFrame{ok: st.OK, ids: make([]string, len(parts)), agents: make(map[string][]byte, len(parts))}
	keyed := true
	raw := make([]byte, 0, n) // sized whole: the agents' JSON stays where raw has it
	raw = append(append(raw, meta[:len(meta)-1]...), `,"agents":[`...)
	for i, p := range parts {
		if i > 0 {
			raw = append(raw, ',')
		}
		start := len(raw)
		raw = append(raw, p...)
		id := st.Agents[i].routeID()
		if _, dup := f.agents[id]; dup {
			keyed = false
		}
		f.ids[i], f.agents[id] = id, raw[start:len(raw):len(raw)]
	}
	raw = append(raw, "]}"...)
	if prev != nil && bytes.Equal(prev.raw, raw) {
		return prev
	}
	if !keyed {
		f.agents = nil
	}
	f.raw, f.rawETag = raw, jsonContentETag(raw)
	if prev == nil {
		f.stream, f.revision = newStreamID(), 1
	} else {
		f.stream, f.revision = prev.stream, prev.revision+1
	}
	f.body = withVersion(raw, f.stream, f.revision)
	f.etag = jsonContentETag(f.body)
	f.delta = f.deltaFrom(prev, meta)
	return f
}

// deltaFrom is the state_delta from prev to f: none from or to a failed list
// (its empty one lists nothing), nor one no smaller than f's full snapshot.
func (f *stateFrame) deltaFrom(prev *stateFrame, meta []byte) []byte {
	if prev == nil || !prev.ok || !f.ok || prev.agents == nil || f.agents == nil {
		return nil
	}
	d := stateDelta{Stream: f.stream, Revision: f.revision, Base: prev.revision,
		Upsert: []json.RawMessage{}, Remove: []string{}, Order: f.ids, Meta: meta}
	for _, id := range f.ids {
		if a := f.agents[id]; !bytes.Equal(a, prev.agents[id]) {
			d.Upsert = append(d.Upsert, a)
		}
	}
	for _, id := range prev.ids {
		if _, ok := f.agents[id]; !ok {
			d.Remove = append(d.Remove, id)
		}
	}
	b, err := json.Marshal(d)
	if err != nil || len(b) >= len(f.body) {
		return nil
	}
	return b
}

// stateEvent is what a page gets for f, sent the last version it was sent
// (nil: none yet): f's delta when f follows sent directly, else the full
// state; "" when it has f.
func stateEvent(f, sent *stateFrame) (string, []byte) {
	switch {
	case sent == nil || f.stream != sent.stream:
	case f.revision == sent.revision:
		return "", nil
	case f.delta != nil && f.revision == sent.revision+1:
		return "state_delta", f.delta
	}
	return "state", f.body
}

// sessionState answers the page's GET of the state: the broadcaster's current
// full snapshot, the one /api/events?sessions=1 sends. Before its first it
// waits, a Hub that keeps no run starting one for the while.
func (s *Server) sessionState(w http.ResponseWriter, r *http.Request) {
	bc := s.broadcaster()
	f := bc.snapshot().state
	if f == nil && s.herdr != nil {
		ch, unsub := bc.subscribe(s)
		for f == nil && r.Context().Err() == nil {
			select {
			case <-r.Context().Done():
			case <-ch:
				f = bc.snapshot().state
			}
		}
		unsub()
	}
	if f == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "herdr unavailable"})
		return
	}
	writeVersioned(w, r, f.body, f.etag)
}

// ---------------------------------------------------------------- sidebar lists

const listDeltaHeader = "X-Calico-Session-Delta"

// listVersion versions one list (external, history or projects). A query begun before
// the one whose answer it holds gets that answer, not its own older one.
type listVersion struct {
	mu     sync.Mutex
	stream string
	begun  uint64 // queries begun
	held   uint64 // the one whose answer it holds
	rev    uint64
	latest listFrame
}

type listFrame struct {
	sum, etag string // hashes of the raw and versioned lists
	body      []byte
	baseETag  string
	delta     func() []byte // from the previous version, built at most once
}

func (v *listVersion) begin() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.begun++
	return v.begun
}

// settle takes query q's answer raw and gives the newest snapshot.
func (v *listVersion) settle(q uint64, raw []byte) listFrame {
	sum := jsonContentETag(raw)
	v.mu.Lock()
	defer v.mu.Unlock()
	if q > v.held {
		v.held = q
		if sum != v.latest.sum {
			if v.stream == "" {
				v.stream = newStreamID()
			}
			v.rev++
			body := withVersion(raw, v.stream, v.rev)
			f := listFrame{sum: sum, body: body, etag: jsonContentETag(body)}
			if prev := v.latest.body; prev != nil {
				f.baseETag = v.latest.etag
				// Hold only the two byte slices. Neither older frames nor the
				// list lock are needed to build a delta.
				f.delta = sync.OnceValue(func() []byte { return listDelta(prev, body) })
			}
			v.latest = f
		}
	}
	return v.latest
}

// writeList answers a GET of a list the page polls: versioned in v when it
// asks (X-Calico-Sessions), the public JSON otherwise.
func writeList(w http.ResponseWriter, r *http.Request, v *listVersion, view func() any) {
	if !wantsSessions(w, r) {
		writeJSONETag(w, r, view())
		return
	}
	q := v.begin()
	v.write(w, r, q, view())
}

func (v *listVersion) write(w http.ResponseWriter, r *http.Request, q uint64, data any) {
	// Directory and machine probes can return partial results on cancellation.
	// Never publish those as the answer to other requests still in flight.
	if r.Context().Err() != nil {
		return
	}
	raw, err := json.Marshal(data)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	f := v.settle(q, raw)
	w.Header().Add("Vary", listDeltaHeader)
	// Only an explicit, single validator names an unambiguous base. The
	// validator on a patch denotes the reconstructed list. Don't cache a
	// patch as a standalone response to a subsequent GET.
	if f.delta != nil && r.Header.Get(listDeltaHeader) == "1" && stripWeakETagPrefix(r.Header.Get("If-None-Match")) == f.baseETag {
		if delta := f.delta(); delta != nil {
			w.Header().Set("Cache-Control", "private, no-store")
			writeVersioned(w, r, delta, "W/"+f.etag)
			return
		}
	}
	writeVersioned(w, r, f.body, f.etag)
}

// listDelta describes only fields that changed. For a list of rows it gives
// the new order as literal rows and [start, count] runs from the old list.
// This also works for a launch that first gets a native ID, a row that moves,
// and project rows with no sid. Compare the exact JSON, including actions.
func listDelta(before, after []byte) []byte {
	var old, cur map[string]json.RawMessage
	if _, err := fastjson.Parse(before, &old, fastjson.ZeroCopy); err != nil {
		return nil
	}
	if _, err := fastjson.Parse(after, &cur, fastjson.ZeroCopy); err != nil || len(old) != len(cur) {
		return nil
	}
	patch := make(map[string]any)
	for key, next := range cur {
		prev := old[key]
		if prev == nil {
			return nil
		}
		if key == "revision" || bytes.Equal(prev, next) {
			continue
		}
		switch key {
		case "sessions", "archived", "roots":
			var a, b []json.RawMessage
			if _, err := fastjson.Parse(prev, &a, fastjson.ZeroCopy); err != nil || a == nil {
				return nil
			}
			if _, err := fastjson.Parse(next, &b, fastjson.ZeroCopy); err != nil || b == nil {
				return nil
			}
			patch[key] = listRowPatch(a, b)
		default:
			patch[key] = next
		}
	}
	d, err := json.Marshal(map[string]any{"stream": cur["stream"], "base": old["revision"], "revision": cur["revision"], "patch": patch})
	if err != nil || len(d) >= len(after) {
		return nil
	}
	return d
}

func listRowPatch(old, next []json.RawMessage) []any {
	// Index by a short hash to avoid copying every row to a string. A hash
	// hit is just a candidate: only byte-identical rows can be reused.
	seed := maphash.MakeSeed()
	positions := make(map[uint64]int, len(old))
	for i, row := range old {
		positions[maphash.Bytes(seed, row)] = i
	}
	parts := []any{}
	for i := 0; i < len(next); {
		start, ok := positions[maphash.Bytes(seed, next[i])]
		if !ok || !bytes.Equal(old[start], next[i]) {
			parts = append(parts, next[i])
			i++
			continue
		}
		n := 1
		for start+n < len(old) && i+n < len(next) && bytes.Equal(old[start+n], next[i+n]) {
			n++
		}
		parts = append(parts, [2]int{start, n})
		clear(old[start : start+n]) // a position may appear only once
		i += n
	}
	return parts
}

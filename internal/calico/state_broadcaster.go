package calico

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	superResyncInterval = 30 * time.Second
	// herdrCalibrateInterval: while every machine's herdr event feed is
	// healthy, its events wake a full list, and one runs this often anyway.
	herdrCalibrateInterval = 30 * time.Second
	// idleStateInterval: how long an agent must stay off the list to count as
	// gone, and the pace of a state pass with no page open (idleTicks ticks).
	idleStateInterval = 3 * time.Second
	idleTicks         = 3
	// defaultSuperCoalesceInterval: background-only super changes (worker
	// status churn) flush at most this often; human-facing ones flush at once.
	defaultSuperCoalesceInterval = 1500 * time.Millisecond
	// stateBroadcasterCacheMaxAge: how old a broadcaster super snapshot may be
	// and still answer GET /api/super.
	stateBroadcasterCacheMaxAge = 2 * time.Second
)

type stateCacheKey struct {
	herdrRev  uint64
	serverRev uint64
	superGen  uint64
}

func (s *Server) stateCacheKey() stateCacheKey {
	if s == nil {
		return stateCacheKey{}
	}
	return stateCacheKey{
		herdrRev:  s.herdr.metadataRev(),
		serverRev: s.stateRev.Load(),
		superGen:  s.sup.sseGeneration(),
	}
}

func (s *Server) freshBroadcasterSuper(tasksSig string, now time.Time) (stateSnapshot, bool) {
	if s == nil || s.sup == nil || !s.broadcasterRunning() {
		return stateSnapshot{}, false
	}
	snap := s.broadcaster().snapshot()
	if !snap.hasSuper || !snap.superCacheValid || snap.superHasTTL || len(snap.superJSON) == 0 || snap.superETag == "" {
		return stateSnapshot{}, false
	}
	if snap.superAt.IsZero() || time.Since(snap.superAt) > stateBroadcasterCacheMaxAge {
		return stateSnapshot{}, false
	}
	if snap.superKey != s.stateCacheKey() {
		return stateSnapshot{}, false
	}
	var (
		liveDigest   [16]byte
		routerAlive  bool
		routerStatus string
	)
	if s.herdr != nil {
		var liveFresh bool
		liveDigest, routerAlive, routerStatus, liveFresh = s.sup.freshLiveDigestWithRouter(now, stateBroadcasterCacheMaxAge)
		if !liveFresh {
			return stateSnapshot{}, false
		}
	}
	if snap.superRev != s.computeSuperStateRev(false, tasksSig, liveDigest, routerAlive, routerStatus, now) {
		return stateSnapshot{}, false
	}
	return snap, true
}

type broadcastRefreshKind int

const (
	refreshFull broadcastRefreshKind = iota
	refreshTick
	refreshSuper
	refreshQuota
	refreshEvent // a herdr feed message: list again
)

type superLiveDigest struct {
	routerAlive   bool
	routerPane    string
	routerStatus  string
	routerKind    string
	routerSession string
	routerHealth  string
}

func computeSuperLiveDigest(live map[string]liveAgent) superLiveDigest {
	return computeSuperLiveDigestWithHealth(live, "")
}

func computeSuperLiveDigestWithHealth(live map[string]liveAgent, routerHealth string) superLiveDigest {
	lr, ok := live[routerName]
	if !ok {
		return superLiveDigest{}
	}
	return superLiveDigest{
		routerAlive:   true,
		routerPane:    lr.Pane,
		routerStatus:  lr.Status,
		routerKind:    lr.Kind,
		routerSession: lr.Session,
		routerHealth:  routerHealth,
	}
}

func superViewHasEphemeralTTL(v *superView) bool {
	if v == nil {
		return false
	}
	if v.Router.SilentAck != nil || v.UpdateError != nil {
		return true
	}
	for _, w := range v.Workers {
		if w != nil && w.AskSilenced {
			return true
		}
	}
	return false
}

// superUrgentDigest captures human-facing state fields that must flush to SSE
// immediately (0ms delay), while pure worker/background status churn is
// smoothly coalesced over coalesceInterval (default 1.5s).
type superUrgentDigest struct {
	chatRev              int
	entriesHash          [16]byte
	lastReadEntryID      string
	pinsHash             [16]byte
	settingsHash         [16]byte
	dismissedLen         int
	pendingIDsLen        int
	hasDeleteHold        bool
	silentAckSeq         uint64
	pendingSwitchSeq     uint64
	routerErrPtr         *RouterErrorView
	handover             bool
	dream                bool
	routerLaunching      bool
	routerRetrying       bool
	routerNudged         bool
	pendingUpdateState   string
	pendingUpdateDLState string
	pendingUpdateVersion string
	hasUpdateErr         bool
}

func (s *Server) computeSuperUrgentDigest(now time.Time) superUrgentDigest {
	var d superUrgentDigest
	if s == nil || s.sup == nil {
		return d
	}
	sp := s.sup
	sp.mu.Lock()
	defer sp.mu.Unlock()
	d.hasDeleteHold = now.Before(sp.lastChatDeleteUntil)
	d.silentAckSeq = sp.routerSilentAckSeq
	d.pendingSwitchSeq = sp.pendingEngineSwitchSeq
	d.routerErrPtr = sp.routerErr
	d.handover = sp.handover != nil
	d.dream = sp.dream != nil
	d.routerLaunching = sp.routerLaunching
	d.routerRetrying = sp.routerRetrying
	d.routerNudged = sp.routerNudged
	if sp.pendingUpdate != nil {
		d.pendingUpdateState = sp.pendingUpdate.state
		d.pendingUpdateDLState = sp.pendingUpdate.dlState
		d.pendingUpdateVersion = sp.pendingUpdate.version
	}
	d.hasUpdateErr = sp.lastUpdateErrorViewLocked(now) != nil
	if sp.st == nil {
		return d
	}
	d.chatRev = sp.st.ChatRevision
	d.lastReadEntryID = sp.st.LastReadEntryID
	d.dismissedLen = len(sp.st.Dismissed)
	d.pendingIDsLen = len(sp.st.PendingIDs)

	eh := sha256.New()
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(len(sp.st.Entries)))
	eh.Write(buf[:])
	start := max(0, len(sp.st.Entries)-60)
	for _, e := range sp.st.Entries[start:] {
		if e == nil {
			continue
		}
		eh.Write([]byte(e.ID))
		eh.Write([]byte{0})
		binary.LittleEndian.PutUint64(buf[:], uint64(len(e.Text)))
		eh.Write(buf[:])
		eh.Write([]byte(e.Topic))
		eh.Write([]byte{0})
		if e.Pick != nil {
			eh.Write([]byte(e.Pick.State))
			eh.Write([]byte{0})
			eh.Write([]byte(e.Pick.Text))
		}
		eh.Write([]byte{0})
		binary.LittleEndian.PutUint64(buf[:], uint64(len(e.Reactions)))
		eh.Write(buf[:])
		for _, r := range e.Reactions {
			eh.Write([]byte(r.Kind))
			eh.Write([]byte{0})
			eh.Write([]byte(r.By))
			binary.LittleEndian.PutUint64(buf[:], uint64(r.Count))
			eh.Write(buf[:])
			eh.Write([]byte(r.Note))
		}
		if e.SilentAck {
			eh.Write([]byte{'1'})
		} else {
			eh.Write([]byte{'0'})
		}
		eh.Write([]byte{'\n'})
	}
	copy(d.entriesHash[:], eh.Sum(nil)[:16])

	ph := sha256.New()
	for _, id := range sp.st.Pinned {
		ph.Write([]byte(id))
		ph.Write([]byte{0})
	}
	ph.Write([]byte{1})
	for _, tp := range sp.st.PinnedTopics {
		ph.Write([]byte(tp))
		ph.Write([]byte{0})
	}
	if len(sp.st.ClosedTopics) > 0 {
		ph.Write([]byte{2})
		ckeys := make([]string, 0, len(sp.st.ClosedTopics))
		for k := range sp.st.ClosedTopics {
			ckeys = append(ckeys, k)
		}
		sort.Strings(ckeys)
		for _, k := range ckeys {
			ph.Write([]byte(k))
			ph.Write([]byte{0})
			ph.Write([]byte(sp.st.ClosedTopics[k]))
			ph.Write([]byte{0})
		}
	}
	json.NewEncoder(ph).Encode(sp.st.chatReadView()) // a read clears its dot on every page at once
	copy(d.pinsHash[:], ph.Sum(nil)[:16])

	sh := sha256.New()
	st := sp.st.Settings
	if st.Paused {
		sh.Write([]byte{'1'})
	} else {
		sh.Write([]byte{'0'})
	}
	if st.delegateDecisionEnabled() {
		sh.Write([]byte{'1'})
	} else {
		sh.Write([]byte{'0'})
	}
	sh.Write([]byte(st.delegateDecisionLabel()))
	sh.Write([]byte{0})
	uip := st.uiPrefsView()
	binary.LittleEndian.PutUint64(buf[:], uint64(uip.UpdatedAt))
	sh.Write(buf[:])
	sh.Write([]byte(uip.Coat))
	sh.Write([]byte{0})
	sh.Write([]byte(uip.PhrasePack))
	sh.Write([]byte{0})
	sh.Write([]byte(uip.PhraseCustom))
	sh.Write([]byte{0})
	if uip.ComposerDispatchBarEnabled {
		sh.Write([]byte{'1'})
	} else {
		sh.Write([]byte{'0'})
	}
	sh.Write([]byte(st.RouterKind))
	sh.Write([]byte{0})
	sh.Write([]byte(st.RouterModel))
	sh.Write([]byte{0})
	sh.Write([]byte(st.RouterEffort))
	copy(d.settingsHash[:], sh.Sum(nil)[:16])
	return d
}

func endedWorkerIndexEqual(a, b []EndedWorkerIndexEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := &a[i], &b[i]
		if x.Name != y.Name || x.Label != y.Label || x.Kind != y.Kind ||
			x.Machine != y.Machine || x.Status != y.Status || x.DisplayStatus != y.DisplayStatus ||
			x.Ended != y.Ended || x.Stopped != y.Stopped || x.Aborted != y.Aborted ||
			x.Session != y.Session || x.SessionKey != y.SessionKey ||
			x.CreatedBy != y.CreatedBy || x.Topic != y.Topic ||
			!x.CreatedAt.Equal(y.CreatedAt) || !x.EndedAt.Equal(y.EndedAt) {
			return false
		}
	}
	return true
}

type superSectionHashes struct {
	topics      string
	threads     string
	endedWorker string
}

type superTopicEntry struct {
	rootID   string
	latestID string
	hash     string
	raw      []byte
}

type superTopicKey struct {
	rootID   string
	latestID string
	hash     string
}

func snapshotTopicKeys(entries []superTopicEntry) []superTopicKey {
	if len(entries) == 0 {
		return nil
	}
	out := make([]superTopicKey, len(entries))
	for i, e := range entries {
		out[i] = superTopicKey{rootID: e.rootID, latestID: e.latestID, hash: e.hash}
	}
	return out
}

// buildTopicsPatchJSON returns a compact JSON array containing only the
// changed topic rows when the topic list structure (count, order, root_id, and
// latest_id per row) is unchanged — e.g. pure live status churn such as
// active_workers, router_busy, stuck, or progress updates — and at most a
// small subset of rows changed. Returns (nil, false) when a full topics array
// should be emitted instead (new chat entries, reorder, add/drop, or bulk edit).
func buildTopicsPatchJSON(cur []superTopicEntry, prev []superTopicKey) ([]byte, bool) {
	if len(cur) < 2 || len(cur) != len(prev) {
		return nil, false
	}
	maxPatch := min(4, len(cur)/2)
	if maxPatch < 1 {
		maxPatch = 1
	}
	var changedIdx [4]int
	nChanged := 0
	size := 2 // '[' + ']'
	for i := range cur {
		if cur[i].rootID == "" || cur[i].rootID != prev[i].rootID || cur[i].latestID != prev[i].latestID {
			return nil, false
		}
		if cur[i].hash == prev[i].hash {
			continue
		}
		if nChanged >= maxPatch {
			return nil, false
		}
		changedIdx[nChanged] = i
		nChanged++
		size += len(cur[i].raw) + 1
	}
	if nChanged == 0 {
		return nil, false
	}
	buf := make([]byte, 0, size)
	buf = append(buf, '[')
	for k := 0; k < nChanged; k++ {
		if k > 0 {
			buf = append(buf, ',')
		}
		buf = append(buf, cur[changedIdx[k]].raw...)
	}
	buf = append(buf, ']')
	return buf, true
}

type superMarshaledPayload struct {
	fullJSON     []byte
	etag         string // fullJSON's
	baseJSON     []byte
	slimJSON     []byte
	topicsRaw    []byte
	topicEntries []superTopicEntry
	threadsRaw   []byte
	endedRaw     []byte
	hashes       superSectionHashes
}

func superSectionHash(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

// compactSuperTopics prunes historical off-snapshot (>12h ended) workers and
// worker_links from visible topics in /api/super without mutating cached topic
// groups. Active workers and any workers present in the current snapshot
// (v.Workers or v.EndedWorkerIndex) stay intact; full history loads on demand
// via /api/super/topics/view when opening the topic drawer.
func compactSuperTopics(
	topics []SuperTopicView,
	workers []*Worker,
	endedIdx []EndedWorkerIndexEntry,
) []SuperTopicView {
	if len(topics) == 0 {
		return topics
	}
	snapWorkers := make(map[string]struct{}, len(workers)+len(endedIdx))
	for _, w := range workers {
		if w != nil && w.Name != "" {
			snapWorkers[w.Name] = struct{}{}
		}
	}
	for i := range endedIdx {
		if endedIdx[i].Name != "" {
			snapWorkers[endedIdx[i].Name] = struct{}{}
		}
	}

	out := make([]SuperTopicView, len(topics))
	for i, tp := range topics {
		if len(tp.Workers) == 0 && len(tp.WorkerLinks) == 0 {
			out[i] = tp
			continue
		}
		var activeSet map[string]struct{}
		if len(tp.ActiveWorkers) > 0 {
			activeSet = make(map[string]struct{}, len(tp.ActiveWorkers))
			for _, name := range tp.ActiveWorkers {
				activeSet[name] = struct{}{}
			}
		}
		keep := func(name string) bool {
			if _, ok := snapWorkers[name]; ok {
				return true
			}
			if activeSet != nil {
				_, ok := activeSet[name]
				return ok
			}
			return false
		}
		pruned := false
		for _, name := range tp.Workers {
			if !keep(name) {
				pruned = true
				break
			}
		}
		if !pruned {
			for name := range tp.WorkerLinks {
				if !keep(name) {
					pruned = true
					break
				}
			}
		}
		if !pruned {
			out[i] = tp
			continue
		}
		var keptWorkers []string
		for _, name := range tp.Workers {
			if keep(name) {
				keptWorkers = append(keptWorkers, name)
			}
		}
		var keptLinks map[string]topicWorkerLink
		for name, link := range tp.WorkerLinks {
			if keep(name) {
				if keptLinks == nil {
					keptLinks = make(map[string]topicWorkerLink)
				}
				keptLinks[name] = link
			}
		}
		tp.Workers = keptWorkers
		tp.WorkerLinks = keptLinks
		tp.WorkerLinksTrimmed = true
		out[i] = tp
	}
	return out
}

// compactColdSuperThreads trims off-window redundant payload from non-visible
// historical threads in /api/super without mutating cached topic groups.
// Threads overlapping the visible chat window stay 100% intact; cold threads
// keep core search/drawer identity and links to workers present in the current
// snapshot, while full history/worker_links load on demand via /api/super/topics/view.
func compactColdSuperThreads(
	threads []SuperTopicView,
	entries []*Entry,
	workers []*Worker,
	endedIdx []EndedWorkerIndexEntry,
) []SuperTopicView {
	if len(threads) == 0 {
		return threads
	}
	entryIDs := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		if e != nil && e.ID != "" {
			entryIDs[e.ID] = struct{}{}
		}
	}
	snapWorkers := make(map[string]struct{}, len(workers)+len(endedIdx))
	for _, w := range workers {
		if w != nil && w.Name != "" {
			snapWorkers[w.Name] = struct{}{}
		}
	}
	for i := range endedIdx {
		if endedIdx[i].Name != "" {
			snapWorkers[endedIdx[i].Name] = struct{}{}
		}
	}

	out := make([]SuperTopicView, len(threads))
	for i, th := range threads {
		overlaps := false
		if _, ok := entryIDs[th.RootID]; ok {
			overlaps = true
		} else if _, ok := entryIDs[th.LatestID]; ok {
			overlaps = true
		} else {
			for _, id := range th.EntryIDs {
				if _, ok := entryIDs[id]; ok {
					overlaps = true
					break
				}
			}
		}
		if overlaps {
			out[i] = th
			continue
		}
		th.EntryIDs = nil
		th.ParentIDs = nil
		th.WorkerReports = nil
		th.MissingRoot = nil
		if th.FocusID == th.LatestID {
			th.FocusID = ""
		}
		if len(th.Workers) > 0 || len(th.WorkerLinks) > 0 {
			var keptWorkers []string
			for _, name := range th.Workers {
				if _, ok := snapWorkers[name]; ok {
					keptWorkers = append(keptWorkers, name)
				}
			}
			var keptLinks map[string]topicWorkerLink
			for name, link := range th.WorkerLinks {
				if _, ok := snapWorkers[name]; ok {
					if keptLinks == nil {
						keptLinks = make(map[string]topicWorkerLink)
					}
					keptLinks[name] = link
				}
			}
			if len(keptWorkers) < len(th.Workers) || len(keptLinks) < len(th.WorkerLinks) {
				th.WorkerLinksTrimmed = true
			}
			th.Workers = keptWorkers
			th.WorkerLinks = keptLinks
		}
		out[i] = th
	}
	return out
}

// marshalSuperViewWithSlim serializes sv in a single json.Marshal pass for all
// non-heavy fields and splices or omits Topics, Threads, and EndedWorkerIndex
// in O(1). fullJSON is byte-for-byte identical to json.Marshal(sv) so ETag
// matches GET /api/super.
func marshalSuperViewWithSlim(
	sv superView,
	prevIdx []EndedWorkerIndexEntry,
	prevIdxJSON []byte,
	prevIdxHash string,
) (res superMarshaledPayload, idx []EndedWorkerIndexEntry, idxJSON []byte, idxHash string, err error) {
	topics := sv.Topics
	threads := sv.Threads
	idx = sv.EndedWorkerIndex

	sv.Topics = nil
	sv.TopicsUnchanged = false
	sv.TopicsPatch = nil
	sv.Threads = nil
	sv.ThreadsUnchanged = false
	sv.EndedWorkerIndex = nil
	sv.EndedWorkerIndexUnchanged = false

	baseJSON, err := json.Marshal(sv)
	if err != nil {
		return superMarshaledPayload{}, nil, nil, "", err
	}
	if len(baseJSON) < 2 || baseJSON[len(baseJSON)-1] != '}' {
		res = superMarshaledPayload{fullJSON: baseJSON, baseJSON: baseJSON, slimJSON: baseJSON}
		return res, nil, nil, "", nil
	}

	var topicsJSON []byte
	var topicEntries []superTopicEntry
	var topicsHash string
	if len(topics) > 0 {
		topicEntries = make([]superTopicEntry, len(topics))
		totalLen := 2 // '[' + ']'
		for i := range topics {
			raw, mErr := json.Marshal(&topics[i])
			if mErr != nil {
				return superMarshaledPayload{}, nil, nil, "", mErr
			}
			topicEntries[i] = superTopicEntry{
				rootID:   topics[i].RootID,
				latestID: topics[i].LatestID,
				hash:     superSectionHash(raw),
				raw:      raw,
			}
			totalLen += len(raw) + 1
		}
		topicsJSON = make([]byte, 0, totalLen)
		topicsJSON = append(topicsJSON, '[')
		for i := range topicEntries {
			if i > 0 {
				topicsJSON = append(topicsJSON, ',')
			}
			topicsJSON = append(topicsJSON, topicEntries[i].raw...)
		}
		topicsJSON = append(topicsJSON, ']')
		topicsHash = superSectionHash(topicsJSON)
	}

	var threadsJSON []byte
	var threadsHash string
	if len(threads) > 0 {
		threadsJSON, err = json.Marshal(threads)
		if err != nil {
			return superMarshaledPayload{}, nil, nil, "", err
		}
		threadsHash = superSectionHash(threadsJSON)
	}

	if len(idx) > 0 {
		if endedWorkerIndexEqual(idx, prevIdx) && len(prevIdxJSON) > 0 && prevIdxHash != "" {
			idxJSON = prevIdxJSON
			idxHash = prevIdxHash
		} else {
			idxJSON, err = json.Marshal(idx)
			if err != nil {
				return superMarshaledPayload{}, nil, nil, "", err
			}
			idxHash = superSectionHash(idxJSON)
		}
	} else {
		idx = nil
	}

	if topicsHash == "" && threadsHash == "" && idxHash == "" {
		res = superMarshaledPayload{fullJSON: baseJSON, baseJSON: baseJSON, slimJSON: baseJSON}
		return res, nil, nil, "", nil
	}

	const (
		topicsPrefix     = `,"topics":`
		topicsUnchanged  = `,"topics_unchanged":true`
		threadsPrefix    = `,"threads":`
		threadsUnchanged = `,"threads_unchanged":true`
		idxFieldPrefix   = `,"ended_worker_index":`
		idxUnchanged     = `,"ended_worker_index_unchanged":true`
	)

	fullSize := len(baseJSON)
	slimSize := len(baseJSON)
	if topicsHash != "" {
		fullSize += len(topicsPrefix) + len(topicsJSON)
		slimSize += len(topicsUnchanged)
	}
	if threadsHash != "" {
		fullSize += len(threadsPrefix) + len(threadsJSON)
		slimSize += len(threadsUnchanged)
	}
	if idxHash != "" {
		fullSize += len(idxFieldPrefix) + len(idxJSON)
		slimSize += len(idxUnchanged)
	}

	fullJSON := make([]byte, 0, fullSize)
	fullJSON = append(fullJSON, baseJSON[:len(baseJSON)-1]...)
	if topicsHash != "" {
		fullJSON = append(fullJSON, topicsPrefix...)
		fullJSON = append(fullJSON, topicsJSON...)
	}
	if threadsHash != "" {
		fullJSON = append(fullJSON, threadsPrefix...)
		fullJSON = append(fullJSON, threadsJSON...)
	}
	if idxHash != "" {
		fullJSON = append(fullJSON, idxFieldPrefix...)
		fullJSON = append(fullJSON, idxJSON...)
	}
	fullJSON = append(fullJSON, '}')

	slimJSON := make([]byte, 0, slimSize)
	slimJSON = append(slimJSON, baseJSON[:len(baseJSON)-1]...)
	if topicsHash != "" {
		slimJSON = append(slimJSON, topicsUnchanged...)
	}
	if threadsHash != "" {
		slimJSON = append(slimJSON, threadsUnchanged...)
	}
	if idxHash != "" {
		slimJSON = append(slimJSON, idxUnchanged...)
	}
	slimJSON = append(slimJSON, '}')

	res = superMarshaledPayload{
		fullJSON:     fullJSON,
		baseJSON:     baseJSON,
		slimJSON:     slimJSON,
		topicsRaw:    topicsJSON,
		topicEntries: topicEntries,
		threadsRaw:   threadsJSON,
		endedRaw:     idxJSON,
		hashes: superSectionHashes{
			topics:      topicsHash,
			threads:     threadsHash,
			endedWorker: idxHash,
		},
	}
	return res, idx, idxJSON, idxHash, nil
}

func selectSSESuperPayload(snap stateSnapshot, hasSentSuper bool, last superSectionHashes, lastTopics []superTopicKey) []byte {
	if !hasSentSuper || len(snap.superBaseJSON) < 2 || snap.superBaseJSON[len(snap.superBaseJSON)-1] != '}' {
		return snap.superJSON
	}
	cur := snap.superHashes
	sameTopics := cur.topics != "" && cur.topics == last.topics
	sameThreads := cur.threads != "" && cur.threads == last.threads
	sameEnded := cur.endedWorker != "" && cur.endedWorker == last.endedWorker

	var topicsPatchJSON []byte
	useTopicsPatch := false
	if !sameTopics && cur.topics != "" {
		topicsPatchJSON, useTopicsPatch = buildTopicsPatchJSON(snap.superTopicEntries, lastTopics)
	}
	if !sameTopics && !useTopicsPatch && !sameThreads && !sameEnded {
		return snap.superJSON
	}
	allNonEmptySame := (cur.topics == "" || sameTopics) &&
		(cur.threads == "" || sameThreads) &&
		(cur.endedWorker == "" || sameEnded)
	if allNonEmptySame && len(snap.superSlimJSON) > 0 {
		return snap.superSlimJSON
	}

	const (
		topicsPrefix      = `,"topics":`
		topicsUnchanged   = `,"topics_unchanged":true`
		topicsPatchPrefix = `,"topics_patch":`
		threadsPrefix     = `,"threads":`
		threadsUnchanged  = `,"threads_unchanged":true`
		idxFieldPrefix    = `,"ended_worker_index":`
		idxUnchanged      = `,"ended_worker_index_unchanged":true`
	)
	size := len(snap.superBaseJSON)
	if cur.topics != "" {
		if sameTopics {
			size += len(topicsUnchanged)
		} else if useTopicsPatch {
			size += len(topicsUnchanged) + len(topicsPatchPrefix) + len(topicsPatchJSON)
		} else {
			size += len(topicsPrefix) + len(snap.superTopicsRaw)
		}
	}
	if cur.threads != "" {
		if sameThreads {
			size += len(threadsUnchanged)
		} else {
			size += len(threadsPrefix) + len(snap.superThreadsRaw)
		}
	}
	if cur.endedWorker != "" {
		if sameEnded {
			size += len(idxUnchanged)
		} else {
			size += len(idxFieldPrefix) + len(snap.superEndedRaw)
		}
	}
	buf := make([]byte, 0, size)
	buf = append(buf, snap.superBaseJSON[:len(snap.superBaseJSON)-1]...)
	if cur.topics != "" {
		if sameTopics {
			buf = append(buf, topicsUnchanged...)
		} else if useTopicsPatch {
			buf = append(buf, topicsUnchanged...)
			buf = append(buf, topicsPatchPrefix...)
			buf = append(buf, topicsPatchJSON...)
		} else {
			buf = append(buf, topicsPrefix...)
			buf = append(buf, snap.superTopicsRaw...)
		}
	}
	if cur.threads != "" {
		if sameThreads {
			buf = append(buf, threadsUnchanged...)
		} else {
			buf = append(buf, threadsPrefix...)
			buf = append(buf, snap.superThreadsRaw...)
		}
	}
	if cur.endedWorker != "" {
		if sameEnded {
			buf = append(buf, idxUnchanged...)
		} else {
			buf = append(buf, idxFieldPrefix...)
			buf = append(buf, snap.superEndedRaw...)
		}
	}
	buf = append(buf, '}')
	return buf
}

type broadcasterRunState struct {
	lastHerdrSnap    herdrSnapshot
	lastHerdrWallAt  time.Time
	hasHerdrSnap     bool
	lastLive         map[string]liveAgent
	lastLiveByPane   map[string]liveAgent
	lastSuperBuilt   bool
	lastSuperGen     uint64
	lastSuperLive    superLiveDigest
	lastUrgentDigest superUrgentDigest
	lastWorkerView   map[string]workerPaneDisplay
	lastTasksSig     string
	lastSuperHasTTL  bool
	lastSuperBuildAt time.Time
	lastSuperWallAt  time.Time // wall clock of the last super build, for coalescing
	pendingSuper     bool      // a coalesced super rebuild is waiting
	lastEndedIdx     []EndedWorkerIndexEntry
	lastEndedIdxJSON []byte
	lastEndedIdxHash string
	lastPending      []PendingItem // the last super view's, for the state's to-do queue

	// The run's super coalescing: its window and timer controls (nil outside run).
	coalesceWin  time.Duration
	armCoalesce  func(time.Duration)
	stopCoalesce func()

	feedReady  bool            // every online machine's herdr event feed is healthy
	screenHeld bool            // the last list shows a status only a pane's screen tells
	worked     map[string]bool // panes a feed message saw working since the last list began
	lastFetch  time.Time       // when the last list began
	ticks      int
	lastMarked *PaneState  // the last state published, transitions marked
	frame      *stateFrame // its version, the next one's base: a run's own stream
}

// note takes one feed message: the feed's health, and a pane seen working.
func (rs *broadcasterRunState) note(ev paneEvent) {
	rs.feedReady = ev.ready
	if ev.paneID != "" && ev.status == workerStatusWorking {
		if rs.worked == nil {
			rs.worked = map[string]bool{}
		}
		rs.worked[ev.paneID] = true
	}
}

// needFetch: whether a pass of kind lists herdr again rather than reuse the
// last list. Feed messages always do. A tick does without a healthy feed (no
// subscription, an old herdr, a drop), while a status rests on a screen herdr
// never reports changing, while watchEndings waits on a missing agent, and
// every herdrCalibrateInterval.
func (rs *broadcasterRunState) needFetch(kind broadcastRefreshKind, recheck bool, now time.Time) bool {
	switch kind {
	case refreshFull, refreshEvent:
		return true
	case refreshTick:
		since := now.Sub(rs.lastFetch)
		return !rs.feedReady || rs.screenHeld || !rs.hasHerdrSnap || since >= herdrCalibrateInterval ||
			recheck && since >= idleStateInterval
	}
	return false
}

func jsonContentETag(b []byte) string {
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:12]) + `"`
}

type herdrSnapshot struct {
	at       time.Time
	ws       []Workspace
	wsErr    error
	panes    []Pane
	panesErr error
	agents   []Agent
	agentsOK bool
	// sampled: each machine's herdr sample (session_samples.go), listed the
	// machines it lists in full. Both nil in one built by hand, turn (the
	// list's, herdrSamples.begin) 0.
	sampled map[string]string
	listed  map[string]bool
	turn    uint64
}

// fetchHerdrSnapshot queries workspaces, panes, and agents concurrently so
// cross-machine RPC round-trips overlap in a single RTT instead of stacking 3x,
// each machine's part kept or stood in for by its last full one (herdrSamples).
func (s *Server) fetchHerdrSnapshot(ctx context.Context) herdrSnapshot {
	if s == nil || s.herdr == nil {
		err := errors.New("herdr unavailable")
		return herdrSnapshot{wsErr: err, panesErr: err}
	}
	snap := herdrSnapshot{at: time.Now()}
	if s.sup != nil {
		snap.at = s.sup.now()
	}
	began := s.samples.begin()
	snap.turn = began
	var (
		ws struct {
			Workspaces []Workspace `json:"workspaces"`
		}
		panes struct {
			Panes []Pane `json:"panes"`
		}
		agents struct {
			Agents []Agent `json:"agents"`
		}
		wsOK, panesOK, agentsOK map[string]bool
		agentsErr               error
		wg                      sync.WaitGroup
	)
	// Remote machines answer within the fast-list budget; a slow one is
	// skipped for a while and stood in for by its last sample.
	fastCtx := withRemoteFastListPolicy(ctx)
	wg.Add(3)
	go func() {
		defer wg.Done()
		wsOK, snap.wsErr = s.herdr.listInto(fastCtx, "workspace.list", true, &ws)
	}()
	go func() {
		defer wg.Done()
		panesOK, snap.panesErr = s.herdr.listInto(fastCtx, "pane.list", true, &panes)
	}()
	go func() {
		defer wg.Done()
		agentsOK, agentsErr = s.herdr.listInto(fastCtx, "agent.list", true, &agents)
	}()
	wg.Wait()
	snap.ws, snap.panes, snap.agents = ws.Workspaces, panes.Panes, agents.Agents
	for _, id := range s.samples.merge(&snap, began, s.herdr.machineIDs(), wsOK, panesOK, agentsOK) {
		forgetMachineTitles(id)
	}
	for _, v := range snap.sampled {
		if v != sampleNone { // what answered, or the full read kept, stands: no labels blank it
			snap.wsErr, snap.panesErr, agentsErr = nil, nil, nil
		}
	}
	snap.agentsOK = agentsErr == nil
	return snap
}

type superSnapshotMeta struct {
	at         time.Time
	key        stateCacheKey
	rev        superStateRev
	hasTTL     bool
	cacheValid bool
	refreshAge bool
}

type stateSnapshot struct {
	seq               uint64
	hasSuper          bool
	superJSON         []byte // the full view, byte for byte what GET /api/super serves
	superBaseJSON     []byte // superJSON less topics, threads and ended_worker_index
	superSlimJSON     []byte // superBaseJSON with all three marked unchanged
	superTopicsRaw    []byte
	superTopicEntries []superTopicEntry
	superThreadsRaw   []byte
	superEndedRaw     []byte
	superETag         string
	superHashes       superSectionHashes
	superAt           time.Time // when the herdr data it shows was last known current
	superKey          stateCacheKey
	superRev          superStateRev
	superHasTTL       bool
	superCacheValid   bool        // it may answer GET /api/super (freshBroadcasterSuper)
	state             *stateFrame // nil before the run's first
	panes             *paneList   // the newest good state's agents (paneAgents)
	hasQuota          bool
	quotaJSON         []byte
}

// paneList is a state's agents and the terminal dialogs that lead its to-do
// queue, read only, and the turn of the herdr list they show.
type paneList struct {
	agents []AgentView
	asks   []PendingItem
	turn   uint64
}

// paneAgents are the agents the broadcaster's newest good state shows while
// its herdr list is current (herdrSamples.current: the latest merged, begun
// after Calico's last launch or machine change); else, or before its first,
// those of a list of their own.
func (s *Server) paneAgents(ctx context.Context) []AgentView {
	if p := s.broadcaster().snapshot().panes; p != nil && s.samples.current(p.turn) {
		return p.agents
	}
	return s.state(ctx).Agents
}

// paneAsks are the terminal dialogs that wait on the human, from the state
// paneAgents reads.
func (s *Server) paneAsks(ctx context.Context) []PendingItem {
	if s.herdr == nil {
		return nil
	}
	if p := s.broadcaster().snapshot().panes; p != nil && s.samples.current(p.turn) {
		return p.asks
	}
	st := s.state(ctx)
	s.withTodo(ctx, &st, nil)
	return st.Todo
}

// stateBroadcaster fans out one shared periodic/event-driven snapshot across
// all active /api/events and /api/super/events SSE clients. The Hub runs it
// for its whole life (serve): its herdr state also feeds watchEndings and the
// session reminders, and only it moves agent panes' clocks (advanceLifecycle).
// Without serve it starts on the first subscriber and stops when the last one
// leaves.
type stateBroadcaster struct {
	mu               sync.Mutex
	gen              uint64
	snap             stateSnapshot
	subs             map[chan struct{}]struct{}
	running          bool
	always           bool // serve runs it, pages or not
	stopCancel       context.CancelFunc
	pollInterval     time.Duration
	coalesceInterval time.Duration  // 0 => auto (1.5s for normal pollInterval >= 500ms); <0 disables
	wake             chan struct{}  // a first page asks the always-on run for a full refresh
	fresh            chan PaneState // the newest state from a fresh list, for watchEndings
	recheck          atomic.Bool    // watchEndings waits on another list to tell an agent gone

	herdrFetches   atomic.Uint64
	superBuilds    atomic.Uint64
	superSkips     atomic.Uint64
	superCoalesced atomic.Uint64
	stateBuilds    atomic.Uint64
	quotaBuilds    atomic.Uint64

	superGzMu   sync.Mutex
	superGzETag string
	superGzBody []byte
}

func (b *stateBroadcaster) cachedSuperGzip(etag string, raw []byte) []byte {
	if b == nil || etag == "" || len(raw) == 0 {
		return nil
	}
	b.superGzMu.Lock()
	if b.superGzETag == etag && len(b.superGzBody) > 0 {
		out := b.superGzBody
		b.superGzMu.Unlock()
		return out
	}
	b.superGzMu.Unlock()

	var buf bytes.Buffer
	buf.Grow(max(1024, len(raw)/4))
	zw := apiGzipWriterPool.Get().(*gzip.Writer)
	zw.Reset(&buf)
	_, err1 := zw.Write(raw)
	_, err2 := zw.Write([]byte{'\n'})
	err3 := zw.Close()
	zw.Reset(io.Discard)
	apiGzipWriterPool.Put(zw)
	if err1 != nil || err2 != nil || err3 != nil || buf.Len() == 0 {
		return nil
	}
	gz := buf.Bytes()

	b.superGzMu.Lock()
	b.superGzETag = etag
	b.superGzBody = gz
	b.superGzMu.Unlock()
	return gz
}

func (s *Server) broadcaster() *stateBroadcaster {
	s.bcastMu.Lock()
	defer s.bcastMu.Unlock()
	if s.bcast == nil {
		s.bcast = &stateBroadcaster{
			subs:         map[chan struct{}]struct{}{},
			pollInterval: 1 * time.Second,
			wake:         make(chan struct{}, 1),
			fresh:        make(chan PaneState, 1),
		}
	}
	return s.bcast
}

// serve runs the snapshot loop until ctx ends, with or without pages.
func (b *stateBroadcaster) serve(ctx context.Context, s *Server) {
	b.mu.Lock()
	if b.stopCancel != nil {
		b.stopCancel() // a run an early page started: this one takes over
		b.stopCancel = nil
	}
	b.gen++
	runGen, interval := b.gen, b.pollInterval
	if interval <= 0 {
		interval = 1 * time.Second
	}
	b.running, b.always = true, true
	b.mu.Unlock()
	b.run(ctx, s, runGen, interval, true)
}

func (b *stateBroadcaster) listening() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs) > 0
}

// handOff gives watchEndings st, replacing a state it has not taken yet.
func (b *stateBroadcaster) handOff(st PaneState) {
	for b.fresh != nil {
		select {
		case b.fresh <- st:
			return
		default:
		}
		select {
		case <-b.fresh:
		default:
		}
	}
}

func (b *stateBroadcaster) effectiveCoalesceInterval(pollInterval time.Duration) time.Duration {
	if b.coalesceInterval > 0 {
		return b.coalesceInterval
	}
	if b.coalesceInterval < 0 {
		return 0
	}
	if pollInterval < 500*time.Millisecond {
		return 0
	}
	return defaultSuperCoalesceInterval
}

func (b *stateBroadcaster) subscribe(s *Server) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	b.mu.Lock()
	if b.subs == nil {
		b.subs = map[chan struct{}]struct{}{}
	}
	b.subs[ch] = struct{}{}
	if b.always && len(b.subs) == 1 {
		select { // super and quota went stale with no page open
		case b.wake <- struct{}{}:
		default:
		}
	}
	if !b.running {
		ctx, cancel := context.WithCancel(context.Background())
		b.gen++
		runGen := b.gen
		b.stopCancel = cancel
		b.running = true
		b.snap = stateSnapshot{}
		interval := b.pollInterval
		if interval <= 0 {
			interval = 1 * time.Second
		}
		go b.run(ctx, s, runGen, interval, false)
	} else if b.snap.seq > 0 {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	b.mu.Unlock()

	unsub := func() {
		b.mu.Lock()
		delete(b.subs, ch)
		if len(b.subs) == 0 && b.always {
			// Super and quota stop refreshing; the state keeps going.
			b.snap = stateSnapshot{seq: b.snap.seq, state: b.snap.state, panes: b.snap.panes}
		} else if len(b.subs) == 0 && b.running {
			cancel := b.stopCancel
			b.stopCancel = nil
			b.running = false
			b.gen++
			b.snap = stateSnapshot{}
			b.mu.Unlock()
			if cancel != nil {
				cancel()
			}
			return
		}
		b.mu.Unlock()
	}
	return ch, unsub
}

func (b *stateBroadcaster) snapshot() stateSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.snap
}

// always is whether serve started this run; watching events only pays off there.
func (b *stateBroadcaster) run(ctx context.Context, s *Server, runGen uint64, interval time.Duration, always bool) {
	var supCh <-chan struct{}
	if s.sup != nil {
		c, done := s.sup.subscribe()
		defer done()
		supCh = c
	}
	var quotaCh <-chan struct{}
	if qm := s.quotaMgr(); qm != nil {
		c, done := qm.subscribe()
		defer done()
		quotaCh = c
	}
	var events chan paneEvent
	if always && s.herdr != nil {
		events = make(chan paneEvent, 64)
		go s.herdr.watchPaneEvents(ctx, events)
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	b.mu.Lock()
	coalesceWin := b.effectiveCoalesceInterval(interval)
	b.mu.Unlock()

	var rs broadcasterRunState
	var coalesceTimer *time.Timer
	var coalesceC <-chan time.Time
	stopCoalesce := func() {
		if coalesceTimer != nil {
			if !coalesceTimer.Stop() {
				select {
				case <-coalesceTimer.C:
				default:
				}
			}
			coalesceTimer = nil
			coalesceC = nil
		}
		rs.pendingSuper = false
	}
	armCoalesce := func(wait time.Duration) {
		rs.pendingSuper = true
		if coalesceTimer != nil {
			return
		}
		if wait <= 0 {
			wait = time.Millisecond
		}
		coalesceTimer = time.NewTimer(wait)
		coalesceC = coalesceTimer.C
	}
	defer stopCoalesce()
	rs.coalesceWin, rs.armCoalesce, rs.stopCoalesce = coalesceWin, armCoalesce, stopCoalesce
	refresh := func(kind broadcastRefreshKind) { b.refresh(ctx, s, runGen, kind, &rs) }

	refresh(refreshFull)
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.wake:
			refresh(refreshFull)
		case ev := <-events:
			rs.note(ev)
			for drained := false; !drained; { // one list answers every message waiting
				select {
				case ev := <-events:
					rs.note(ev)
				default:
					drained = true
				}
			}
			refresh(refreshEvent)
		case <-supCh:
			if coalesceWin > 0 && rs.lastSuperBuilt && !rs.lastSuperHasTTL && s.sup != nil {
				now := s.sup.now()
				urgent := s.computeSuperUrgentDigest(now)
				elapsed := time.Since(rs.lastSuperWallAt)
				if urgent == rs.lastUrgentDigest && elapsed < coalesceWin {
					b.superCoalesced.Add(1)
					armCoalesce(coalesceWin - elapsed)
					continue
				}
			}
			stopCoalesce()
			refresh(refreshSuper)
		case <-coalesceC:
			coalesceTimer = nil
			coalesceC = nil
			rs.pendingSuper = false
			refresh(refreshSuper)
		case <-quotaCh:
			refresh(refreshQuota)
		case <-tick.C:
			refresh(refreshTick)
		}
	}
}

func (b *stateBroadcaster) refresh(ctx context.Context, s *Server, runGen uint64, kind broadcastRefreshKind, rs *broadcasterRunState) {
	coalesceWin := rs.coalesceWin
	if rs.armCoalesce == nil {
		coalesceWin = 0 // a pass driven outside run: rebuild at once
	}
	listening := b.listening()
	if kind == refreshTick {
		if rs.ticks++; !listening && rs.ticks%idleTicks != 0 {
			return // no page open: the pace watchEndings always kept
		}
	}
	if kind == refreshQuota {
		if !listening {
			return
		}
		var hasQuota bool
		var quotaJSON []byte
		if qm := s.quotaMgr(); qm != nil {
			if snap, ok := qm.CachedSnapshot(); ok {
				s.attachRecentWorkerUsage(&snap, qm.nowTime())
				quotaJSON, _ = json.Marshal(snap)
				hasQuota = true
				b.quotaBuilds.Add(1)
			}
		}
		b.commitSnapshotWithMeta(runGen, false, superMarshaledPayload{}, superSnapshotMeta{}, hasQuota, quotaJSON, nil)
		return
	}

	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var (
		hsnap     herdrSnapshot
		haveHerdr bool
		prune     bool // a fresh list, not the last one again
		worked    map[string]bool
	)
	if s.herdr != nil && rs.needFetch(kind, b.recheck.Load(), time.Now()) {
		worked, rs.worked = rs.worked, nil
		rs.lastFetch = time.Now()
		hsnap = s.fetchHerdrSnapshot(qctx)
		b.herdrFetches.Add(1)
		rs.lastHerdrSnap, rs.hasHerdrSnap = hsnap, true
		rs.lastHerdrWallAt = time.Now()
		rs.screenHeld = s.herdr.screenHeld(hsnap.panes)
		haveHerdr, prune = true, true
		if s.sup != nil {
			rs.lastLive, rs.lastLiveByPane = nil, nil
			if hsnap.agentsOK { // what this list answered: a kept one names no live agent
				rs.lastLive, rs.lastLiveByPane, _ = s.sup.liveAgentsFromList(qctx, hsnap.freshAgents())
			}
		}
		// A round begun and ended between two lists still ends anew; a status
		// the list shows otherwise stands, whatever the messages said. One
		// shown from a kept sample waits on a list that shows it. All before
		// any view of this pass reads the clocks, Worker views included.
		now, ran := s.dutyNow(), map[string]bool{}
		for _, p := range hsnap.panes {
			if !hsnap.stale(machineOf(p.ID)) {
				if s.seen.listed(p.ID, p.AgentStatus, worked[p.ID], now) {
					ran[p.ID] = true
				}
			} else if worked[p.ID] {
				if rs.worked == nil {
					rs.worked = map[string]bool{}
				}
				rs.worked[p.ID] = true
			}
		}
		worked = ran
	} else if s.herdr != nil && rs.hasHerdrSnap {
		hsnap, haveHerdr = rs.lastHerdrSnap, true
		if rs.feedReady && !rs.screenHeld {
			// A healthy feed with no message since: the last list still stands,
			// so a cached super view built on it stays fresh (freshBroadcasterSuper).
			rs.lastHerdrWallAt = time.Now()
			if s.sup != nil && hsnap.agentsOK {
				s.sup.touchLiveDigest()
			}
		}
	}

	var (
		hasSuper     bool
		superPayload superMarshaledPayload
		superMeta    superSnapshotMeta
		hasQuota     bool
		quotaJSON    []byte
	)
	now := time.Now()
	var workers workerStateSnap
	if s.sup != nil {
		now = s.sup.now()
		workerLive := hsnap.workerLiveSnapshot()
		cheap := kind == refreshTick || kind == refreshEvent // rebuild the super view only on a change
		if cheap || !listening {
			workers = s.workerStateSnapshot(workerLive, now)
		}
		var (
			curDigest   superLiveDigest
			curTasksSig string
			curUrgent   superUrgentDigest
			coalesced   bool
		)
		rebuildSuper := false // no page: nobody reads it
		if listening {
			curDigest = computeSuperLiveDigestWithHealth(rs.lastLive, s.sup.routerHealthDigest(rs.lastLive, now))
			curDigest.routerStatus = s.herdr.bgHeld(curDigest.routerPane, curDigest.routerStatus, curDigest.routerKind)
			curTasksSig = memoryTasksDirSig(s.sup.memDir())
			curUrgent = s.computeSuperUrgentDigest(now)
			// Human-facing changes rebuild at once; worker and background churn
			// alone waits out the coalescing window.
			urgentChanged := !rs.lastSuperBuilt || rs.lastSuperHasTTL ||
				curUrgent != rs.lastUrgentDigest || curDigest != rs.lastSuperLive || curTasksSig != rs.lastTasksSig ||
				now.Sub(rs.lastSuperBuildAt) >= superResyncInterval || now.Before(rs.lastSuperBuildAt)
			workerOrBgChanged := workers.generation != rs.lastSuperGen || !maps.Equal(workers.byPane, rs.lastWorkerView)
			rebuildSuper = !cheap || urgentChanged
			if !rebuildSuper && (workerOrBgChanged || rs.pendingSuper) {
				if elapsed := time.Since(rs.lastSuperWallAt); coalesceWin > 0 && elapsed < coalesceWin {
					b.superCoalesced.Add(1)
					rs.armCoalesce(coalesceWin - elapsed)
					coalesced = true
				} else {
					rebuildSuper = true
				}
			}
		}

		superHerdrOK := s.herdr == nil || (haveHerdr && hsnap.agentsOK)
		superWallAt := rs.lastHerdrWallAt
		if s.herdr == nil {
			superWallAt = time.Now()
		}
		if rebuildSuper {
			if rs.stopCoalesce != nil {
				rs.stopCoalesce()
			}
			liveDigest := computeAllLiveDigest(rs.lastLive, rs.lastLiveByPane)
			lr, routerAlive := rs.lastLive[routerName]
			superKeyBefore := s.stateCacheKey()
			revBefore := s.computeSuperStateRev(false, curTasksSig, liveDigest, routerAlive, lr.Status, now)
			sv := s.superStateFromLive(qctx, rs.lastLive, workerLive, superStateOpts{
				hasTasksSig: true,
				tasksSig:    curTasksSig,
			}, &workers)
			var err error
			var nextIdx []EndedWorkerIndexEntry
			var nextIdxJSON []byte
			var endedIdxHash string
			superPayload, nextIdx, nextIdxJSON, endedIdxHash, err = marshalSuperViewWithSlim(
				sv, rs.lastEndedIdx, rs.lastEndedIdxJSON, rs.lastEndedIdxHash,
			)
			if err == nil {
				hasSuper = true
				superPayload.etag = jsonContentETag(superPayload.fullJSON)
				rs.lastEndedIdx = nextIdx
				rs.lastEndedIdxJSON = nextIdxJSON
				rs.lastEndedIdxHash = endedIdxHash
				hasTTL := superViewHasVolatileTTL(&sv)
				revAfter := s.computeSuperStateRev(false, curTasksSig, liveDigest, routerAlive, lr.Status, now)
				superKeyAfter := s.stateCacheKey()
				superMeta.hasTTL = hasTTL
				if revAfter == revBefore {
					s.storeSuperETagCache(false, revAfter, superPayload.etag, hasTTL, now)
					if !hasTTL && superHerdrOK && superKeyAfter == superKeyBefore && !superWallAt.IsZero() {
						superMeta.at = superWallAt
						superMeta.key = superKeyAfter
						superMeta.rev = revAfter
						superMeta.cacheValid = true
					}
				}
			}
			rs.lastSuperBuilt = true
			rs.lastSuperGen = workers.generation
			rs.lastSuperLive = curDigest
			rs.lastUrgentDigest = curUrgent
			rs.lastWorkerView = workers.byPane
			rs.lastTasksSig = sv.TasksSig
			rs.lastSuperHasTTL = superViewHasVolatileTTL(&sv)
			rs.lastSuperBuildAt = now
			rs.lastPending = sv.Pending
			rs.lastSuperWallAt = time.Now()
			b.superBuilds.Add(1)
		} else if listening && !coalesced {
			b.superSkips.Add(1)
			if rs.lastSuperBuilt && !rs.lastSuperHasTTL && superHerdrOK && !superWallAt.IsZero() {
				liveDigest := computeAllLiveDigest(rs.lastLive, rs.lastLiveByPane)
				lr, routerAlive := rs.lastLive[routerName]
				superMeta = superSnapshotMeta{
					at:         superWallAt,
					key:        s.stateCacheKey(),
					rev:        s.computeSuperStateRev(false, curTasksSig, liveDigest, routerAlive, lr.Status, now),
					refreshAge: true,
				}
			}
		}
	}
	if kind == refreshFull && listening {
		if qm := s.quotaMgr(); qm != nil {
			if snap, ok := qm.CachedSnapshot(); ok {
				s.attachRecentWorkerUsage(&snap, qm.nowTime())
				quotaJSON, _ = json.Marshal(snap)
				hasQuota = true
				b.quotaBuilds.Add(1)
			}
		}
	}
	var st PaneState
	hasState := s.herdr != nil && haveHerdr
	if hasState {
		st = s.stateFromSnapshotWithWorkers(qctx, hsnap, prune, workers, now)
		s.withTodo(qctx, &st, rs.lastPending)
		if st.OK { // a failed list shows no agents: no clocks or transitions move on it
			s.advanceLifecycle(&st, rs.lastMarked, now)
			s.markPaneTransitions(&st, rs.lastMarked, worked)
			marked := st
			rs.lastMarked = &marked
		}
		rs.frame = nextStateFrame(rs.frame, &st) // outside b.mu, once for every reader
		b.stateBuilds.Add(1)
	}

	b.commitSnapshotWithMeta(runGen, hasSuper, superPayload, superMeta, hasQuota, quotaJSON, rs.frame)
	if hasState {
		if st.OK {
			b.keepPanes(runGen, &paneList{st.Agents, st.Todo[:len(st.Todo)-len(rs.lastPending)], hsnap.turn})
		}
		// The page and the reminders take the same change from the same state,
		// worked as markPaneTransitions left it (no round of a run just begun).
		s.watchSessionReminders(st, worked)
		if prune && st.OK { // each machine's ending by its own sample (observeEndings)
			b.handOff(st)
		}
	}
}

// keepPanes keeps p for paneAgents, unless the run that built it is over.
func (b *stateBroadcaster) keepPanes(runGen uint64, p *paneList) {
	b.mu.Lock()
	if b.running && b.gen == runGen {
		b.snap.panes = p
	}
	b.mu.Unlock()
}

// commitSnapshot publishes a plain super view with no slim parts or cache
// metadata (see commitSnapshotWithMeta).
func (b *stateBroadcaster) commitSnapshot(runGen uint64, hasSuper bool, superJSON []byte, hasQuota bool, quotaJSON []byte, state *stateFrame) {
	b.commitSnapshotWithMeta(runGen, hasSuper, superMarshaledPayload{fullJSON: superJSON, etag: jsonContentETag(superJSON), baseJSON: superJSON, slimJSON: superJSON}, superSnapshotMeta{}, hasQuota, quotaJSON, state)
}

// commitSnapshotWithMeta publishes what a pass built; state is the run's
// newest version, a new one only when its content changed (nextStateFrame).
// A pass that skipped the super view may still renew its cache age
// (refreshAge).
func (b *stateBroadcaster) commitSnapshotWithMeta(runGen uint64, hasSuper bool, superPayload superMarshaledPayload, superMeta superSnapshotMeta, hasQuota bool, quotaJSON []byte, state *stateFrame) {
	b.mu.Lock()
	if !b.running || b.gen != runGen {
		b.mu.Unlock()
		return
	}
	changed := b.snap.seq == 0
	if hasSuper {
		if !b.snap.hasSuper || !bytes.Equal(b.snap.superJSON, superPayload.fullJSON) {
			b.snap.hasSuper = true
			b.snap.superJSON = superPayload.fullJSON
			b.snap.superBaseJSON = superPayload.baseJSON
			b.snap.superSlimJSON = superPayload.slimJSON
			b.snap.superTopicsRaw = superPayload.topicsRaw
			b.snap.superTopicEntries = superPayload.topicEntries
			b.snap.superThreadsRaw = superPayload.threadsRaw
			b.snap.superEndedRaw = superPayload.endedRaw
			b.snap.superETag = superPayload.etag
			b.snap.superHashes = superPayload.hashes
			changed = true
		}
		b.snap.superAt = superMeta.at
		b.snap.superKey = superMeta.key
		b.snap.superRev = superMeta.rev
		b.snap.superHasTTL = superMeta.hasTTL
		b.snap.superCacheValid = superMeta.cacheValid
	} else if superMeta.refreshAge && b.snap.hasSuper && b.snap.superCacheValid && !b.snap.superHasTTL &&
		b.snap.superKey == superMeta.key && b.snap.superRev == superMeta.rev {
		b.snap.superAt = superMeta.at
	}
	if hasQuota && (!b.snap.hasQuota || !bytes.Equal(b.snap.quotaJSON, quotaJSON)) {
		b.snap.hasQuota = true
		b.snap.quotaJSON = quotaJSON
		changed = true
	}
	if state != nil && state != b.snap.state {
		b.snap.state = state
		changed = true
	}
	if changed {
		b.snap.seq++
		for ch := range b.subs {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
	b.mu.Unlock()
}

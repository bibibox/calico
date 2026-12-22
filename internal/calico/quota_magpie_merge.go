package calico

import (
	"context"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Magpie gateways are display-only quota sources beside Agents: they never feed
// routing, fallback, alerts, or the global refresh clock. Normal refreshes only
// GET Magpie's cached cards; POST /api/quota/magpie/refresh is the one path that
// asks a single source to refresh upstream, under its own 30s cooldown.

const quotaMagpieRefreshTimeout = 40 * time.Second // readMagpie bounds probe+refresh itself

// quotaMagpieAutoDiscover gates local source discovery. Unit tests turn it off
// so full refreshes never reach a real gateway.
var quotaMagpieAutoDiscover = true

// magpieRead is one source read. Tickets order reads so a slower, older GET
// never overwrites a newer manual refresh.
type magpieRead struct {
	src    magpieSource
	quota  MagpieQuota
	ok     bool
	ticket uint64
}

func (qm *quotaManager) listMagpieSources() []magpieSource {
	if qm.magpieList != nil {
		return qm.magpieList()
	}
	if !quotaMagpieAutoDiscover {
		return nil
	}
	return qm.magpieSources()
}

func (qm *quotaManager) readMagpieSource(ctx context.Context, src magpieSource, refresh bool) (MagpieQuota, bool) {
	if qm.magpieRead != nil {
		return qm.magpieRead(ctx, src, refresh)
	}
	return qm.readMagpie(ctx, src, refresh)
}

// readMagpies GETs every configured source's cached cards in parallel.
func (qm *quotaManager) readMagpies(ctx context.Context) []magpieRead {
	srcs := qm.listMagpieSources()
	reads := make([]magpieRead, len(srcs))
	qm.mu.Lock()
	for i, src := range srcs {
		qm.magpieSeq++
		reads[i] = magpieRead{src: src, ticket: qm.magpieSeq}
	}
	qm.mu.Unlock()
	var wg sync.WaitGroup
	for i := range reads {
		wg.Add(1)
		go func(r *magpieRead) {
			defer wg.Done()
			r.quota, r.ok = qm.readMagpieSource(ctx, r.src, false)
		}(&reads[i])
	}
	wg.Wait()
	return reads
}

// applyMagpieReadsLocked replaces the cached sources with the latest listing.
// A read superseded by a manual refresh keeps the cached entry untouched.
func (qm *quotaManager) applyMagpieReadsLocked(reads []magpieRead, now time.Time) {
	prev := make(map[string]MagpieQuota, len(qm.magpies))
	for _, m := range qm.magpies {
		prev[m.SourceID] = m
	}
	next := make([]MagpieQuota, 0, len(reads))
	for _, r := range reads {
		id := r.src.id
		old, had := prev[id]
		if r.ticket <= qm.magpieFloor[id] {
			if had {
				next = append(next, old)
			}
			continue
		}
		qm.magpieFloor[id] = r.ticket
		if q, keep := reconcileMagpie(old, had, r, now); keep {
			next = append(next, q)
		}
	}
	qm.magpies = next
}

// reconcileMagpie normalizes one read against its cached entry. A card list is
// authoritative and replaces the previous one as read: kinds are per-source
// ordinals (claude, claude-2...), not identities, so they must never carry one
// account's numbers over to another. Magpie already reports per-account
// staleness itself (readError + asOf). Only a source-level failure (an error
// without cards) keeps the last numbers, marked stale. A not-Magpie answer
// (!ok without error) drops the source.
func reconcileMagpie(prev MagpieQuota, had bool, r magpieRead, now time.Time) (MagpieQuota, bool) {
	cur := r.quota
	if !r.ok && (!had || cur.Error == "") {
		return MagpieQuota{}, false
	}
	cur.SourceID = r.src.id
	cur.Name = orStr(cur.Name, orStr(r.src.name, prev.Name))
	cur.Origin, cur.Port = r.src.origin, r.src.port()
	cur.Machine = ""
	cur.RefreshCooldownSec = 0
	if cur.Error != "" && len(cur.Accounts) == 0 && had && len(prev.Accounts) > 0 && magpieMayKeepPrev(prev, cur.Error, r.src) {
		kept := cloneMagpieQuota(prev)
		kept.Name, kept.Origin, kept.Port = cur.Name, cur.Origin, cur.Port
		kept.ClaudeGateway = prev.ClaudeGateway && r.src.claudeGateway
		kept.Error, kept.Stale = cur.Error, true
		return kept, true
	}
	if cur.FetchedAt == "" {
		cur.FetchedAt = now.UTC().Format(time.RFC3339Nano)
	}
	return cur, true
}

// magpieMayKeepPrev reports whether a failed read may keep showing the previous
// numbers. A transport-level failure says nothing about the data, so it may.
// Rejected credentials may not, and neither may a rotated credential: its view
// id no longer matches, and the cached cards belong to the earlier permissions.
func magpieMayKeepPrev(prev MagpieQuota, errMsg string, src magpieSource) bool {
	if errMsg == string(errMagpieAuth) {
		return false
	}
	if prev.InstanceID == "" || prev.ViewID == "" {
		return true // no comparable view: cannot tell credentials apart
	}
	return magpieViewID(prev.InstanceID, src.key) == prev.ViewID
}

// RefreshMagpie asks one currently configured source to refresh upstream.
// Only that source's cache changes; agents, the global refresh clock, and the
// normal refresh cooldown are untouched. found is false for unknown sources.
func (qm *quotaManager) RefreshMagpie(ctx context.Context, id string) (MagpieQuota, bool) {
	if qm == nil {
		return MagpieQuota{}, false
	}
	srcs := qm.listMagpieSources()
	idx := slices.IndexFunc(srcs, func(s magpieSource) bool { return s.id == id })
	if idx < 0 {
		return MagpieQuota{}, false
	}
	src := srcs[idx]

	qm.mu.Lock()
	qm.ensureLoadedLocked()
	now := qm.now()
	// One upstream POST per source at a time: a POST may outlive the cooldown,
	// and a second one racing it could land last with the older answer.
	if fl := qm.magpieFlights[id]; fl != nil {
		qm.mu.Unlock()
		select {
		case <-fl.done:
		case <-ctx.Done():
		}
		qm.mu.Lock()
		view := qm.magpieOneLocked(src, qm.now())
		qm.mu.Unlock()
		return view, true
	}
	if qm.magpieCooldownLocked(id, now) > 0 {
		view := qm.magpieOneLocked(src, now)
		qm.mu.Unlock()
		return view, true
	}
	fl := &quotaFlight{done: make(chan struct{})}
	qm.magpieFlights[id] = fl
	qm.magpieManualAt[id] = now
	qm.magpieSeq++
	ticket := qm.magpieSeq
	qm.magpieFloor[id] = ticket // GETs already in flight must not land after this refresh
	qm.mu.Unlock()
	defer func() {
		qm.mu.Lock()
		delete(qm.magpieFlights, id)
		close(fl.done)
		qm.mu.Unlock()
	}()

	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), quotaMagpieRefreshTimeout)
	q, ok := qm.readMagpieSource(rctx, src, true)
	cancel()

	qm.mu.Lock()
	defer qm.mu.Unlock()
	now = qm.now()
	at := slices.IndexFunc(qm.magpies, func(m MagpieQuota) bool { return m.SourceID == id })
	var prev MagpieQuota
	if at >= 0 {
		prev = qm.magpies[at]
	}
	next, keep := reconcileMagpie(prev, at >= 0, magpieRead{src: src, quota: q, ok: ok, ticket: ticket}, now.UTC())
	switch {
	case keep && at >= 0:
		qm.magpies[at] = next
	case keep:
		qm.magpies = append(qm.magpies, next)
	case at >= 0:
		qm.magpies = slices.Delete(qm.magpies, at, at+1)
	}
	qm.magpieFloor[id] = qm.magpieSeq // GETs started during the refresh are older too
	qm.saveDiskLocked()
	qm.notifyLocked()
	if !keep {
		return MagpieQuota{}, false
	}
	return qm.magpieOneLocked(src, now), true
}

// onWorkerSettledMagpies re-reads Magpie's cached cards after a relevant
// worker settles, debounced on its own clock so agent fast paths never bypass it.
func (qm *quotaManager) onWorkerSettledMagpies() {
	qm.mu.Lock()
	now := qm.now()
	if qm.inFlight != nil || now.Sub(qm.lastMagpieWorker) < qm.workerDebounce {
		qm.mu.Unlock()
		return
	}
	qm.lastMagpieWorker = now
	qm.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), qm.getWorkerRefreshTimeout())
		defer cancel()
		reads := qm.readMagpies(ctx)
		qm.mu.Lock()
		defer qm.mu.Unlock()
		qm.ensureLoadedLocked()
		if len(reads) == 0 && len(qm.magpies) == 0 {
			return
		}
		qm.applyMagpieReadsLocked(reads, qm.now().UTC())
		qm.saveDiskLocked()
		qm.notifyLocked()
	}()
}

func (qm *quotaManager) magpieCooldownLocked(id string, now time.Time) int {
	last := qm.magpieManualAt[id]
	if last.IsZero() || qm.cooldown <= 0 {
		return 0
	}
	rem := qm.cooldown - now.Sub(last)
	if rem <= 0 {
		return 0
	}
	return int(math.Ceil(rem.Seconds()))
}

func (qm *quotaManager) magpieViewLocked(now time.Time) []MagpieQuota {
	if len(qm.magpies) == 0 {
		return nil
	}
	out := make([]MagpieQuota, len(qm.magpies))
	for i, m := range qm.magpies {
		out[i] = cloneMagpieQuota(m)
		out[i].RefreshCooldownSec = qm.magpieCooldownLocked(m.SourceID, now)
	}
	return out
}

func (qm *quotaManager) magpieOneLocked(src magpieSource, now time.Time) MagpieQuota {
	out := MagpieQuota{SourceID: src.id, Name: src.name, Origin: src.origin, Port: src.port(), ClaudeGateway: src.claudeGateway, Accounts: []AgentQuota{}}
	if at := slices.IndexFunc(qm.magpies, func(m MagpieQuota) bool { return m.SourceID == src.id }); at >= 0 {
		out = cloneMagpieQuota(qm.magpies[at])
	}
	out.RefreshCooldownSec = qm.magpieCooldownLocked(src.id, now)
	return out
}

func cloneMagpieQuota(m MagpieQuota) MagpieQuota {
	out := m
	out.Accounts = make([]AgentQuota, len(m.Accounts))
	for i, a := range m.Accounts {
		out.Accounts[i] = cloneAgentQuota(a)
	}
	return out
}

// stampMagpieMachine tags a remote node's own sources with its machine ID.
func stampMagpieMachine(in []MagpieQuota, machine string) []MagpieQuota {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	for i := range out {
		out[i].Machine = machine
		if out[i].Accounts == nil {
			out[i].Accounts = []AgentQuota{}
		}
	}
	return out
}

// mergeMagpieQuotas flattens per-machine sources in order. Two entries merge
// only when both instance_id and view_id are present and equal (the same
// gateway seen through the same credentials); the healthier, then newer, wins.
// Anything less certain stays separate so credential views never mix.
func mergeMagpieQuotas(groups ...[]MagpieQuota) []MagpieQuota {
	var out []MagpieQuota
	seen := map[string]int{}
	for _, group := range groups {
		for _, m := range group {
			inst, view := strings.TrimSpace(m.InstanceID), strings.TrimSpace(m.ViewID)
			if inst == "" || view == "" {
				out = append(out, m)
				continue
			}
			key := inst + "\x00" + view
			if at, ok := seen[key]; ok {
				if magpieBetter(m, out[at]) {
					out[at] = m
				}
				continue
			}
			seen[key] = len(out)
			out = append(out, m)
		}
	}
	return out
}

func magpieBetter(a, b MagpieQuota) bool {
	healthy := func(m MagpieQuota) bool { return m.Error == "" && !m.Stale }
	if ha, hb := healthy(a), healthy(b); ha != hb {
		return ha
	}
	ta, _ := time.Parse(time.RFC3339Nano, a.FetchedAt)
	tb, _ := time.Parse(time.RFC3339Nano, b.FetchedAt)
	return ta.After(tb)
}

func projectMagpieDisplay(snap *QuotaSnapshot, now time.Time, models []string) {
	for _, m := range snap.Magpies {
		projectMachineQuotaDisplay(m.Accounts, nil, "", now, models)
	}
	for _, mq := range snap.Machines {
		for _, m := range mq.Magpies {
			projectMachineQuotaDisplay(m.Accounts, nil, "", now, models)
		}
	}
}

// ---------------------------------------------------------------- HTTP

// refreshMagpieQuota serves POST /api/quota/magpie/refresh?source=<id>[&machine=<ID>].
// One source on one machine: machine=all is refused instead of fanning out.
func (s *Server) refreshMagpieQuota(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	source := strings.TrimSpace(q.Get("source"))
	machine := strings.TrimSpace(q.Get("machine"))
	if source == "" || strings.EqualFold(machine, "all") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "需指定单个 Magpie 来源"})
		return
	}
	if machine != "" && !s.isolated {
		// Another machine's sources are that node's to refresh: forward keeps
		// only ?source and answers 503 when it is offline, never falling back
		// to this machine's Magpie. The caller already knows which machine it
		// asked about, so the answer needs no machine field.
		if s.herdr == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "远端节点连接不可用", "machine": machine})
			return
		}
		s.forward(w, r, machine, r.URL.Path, nil)
		return
	}
	qm := s.quotaMgr()
	mq, found := qm.RefreshMagpie(r.Context(), source)
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "未找到该 Magpie 来源"})
		return
	}
	projectMachineQuotaDisplay(mq.Accounts, nil, "", qm.nowTime(), nil)
	writeJSON(w, http.StatusOK, mq)
}

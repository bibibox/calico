package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

type raceMockPane struct {
	name   string
	paneID string
	wsID   string
	kind   string
	status string
	cwd    string
	sess   string
	argv   []string
	ready  bool
	exited bool // the CLI quit back to the shell: no agent listed
}

type raceMockHerdr struct {
	mu            sync.Mutex
	panes         []raceMockPane
	closedWS      []string
	startedArgs   map[string][][]string
	nextWS        int
	procInfoCalls map[string]int
	exitSessions  map[string]bool                  // agent.start on these sessions quits at once
	failAgentList bool                             // agent.list answers with an error
	onStart       func(kind string, args []string) // the CLI coming up in agent.start
}

func newRaceMockHerdr(initial []raceMockPane) *raceMockHerdr {
	cp := make([]raceMockPane, len(initial))
	copy(cp, initial)
	for i := range cp {
		if !cp[i].ready {
			cp[i].ready = true
		}
	}
	return &raceMockHerdr{
		panes:         cp,
		startedArgs:   map[string][][]string{},
		procInfoCalls: map[string]int{},
		nextWS:        20,
	}
}

func (m *raceMockHerdr) dial(ctx context.Context) (net.Conn, error) {
	c1, c2 := net.Pipe()
	go func() {
		defer c2.Close()
		line, err := bufio.NewReader(c2).ReadBytes('\n')
		if err != nil {
			return
		}
		var req struct {
			ID     string         `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.Unmarshal(line, &req)
		m.mu.Lock()
		var res any = map[string]any{"ok": true}
		var herdrErr any
		switch req.Method {
		case "agent.list":
			if m.failAgentList {
				herdrErr = map[string]any{"code": "internal", "message": "agent list failed"}
				break
			}
			as := make([]map[string]any, 0, len(m.panes))
			for _, p := range m.panes {
				if p.exited {
					continue
				}
				item := map[string]any{
					"pane_id":           p.paneID,
					"workspace_id":      p.wsID,
					"agent":             p.kind,
					"agent_status":      p.status,
					"cwd":               p.cwd,
					"interactive_ready": p.ready,
				}
				if p.name != "" {
					item["name"] = p.name
				}
				if p.sess != "" {
					item["agent_session"] = map[string]any{"kind": "id", "value": p.sess}
				}
				as = append(as, item)
			}
			res = map[string]any{"agents": as}
		case "pane.get":
			pid, _ := req.Params["pane_id"].(string)
			for _, p := range m.panes {
				if p.paneID == pid {
					res = map[string]any{"pane": map[string]any{"pane_id": p.paneID, "workspace_id": p.wsID}}
					break
				}
			}
		case "workspace.list":
			wss := make([]map[string]any, 0, len(m.panes))
			for _, p := range m.panes {
				lbl := p.name
				if p.name == routerName {
					lbl = routerLabel
				}
				wss = append(wss, map[string]any{"workspace_id": p.wsID, "label": lbl})
			}
			res = map[string]any{"workspaces": wss}
		case "pane.process_info":
			pid, _ := req.Params["pane_id"].(string)
			m.procInfoCalls[pid]++
			for _, p := range m.panes {
				if p.paneID == pid {
					res = map[string]any{
						"process_info": map[string]any{
							"pane_id": pid,
							"foreground_processes": []map[string]any{
								{"pid": 4321, "name": p.kind, "argv": p.argv},
							},
						},
					}
					break
				}
			}
		case "workspace.close":
			wsID, _ := req.Params["workspace_id"].(string)
			m.closedWS = append(m.closedWS, wsID)
			kept := m.panes[:0]
			for _, p := range m.panes {
				if p.wsID != wsID {
					kept = append(kept, p)
				}
			}
			m.panes = kept
		case "workspace.create":
			m.nextWS++
			wsID := fmt.Sprintf("w-fresh-%d", m.nextWS)
			paneID := wsID + ":p1"
			cwd, _ := req.Params["cwd"].(string)
			m.panes = append(m.panes, raceMockPane{paneID: paneID, wsID: wsID, cwd: cwd, status: "idle", ready: true})
			res = map[string]any{
				"workspace": map[string]any{"workspace_id": wsID},
				"root_pane": map[string]any{"pane_id": paneID},
			}
		case "agent.start":
			pid, _ := req.Params["pane_id"].(string)
			name, _ := req.Params["name"].(string)
			kind, _ := req.Params["kind"].(string)
			var args []string
			if raw, ok := req.Params["args"].([]any); ok {
				for _, v := range raw {
					if s, ok := v.(string); ok {
						args = append(args, s)
					}
				}
			}
			m.startedArgs[name] = append(m.startedArgs[name], append([]string(nil), args...))
			if m.onStart != nil {
				m.onStart(kind, args)
			}
			for i := range m.panes {
				if m.panes[i].paneID == pid {
					m.panes[i].name = name
					m.panes[i].kind = kind
					m.panes[i].status = "idle"
					m.panes[i].sess = explicitSessionArg(kind, args)
					if m.panes[i].sess == "" {
						m.panes[i].sess = fmt.Sprintf("sess-fresh-%d", m.nextWS)
					}
					m.panes[i].argv = append([]string{kind}, args...)
					if m.exitSessions[explicitSessionArg(kind, args)] {
						m.panes[i] = raceMockPane{paneID: pid, wsID: m.panes[i].wsID, cwd: m.panes[i].cwd, argv: []string{"zsh"}, exited: true}
					}
				}
			}
		}
		m.mu.Unlock()
		b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
		if herdrErr != nil {
			b, _ = json.Marshal(map[string]any{"id": req.ID, "error": herdrErr})
		}
		_, _ = c2.Write(append(b, '\n'))
	}()
	return c1, nil
}

func (m *raceMockHerdr) snapshot() (panes []raceMockPane, closed []string, started [][]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	panes = append([]raceMockPane(nil), m.panes...)
	closed = append([]string(nil), m.closedWS...)
	for _, a := range m.startedArgs[routerName] {
		started = append(started, append([]string(nil), a...))
	}
	return panes, closed, started
}

func newRaceTestSuper(t *testing.T, dir string, mock *raceMockHerdr) (*Server, *Super) {
	t.Helper()
	h := &Herdr{
		local:      &Machine{ID: "", Name: "hub", Home: dir, Local: true, Online: true, Agents: []string{"agy", "claude"}, conn: &herdrConn{dial: mock.dial}},
		remote:     map[string]*Machine{},
		names:      map[string]string{},
		named:      map[string]string{},
		runs:       map[string][2]string{},
		asks:       map[string]askCheck{},
		lastListOK: map[string]bool{"": true},
	}
	srv := &Server{herdr: h, home: dir, web: fstest.MapFS{}}
	sp, err := newSuper(srv, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() {
		if sp.db != nil {
			_ = sp.db.Close()
		}
	})
	sp.bin = "calico"
	sp.routerDebounceDisabled = true
	sp.mu.Lock()
	sp.st.Settings.AskPermissions = false
	sp.st.Settings.RouterKind = "agy"
	sp.st.Settings.RouterModel = "gemini-4-neon-medium"
	sp.st.Settings.RotatePct = 60
	sp.st.Settings.WorkerIdleGCMinutes = -1
	sp.st.Settings.StallMinutes = 0
	sp.mu.Unlock()
	srv.sup = sp
	return srv, sp
}

func seedEndedRouterSessionInDB(t *testing.T, sp *Super, kind, session string) {
	t.Helper()
	b, err := json.Marshal([]*Ended{{
		ID:      "h-old-1",
		Kind:    kind,
		Cwd:     sp.routerDir(),
		Name:    routerName,
		Session: session,
		Ended:   time.Now().Add(-2 * time.Minute),
		Title:   "Calico · 交接前的会话（12-04 18:00）",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sp.db.Exec(`INSERT INTO kv(k,v) VALUES('ended_sessions',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, string(b)); err != nil {
		t.Fatal(err)
	}
}

func TestRouterBypassSelfHealSkipsEndedHandoverSession(t *testing.T) {
	t.Parallel()

	t.Run("ended handover session with live newer canonical router skips resurrection and preserves canonical", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		rdir := filepath.Join(dir, "router")
		mock := newRaceMockHerdr([]raceMockPane{
			{
				name: routerName, paneID: "w-old:p1", wsID: "w-old", kind: "agy", status: "idle",
				cwd: rdir, sess: "sess-old-150k", argv: []string{"agy", "--conversation", "sess-old-150k"},
			},
			{
				name: routerName, paneID: "w-canon:p1", wsID: "w-canon", kind: "agy", status: "idle",
				cwd: rdir, sess: "sess-canon-new",
				argv: []string{"agy", "--conversation", "sess-canon-new", "--model", "gemini-4-neon-medium", "--dangerously-skip-permissions"},
			},
		})
		_, sp := newRaceTestSuper(t, dir, mock)
		seedEndedRouterSessionInDB(t, sp, "agy", "sess-old-150k")
		sp.mu.Lock()
		sp.setRouterCanonicalLocked(&routerCanonicalState{
			PaneID: "w-canon:p1", Kind: "agy", Session: "sess-canon-new", Generation: 2, UpdatedAt: time.Now(),
		})
		sp.bypassVerified = map[string]bool{"w-old:p1": false, "w-canon:p1": true}
		sp.routerNeedsBypassRelaunch = true
		sp.routerBypassPane = "w-old:p1"
		sp.routerBypassSession = "sess-old-150k"
		sp.mu.Unlock()
		sp.s.herdr.Remember("w-canon:p1", routerName)

		if sp.relaunchRouterWithFlags(context.Background(), "w-old:p1", "agy", "sess-old-150k") {
			t.Fatal("relaunchRouterWithFlags must skip resurrecting an already-handed-over session")
		}

		panes, closed, started := mock.snapshot()
		if len(started) != 0 {
			t.Fatalf("expected 0 agent.start calls when skipping obsolete session, got %v", started)
		}
		if !slices.Contains(closed, "w-old") || slices.Contains(closed, "w-canon") {
			t.Fatalf("closed workspaces = %v, want only w-old closed and w-canon preserved", closed)
		}
		if len(panes) != 1 || panes[0].paneID != "w-canon:p1" {
			t.Fatalf("remaining panes = %+v, want solely canonical pane w-canon:p1", panes)
		}
		if got := sp.s.herdr.Name("w-canon:p1"); got != routerName {
			t.Fatalf("canonical pane name = %q, want %q", got, routerName)
		}
		if got := sp.s.herdr.Name("w-old:p1"); got != "" {
			t.Fatalf("obsolete pane name should be cleared, got %q", got)
		}
		sp.mu.Lock()
		needs := sp.routerNeedsBypassRelaunch
		_, oldVerified := sp.bypassVerified["w-old:p1"]
		sp.mu.Unlock()
		if needs || oldVerified {
			t.Fatalf("stale bypass state not cleaned up: needs=%v oldVerified=%v", needs, oldVerified)
		}
	})

	t.Run("ended handover session reappearing alone is retired without resuming old session", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		rdir := filepath.Join(dir, "router")
		mock := newRaceMockHerdr([]raceMockPane{
			{
				name: routerName, paneID: "w-old:p1", wsID: "w-old", kind: "agy", status: "idle",
				cwd: rdir, sess: "sess-old-150k", argv: []string{"agy", "--conversation", "sess-old-150k"},
			},
		})
		_, sp := newRaceTestSuper(t, dir, mock)
		seedEndedRouterSessionInDB(t, sp, "agy", "sess-old-150k")

		live := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "w-old:p1", Kind: "agy", Status: "idle", Session: "sess-old-150k", Ready: true},
		}
		removed := sp.reconcileLiveBypassFlags(context.Background(), live, true, time.Now())
		if !removed {
			t.Fatal("expected reconcileLiveBypassFlags to report retired obsolete sole router pane")
		}
		panes, closed, started := mock.snapshot()
		if len(started) != 0 {
			t.Fatalf("obsolete ended session must NOT be resumed via agent.start, got %v", started)
		}
		if !slices.Contains(closed, "w-old") || len(panes) != 0 {
			t.Fatalf("obsolete sole router pane must be closed cleanly: closed=%v panes=%+v", closed, panes)
		}
	})
}

// Not parallel: the first subtest swaps the process-wide agy binCache entry and
// waits on the real async router launch, so it runs alone, before the parallel phase.
func TestRouterRestartMid150KHandoverPreventsDualRouterRace(t *testing.T) {
	t.Run("hub restart mid-150K handover restores active_handover, blocks bypass resurrection, and completes cleanly", func(t *testing.T) {
		// The launch only checks agy exists (herdr is mocked); a fake keeps findBin
		// off the host PATH and its multi-second login-shell fallback.
		prevAgy, hadAgy := binCache.Load("agy")
		binCache.Store("agy", writeExecutable(t, t.TempDir(), "agy", "#!/bin/sh\nexit 0\n"))
		t.Cleanup(func() {
			if hadAgy {
				binCache.Store("agy", prevAgy)
			} else {
				binCache.Delete("agy")
			}
		})
		dir := t.TempDir()
		rdir := filepath.Join(dir, "router")
		now := time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)

		// Seed a 155K/1M ACP/agy usage transcript by using cursor or agy transcript;
		// here use agy transcript under temp HOME so checkHandoverAt triggers 150K handover.
		sid := "11111111-2222-4333-8444-555555555555"
		mock := newRaceMockHerdr([]raceMockPane{
			{
				name: routerName, paneID: "w-old:p1", wsID: "w-old", kind: "agy", status: "idle",
				cwd: rdir, sess: sid, argv: []string{"agy", "--conversation", sid},
			},
		})

		// Hub 1: persist active_handover right as 150K handover starts (as checkHandoverAt does).
		_, sp1 := newRaceTestSuper(t, dir, mock)
		h1 := &handover{at: now, kind: "agy", session: sid, pane: "w-old:p1", pct: 15}
		sp1.mu.Lock()
		sp1.handover = h1
		sp1.mu.Unlock()
		sp1.setActiveHandover(h1)

		// Verify persisted active_handover exists in SQLite before Hub restart.
		if _, ok := sp1.loadActiveHandover(); !ok {
			t.Fatal("expected active_handover persisted in SQLite")
		}

		// Hub 2: simulate Hub restart opening the same DB while w-old:p1 is restored bare (missing bypass flags).
		_, sp2 := newRaceTestSuper(t, dir, mock)
		var clockMu sync.Mutex
		curNow := now.Add(20 * time.Second)
		sp2.nowFn = func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return curNow
		}

		sp2.mu.Lock()
		restored := sp2.handover
		sp2.mu.Unlock()
		if restored == nil || restored.session != sid || restored.pane != "w-old:p1" {
			t.Fatalf("new Hub failed to restore active_handover: %+v", restored)
		}

		// Tick 1: old pane is still idle after 20s -> bypass self-heal must NOT resurrect sid!
		sp2.tick(context.Background())
		_, _, startedBefore := mock.snapshot()
		for _, args := range startedBefore {
			if slices.Contains(args, sid) {
				t.Fatalf("bypass self-heal must never resurrect handing-over session %s: %v", sid, args)
			}
		}

		// Even a direct relaunchRouterWithFlags call must refuse while active_handover is active.
		if sp2.relaunchRouterWithFlags(context.Background(), "w-old:p1", "agy", sid) {
			t.Fatal("direct relaunchRouterWithFlags must skip session in active_handover")
		}

		// Tick 2: advance past handover settle window -> finishHandover retires w-old:p1,
		// clears active_handover, archives sid, and launches a brand-new canonical router WITHOUT --conversation sid.
		clockMu.Lock()
		curNow = now.Add(100 * time.Second)
		clockMu.Unlock()
		sp2.tick(context.Background())

		waitUntil(t, 2*time.Second, "fresh canonical router launched after handover", func() bool {
			sp2.mu.Lock()
			defer sp2.mu.Unlock()
			return !sp2.routerLaunching && sp2.handover == nil
		})

		panes, closed, started := mock.snapshot()
		if !slices.Contains(closed, "w-old") {
			t.Fatalf("expected old handover workspace w-old closed, closed=%v", closed)
		}
		if len(started) != 1 {
			t.Fatalf("expected exactly 1 fresh router launch after handover, got %d (%v)", len(started), started)
		}
		if slices.Contains(started[0], "--conversation") || slices.Contains(started[0], sid) {
			t.Fatalf("fresh router after handover must not resume old session %s: %v", sid, started[0])
		}
		if len(panes) != 1 || panes[0].paneID == "w-old:p1" {
			t.Fatalf("expected single fresh canonical router pane, got %+v", panes)
		}
		if !sp2.isEndedRouterSession("agy", sid) {
			t.Fatalf("expected old session %s archived in ended_sessions", sid)
		}
		if _, ok := sp2.loadActiveHandover(); ok {
			t.Fatal("expected active_handover cleared after finishHandover")
		}
		sp2.mu.Lock()
		canon := sp2.routerCanonicalLocked()
		sp2.mu.Unlock()
		if canon == nil || canon.PaneID != panes[0].paneID {
			t.Fatalf("expected router_canonical updated to new pane %s, got %+v", panes[0].paneID, canon)
		}
	})

	t.Run("hub restart with duplicate old handover pane and newer canonical router deduplicates in both list orders", func(t *testing.T) {
		t.Parallel()
		for _, oldLast := range []bool{false, true} {
			oldLast := oldLast
			name := "old-first"
			if oldLast {
				name = "old-last"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				rdir := filepath.Join(dir, "router")
				oldPane := raceMockPane{
					name: routerName, paneID: "w-old:p1", wsID: "w-old", kind: "agy", status: "idle",
					cwd: rdir, sess: "sess-old-150k", argv: []string{"agy", "--conversation", "sess-old-150k"},
				}
				newPane := raceMockPane{
					name: routerName, paneID: "w-new:p1", wsID: "w-new", kind: "agy", status: "idle",
					cwd: rdir, sess: "sess-new-canon",
					argv: []string{"agy", "--conversation", "sess-new-canon", "--model", "gemini-4-neon-medium", "--dangerously-skip-permissions"},
				}
				initial := []raceMockPane{oldPane, newPane}
				if oldLast {
					initial = []raceMockPane{newPane, oldPane}
				}
				mock := newRaceMockHerdr(initial)
				_, sp := newRaceTestSuper(t, dir, mock)

				// Persist active_handover pointing to oldPane (simulating restart right after 150K handover).
				sp.setActiveHandover(&handover{
					at: time.Now().Add(-30 * time.Second), kind: "agy", session: "sess-old-150k", pane: "w-old:p1", pct: 15,
				})
				sp.mu.Lock()
				sp.handover = &handover{
					at: time.Now().Add(-30 * time.Second), kind: "agy", session: "sess-old-150k", pane: "w-old:p1", pct: 15,
				}
				sp.mu.Unlock()

				sp.tick(context.Background())

				panes, closed, started := mock.snapshot()
				if len(started) != 0 {
					t.Fatalf("must not start or resurrect any router when canonical router is already healthy, got %v", started)
				}
				if !slices.Contains(closed, "w-old") || slices.Contains(closed, "w-new") {
					t.Fatalf("closed=%v, want only w-old closed and w-new kept", closed)
				}
				if len(panes) != 1 || panes[0].paneID != "w-new:p1" {
					t.Fatalf("remaining panes = %+v, want solely canonical w-new:p1", panes)
				}
				if got := sp.s.herdr.Name("w-new:p1"); got != routerName {
					t.Fatalf("herdr canonical name = %q, want %q", got, routerName)
				}
				if sp.handingOver() {
					t.Fatal("superseded handover must be cleared once canonical router takes over")
				}
				if _, ok := sp.loadActiveHandover(); ok {
					t.Fatal("persisted active_handover must be cleared once superseded")
				}
				if !sp.isEndedRouterSession("agy", "sess-old-150k") {
					t.Fatal("superseded handover session must be archived in ended_sessions")
				}
			})
		}
	})

	t.Run("hub restart with orphaned active_handover whose old pane is already gone unblocks recovery", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		mock := newRaceMockHerdr(nil)
		_, sp := newRaceTestSuper(t, dir, mock)
		sp.setActiveHandover(&handover{
			at: time.Now().Add(-1 * time.Minute), kind: "agy", session: "sess-gone-150k", pane: "w-gone:p1", pct: 15,
		})
		sp.mu.Lock()
		sp.handover = &handover{
			at: time.Now().Add(-1 * time.Minute), kind: "agy", session: "sess-gone-150k", pane: "w-gone:p1", pct: 15,
		}
		sp.mu.Unlock()

		sp.tick(context.Background())

		if sp.handingOver() {
			t.Fatal("orphaned handover for gone pane must not wedge handingOver forever")
		}
		if _, ok := sp.loadActiveHandover(); ok {
			t.Fatal("persisted active_handover must be deleted when old pane is gone")
		}
		if !sp.isEndedRouterSession("agy", "sess-gone-150k") {
			t.Fatal("gone handover session must be archived in ended_sessions")
		}
	})
}

func TestRouterBypassSelfHealSkipsSupersededByCanonicalAndClearsStaleFlag(t *testing.T) {
	t.Parallel()

	t.Run("stale routerNeedsBypassRelaunch from old pane never kills newer healthy canonical pane", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		rdir := filepath.Join(dir, "router")
		mock := newRaceMockHerdr([]raceMockPane{
			{
				name: routerName, paneID: "w-new:p1", wsID: "w-new", kind: "agy", status: "idle",
				cwd: rdir, sess: "sess-new",
				argv: []string{"agy", "--model", "gemini-4-neon-medium", "--dangerously-skip-permissions"},
			},
		})
		_, sp := newRaceTestSuper(t, dir, mock)
		sp.mu.Lock()
		sp.routerNeedsBypassRelaunch = true
		sp.routerBypassPane = "w-old:p1"
		sp.routerBypassSession = "sess-old"
		sp.mu.Unlock()

		sp.tick(context.Background())

		panes, closed, started := mock.snapshot()
		if len(closed) != 0 || len(started) != 0 {
			t.Fatalf("healthy canonical pane must not be killed by stale flag from old pane: closed=%v started=%v", closed, started)
		}
		if len(panes) != 1 || panes[0].paneID != "w-new:p1" {
			t.Fatalf("panes = %+v, want intact w-new:p1", panes)
		}
		sp.mu.Lock()
		verified := sp.bypassVerified["w-new:p1"]
		needs := sp.routerNeedsBypassRelaunch
		sp.mu.Unlock()
		if !verified || needs {
			t.Fatalf("expected w-new:p1 verified and stale flag cleared (verified=%v needs=%v)", verified, needs)
		}
	})

	t.Run("Herdr.Remember keeps single local router mapping and ForgetPane preserves canonical", func(t *testing.T) {
		t.Parallel()
		h := newHerdr("", "hub", t.TempDir())
		h.Remember("w-old:p1", routerName)
		h.Remember("w-new:p1", routerName)
		if got := h.Name("w-old:p1"); got != "" {
			t.Fatalf("Remember(new, calico) must purge stale local mapping for w-old:p1, got %q", got)
		}
		if got := h.Name("w-new:p1"); got != routerName {
			t.Fatalf("canonical w-new:p1 name = %q, want %q", got, routerName)
		}
		h.ForgetPane("w-old:p1")
		if got := h.Name("w-new:p1"); got != routerName {
			t.Fatalf("ForgetPane(w-old:p1) must not disturb w-new:p1, got %q", got)
		}
	})
}

func TestColdStartMemoryPathsResolvedAndOpenSourceClean(t *testing.T) {
	t.Parallel()

	t.Run("sessionStart and ROUTER.md point directly to resolved router/memory paths through symlinks", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		realHome := filepath.Join(base, "storage", "userhome")
		symHome := filepath.Join(base, "home-link")
		if err := os.MkdirAll(realHome, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realHome, symHome); err != nil {
			t.Fatalf("symlink home: %v", err)
		}

		calicoRoot := filepath.Join(symHome, ".calico")
		srv := &Server{token: "tok", home: symHome, web: fstest.MapFS{}}
		sp := &Super{
			s:    srv,
			dir:  calicoRoot,
			bin:  "calico",
			st:   defaultState(symHome),
			subs: map[chan struct{}]bool{},
		}
		srv.sup = sp
		if err := sp.writeRouterFiles(); err != nil {
			t.Fatalf("writeRouterFiles: %v", err)
		}
		sp.ensureMemory()

		// Seed an open task and a lightweight unflushed prev pointer to verify all cold-start references.
		taskFile := filepath.Join(sp.memDir(), "tasks", "track-rollout.md")
		if err := os.WriteFile(taskFile, []byte("# Track rollout\n- Next: verify canary\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		sp.routerPrevUnflushed = &routerUnflushedPrev{
			Kind:       "agy",
			Session:    "prev-sess-1",
			HistoryRef: "h:abc123",
			Transcript: "/tmp/prev-transcript.jsonl",
		}
		sp.mu.Unlock()

		realRouterDir, err := filepath.EvalSymlinks(sp.routerDir())
		if err != nil {
			t.Fatal(err)
		}
		realMemDir, err := filepath.EvalSymlinks(sp.memDir())
		if err != nil {
			t.Fatal(err)
		}
		wantRouterDoc := filepath.ToSlash(filepath.Join(realRouterDir, "ROUTER.md"))
		wantMemBase := filepath.ToSlash(realMemDir)

		start := sp.sessionStart()
		if !strings.Contains(start, "If ROUTER.md is not already loaded") {
			t.Fatalf("sessionStart missing conditional ROUTER.md guard:\n%s", start)
		}

		expectedFiles := []string{
			wantRouterDoc,
			wantMemBase + "/instructions.md",
			wantMemBase + "/notes/index.md",
			wantMemBase + "/tasks/index.md",
			wantMemBase + "/messages.md",
		}
		for _, f := range expectedFiles {
			if !strings.Contains(start, f) {
				t.Fatalf("sessionStart missing resolved path %q:\n%s", f, start)
			}
			if _, err := os.Stat(filepath.FromSlash(f)); err != nil {
				t.Fatalf("resolved sessionStart path %q does not exist on disk: %v", f, err)
			}
		}
		if !strings.Contains(start, wantMemBase+"/tasks/<slug>.md") {
			t.Fatalf("sessionStart open-task pointer missing resolved tasks dir %q:\n%s", wantMemBase+"/tasks/<slug>.md", start)
		}

		// Must NOT point to the wrong parent ~/.calico/memory/* path.
		wrongParentMem := filepath.ToSlash(filepath.Join(realHome, ".calico", "memory")) + "/"
		if strings.Contains(start, wrongParentMem) {
			t.Fatalf("sessionStart must not reference parent dir %q:\n%s", wrongParentMem, start)
		}

		// handoverPrompt also points to the exact resolved router/memory/ directory.
		hp := sp.handoverPrompt(ctxUsage{Used: 152000, Window: 1000000})
		if !strings.Contains(hp, wantMemBase+"/") {
			t.Fatalf("handoverPrompt missing resolved router/memory dir %q:\n%s", wantMemBase+"/", hp)
		}

		// ROUTER.md uses compact generic ~/.calico/router/memory/ and replaces all placeholders.
		docBytes, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
		if err != nil {
			t.Fatal(err)
		}
		doc := string(docBytes)
		checkRouterDocBudget(t, docBytes)
		if re := regexp.MustCompile(`\{\{[^}]+\}\}`); re.MatchString(doc) {
			t.Fatalf("ROUTER.md has unreplaced placeholders: %v", re.FindAllString(doc, -1))
		}
		for _, want := range []string{
			"`~/.calico/router/memory/`",
			"under `router/`",
			"router/memory/",
		} {
			if !strings.Contains(doc, want) {
				t.Fatalf("ROUTER.md missing %q:\n%s", want, doc)
			}
		}

		// memoryRules allows both symlinked and resolved physical paths for Claude Code.
		rules := memoryRules(sp.routerDir())
		wantResolvedRule := "Read(//" + strings.TrimPrefix(realRouterDir, "/") + "/memory/**)"
		if !slices.Contains(rules, wantResolvedRule) {
			t.Fatalf("memoryRules missing resolved symlink rule %q (got %v)", wantResolvedRule, rules)
		}
	})

	t.Run("sessionStart gracefully falls back to relative paths when sp.dir is empty", func(t *testing.T) {
		t.Parallel()
		sp := &Super{st: defaultState("")}
		s := sp.sessionStart()
		for _, want := range []string{
			"read ROUTER.md; then read memory/instructions.md, memory/notes/index.md, memory/tasks/index.md, memory/messages.md",
		} {
			if !strings.Contains(s, want) {
				t.Fatalf("empty-dir sessionStart fallback missing %q:\n%s", want, s)
			}
		}
	})

	t.Run("open-source templates contain zero hardcoded personal paths", func(t *testing.T) {
		t.Parallel()
		for _, bad := range []string{"/Users/", "/home/", "/root/"} {
			if strings.Contains(routerDoc, bad) {
				t.Fatalf("routerDoc must not hardcode path fragment %q", bad)
			}
			if strings.Contains(memoryLayout, bad) {
				t.Fatalf("memoryLayout must not hardcode path fragment %q", bad)
			}
		}
	})
}

package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func stubLocalAgentList(t *testing.T, agents []string) {
	t.Helper()
	localAgentList.Lock()
	origList := localAgentList.list
	origAt := localAgentList.at
	origBusy := localAgentList.busy
	localAgentList.list = agents
	localAgentList.at = time.Now()
	localAgentList.busy = false
	localAgentList.Unlock()
	t.Cleanup(func() {
		localAgentList.Lock()
		localAgentList.list = origList
		localAgentList.at = origAt
		localAgentList.busy = origBusy
		localAgentList.Unlock()
	})
}

func TestReadHostCPUsAndLoad(t *testing.T) {
	stubMemGuardGlobals(t)
	orig := memGuardCPUs
	t.Cleanup(func() { memGuardCPUs = orig })
	memGuardCPUs = func() int { return 6 }

	memGuardGOOS, memGuardProcRoot = "linux", t.TempDir()
	if err := os.WriteFile(filepath.Join(memGuardProcRoot, "meminfo"), []byte("MemTotal: 33554432 kB\nMemAvailable: 16777216 kB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, ok := readHostMemory(); !ok || s.CPUs != 6 || s.Load1Known {
		t.Fatalf("without loadavg = %+v %v, want 6 CPUs and no load", s, ok)
	}
	if err := os.WriteFile(filepath.Join(memGuardProcRoot, "loadavg"), []byte("0.00 1.20 1.10 2/345 6789\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, ok := readHostMemory(); !ok || s.Load1 != 0 || !s.Load1Known {
		t.Fatalf("idle linux = %+v %v, want a known load of 0", s, ok)
	}

	for raw, want := range map[string]float64{"{ 1.23 1.45 1.67 }\n": 1.23, "7.80 5.1 4.2 1/2 3": 7.8, "": -1, "{ }": -1, "NaN 1 1": -1, "-1 0 0": -1} {
		got, ok := parseLoad1([]byte(raw))
		if ok != (want >= 0) || ok && got != want {
			t.Errorf("parseLoad1(%q) = %v %v, want %v", raw, got, ok, want)
		}
	}
}

func TestMemGuardSamplesHubAndRemoteNodeMetrics(t *testing.T) {
	stubMemGuardGlobals(t)

	// Remote node serves extended HostMemorySample over existing GET /api/node/memory.
	memGuardReadHostMemory = func() (HostMemorySample, bool) {
		return HostMemorySample{
			TotalBytes:     32 * herdrGiB,
			AvailableBytes: 25 * herdrGiB,
			CPUs:           8,
			Load1:          0.2,
			Load1Known:     true,
			OS:             "linux",
		}, true
	}
	nodeSrv := &Server{}
	nodeTS := httptest.NewServer(nodeSrv.NodeRoutes())
	defer nodeTS.Close()

	sp, _, _ := newPendingTestEnv(t)
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }
	sp.memGuard.readHostFn = func() (HostMemorySample, bool) {
		return HostMemorySample{
			TotalBytes:     32 * herdrGiB,
			AvailableBytes: 14 * herdrGiB,
			CPUs:           8,
			Load1:          7.8,
			Load1Known:     true,
			OS:             "linux",
		}, true
	}

	h := newHerdr("", "hub-host", sp.dir)
	h.attach(&Machine{
		ID:     "dev2",
		Name:   "dev2",
		Home:   "/home/dev",
		Online: true,
		client: rewriteHostClient(nodeTS),
	})
	sp.s.herdr = h

	sp.maybeRunMemGuard(context.Background(), nil, nil, now)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snaps := sp.machineStatuses()
		if len(snaps) == 2 {
			if snaps[""].CPUs != 8 || snaps[""].Load1 != 7.8 {
				t.Fatalf("hub cached sample = %+v", snaps[""])
			}
			if snaps["dev2"].CPUs != 8 || snaps["dev2"].Load1 != 0.2 || !snaps["dev2"].Load1Known {
				t.Fatalf("dev2 cached sample = %+v", snaps["dev2"])
			}
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for hub and remote node metrics to populate: %+v", sp.machineStatuses())
}

func TestCalicoListMachinesAndWorkersDisplay(t *testing.T) {
	stubLocalAgentList(t, []string{"claude", "codex"})

	sp, _, _ := newPendingTestEnv(t)
	now := time.Now()
	h := newHerdr("", "main-hub", sp.dir)
	h.attach(&Machine{ID: "m-dev2", Name: "dev2", Home: "/home/bob", Agents: []string{"codex", "claude"}, Online: true})
	h.attach(&Machine{ID: "m-off", Name: "dev3", Home: "/home/ci", Agents: []string{"claude"}, Online: false})
	sp.s.herdr = h

	sp.memGuard.mu.Lock()
	sp.memGuard.entryLocked("").recordSample(HostMemorySample{
		TotalBytes: 32 * herdrGiB, AvailableBytes: 14 * herdrGiB,
		CPUs: 8, Load1: 7.8, Load1Known: true,
	}, now, "")
	sp.memGuard.entryLocked("m-dev2").recordSample(HostMemorySample{
		TotalBytes: 32 * herdrGiB, AvailableBytes: 25 * herdrGiB,
		CPUs: 8, Load1: 0.2, Load1Known: true,
	}, now, "")
	sp.memGuard.mu.Unlock()

	sp.mu.Lock()
	sp.st.Workers["wk-local"] = &Worker{Name: "wk-local", Kind: "codex", Machine: "", Status: workerStatusWorking, Thread: mainThread, Task: "build hub", CreatedAt: now}
	sp.st.Workers["wk-remote"] = &Worker{Name: "wk-remote", Kind: "codex", Machine: "m-dev2", Status: workerStatusWorking, Thread: mainThread, Task: "run tests", CreatedAt: now}
	sp.st.Workers["wk-idle"] = &Worker{Name: "wk-idle", Kind: "claude", Machine: "m-dev2", Status: workerStatusIdle, Thread: mainThread, Task: "done task", CreatedAt: now}
	sp.mu.Unlock()

	out := sp.List()
	findLine := func(prefix string) string {
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, prefix) {
				return line
			}
		}
		return ""
	}

	hubLine := findLine("  hub ")
	for _, want := range []string{"cpus=8", "load=7.8", "avail=14.0GiB", "working=1", "agents=claude,codex"} {
		if !strings.Contains(hubLine, want) {
			t.Errorf("hub machine line missing %q:\n%s", want, hubLine)
		}
	}
	dev2Line := findLine("  m-dev2 ")
	for _, want := range []string{"online", "dev2", "cpus=8", "load=0.2", "avail=25.0GiB", "working=1", "agents=codex,claude"} {
		if !strings.Contains(dev2Line, want) {
			t.Errorf("dev2 machine line missing %q:\n%s", want, dev2Line)
		}
	}
	offLine := findLine("  m-off ")
	if !strings.Contains(offLine, "offline") || !strings.Contains(offLine, "agents=claude") {
		t.Errorf("offline machine line unexpected:\n%s", offLine)
	}
	if strings.Contains(offLine, "load=") || strings.Contains(offLine, "avail=") {
		t.Errorf("offline machine line should not show live load/avail:\n%s", offLine)
	}

	wkLocalLine := findLine(" wk-local ")
	if !strings.Contains(wkLocalLine, "@hub") {
		t.Errorf("wk-local line missing @hub:\n%s", wkLocalLine)
	}
	wkRemoteLine := findLine(" wk-remote ")
	if !strings.Contains(wkRemoteLine, "@m-dev2") {
		t.Errorf("wk-remote line missing @m-dev2:\n%s", wkRemoteLine)
	}
}

func TestAutoMachineSelectionCriticalSkipAndConcurrentSpread(t *testing.T) {
	t.Run("settings_accepts_auto_and_machineByName_normalizes_auto", func(t *testing.T) {
		s, sp, _ := newMemoryTestServer(t)
		h := s.Routes()

		if got := s.machineByName("AUTO"); got != "auto" {
			t.Fatalf("machineByName(AUTO) = %q, want auto", got)
		}
		if got := s.resolveDirMachine("auto"); got != "" {
			t.Fatalf("resolveDirMachine(auto) = %q, want empty (hub)", got)
		}

		req := httptest.NewRequest(http.MethodPatch, "/api/super/settings", strings.NewReader(`{"worker_machine":"AUTO","worker_cwd":"~/agent-workspace"}`))
		req.Header.Set("Authorization", "Bearer "+s.token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PATCH worker_machine=AUTO status=%d body=%s", rec.Code, rec.Body.String())
		}
		if st := sp.settings(); st.WorkerMachine != "auto" || st.WorkerCwd != "~/agent-workspace" {
			t.Fatalf("settings after PATCH auto = machine=%q cwd=%q, want auto / ~/agent-workspace", st.WorkerMachine, st.WorkerCwd)
		}
	})

	t.Run("formula_candidate_filtering_and_mem_guard_critical_skip", func(t *testing.T) {
		stubLocalAgentList(t, []string{"claude", "codex"})
		sp, _, _ := newPendingTestEnv(t)
		now := time.Now()
		sp.nowFn = func() time.Time { return now }

		h := newHerdr("", "hub-host", sp.dir)
		h.attach(&Machine{ID: "dev-busy", Name: "dev-busy", Home: "/home/a", Agents: []string{"codex"}, Online: true})
		h.attach(&Machine{ID: "dev-big", Name: "dev-big", Home: "/home/b", Agents: []string{"codex"}, Online: true})
		h.attach(&Machine{ID: "dev-crit", Name: "dev-crit", Home: "/home/c", Agents: []string{"codex"}, Online: true})
		h.attach(&Machine{ID: "dev-nocodex", Name: "dev-nocodex", Home: "/home/d", Agents: []string{"claude"}, Online: true})
		h.attach(&Machine{ID: "dev-empty", Name: "dev-empty", Home: "/home/e", Agents: []string{}, Online: true})
		h.attach(&Machine{ID: "dev-off", Name: "dev-off", Home: "/home/f", Agents: []string{"codex"}, Online: false})
		sp.s.herdr = h

		// Seed metrics:
		// - hub:      8c, load=4.0, w=2 -> (2+4)/8 = 0.75
		// - dev-busy: 8c, load=3.0, w=1 -> (1+3)/8 = 0.50
		// - dev-big:  16c, load=4.0, w=0 -> (0+4)/16 = 0.25 (WINNER!)
		// - dev-crit: 32c, load=0.0, w=0 -> score 0.0 BUT mem_guard Critical (MUST SKIP!)
		// - dev-nocodex / dev-empty: missing codex (MUST SKIP!)
		// - dev-off: offline (MUST SKIP!)
		sp.memGuard.mu.Lock()
		sp.memGuard.entryLocked("").recordSample(HostMemorySample{TotalBytes: 32 * herdrGiB, AvailableBytes: 16 * herdrGiB, CPUs: 8, Load1: 4.0, Load1Known: true}, now, "")
		sp.memGuard.entryLocked("dev-busy").recordSample(HostMemorySample{TotalBytes: 32 * herdrGiB, AvailableBytes: 16 * herdrGiB, CPUs: 8, Load1: 3.0, Load1Known: true}, now, "")
		sp.memGuard.entryLocked("dev-big").recordSample(HostMemorySample{TotalBytes: 64 * herdrGiB, AvailableBytes: 40 * herdrGiB, CPUs: 16, Load1: 4.0, Load1Known: true}, now, "")
		// Two consecutive critical samples trip memLevelCritical.
		critSample := HostMemorySample{TotalBytes: 64 * herdrGiB, AvailableBytes: 1 * herdrGiB, CPUs: 32, Load1: 0.0, Load1Known: true}
		sp.memGuard.entryLocked("dev-crit").recordSample(critSample, now.Add(-15*time.Second), "")
		sp.memGuard.entryLocked("dev-crit").recordSample(critSample, now, "")
		sp.memGuard.mu.Unlock()

		sp.mu.Lock()
		sp.st.Workers["w1"] = &Worker{Name: "w1", Kind: "codex", Machine: "", Status: workerStatusWorking}
		sp.st.Workers["w2"] = &Worker{Name: "w2", Kind: "codex", Machine: "", Status: workerStatusWorking}
		sp.st.Workers["w3"] = &Worker{Name: "w3", Kind: "codex", Machine: "dev-busy", Status: workerStatusWorking}
		sp.mu.Unlock()

		picked, release, err := sp.pickMachine("codex")
		if err != nil {
			t.Fatalf("pickMachine(codex) err = %v", err)
		}
		release()
		if picked != "dev-big" {
			t.Fatalf("pickMachine(codex) = %q, want dev-big", picked)
		}

		// Legacy node with Agents == nil is NOT falsely rejected.
		h.attach(&Machine{ID: "dev-legacy", Name: "dev-legacy", Home: "/home/l", Agents: nil, Online: true})
		sp.memGuard.mu.Lock()
		sp.memGuard.entryLocked("dev-legacy").recordSample(HostMemorySample{TotalBytes: 32 * herdrGiB, AvailableBytes: 24 * herdrGiB, CPUs: 8, Load1: 0.0, Load1Known: true}, now, "")
		sp.memGuard.mu.Unlock()
		pickedLegacy, releaseLegacy, err := sp.pickMachine("codex")
		if err != nil {
			t.Fatalf("pickMachine(legacy) err = %v", err)
		}
		releaseLegacy()
		if pickedLegacy != "dev-legacy" {
			t.Fatalf("pickMachine with idle legacy node = %q, want dev-legacy", pickedLegacy)
		}

		// When all codex-capable machines are critical or missing kind, return a clear error.
		stubLocalAgentList(t, []string{"claude"}) // remove codex from hub
		h.detach("dev-busy", nil)
		h.detach("dev-big", nil)
		h.detach("dev-legacy", nil)
		_, _, err = sp.pickMachine("codex")
		if err == nil {
			t.Fatal("expected error when no eligible machine exists, got nil")
		}
		if !strings.Contains(err.Error(), "dev-crit is short of memory") || !strings.Contains(err.Error(), "hub has no codex") {
			t.Fatalf("error should name the machines passed over and why, got: %v", err)
		}
	})

	t.Run("concurrent_burst_10_auto_spawns_spreads_evenly_across_idle_nodes", func(t *testing.T) {
		stubLocalAgentList(t, []string{"codex"})

		srv, sp, _, call := newSpawnCwdTestEnv(t, func(_, _ string) (string, string, *HerdrError) {
			return "hw1", "hw1:p1", nil
		})
		now := time.Now()
		sp.nowFn = func() time.Time { return now }

		// Attach 2 idle remote nodes (dev2, dev3) alongside idle hub (3 x 8c total).
		// Delay /api/node/ensure-dir slightly so concurrent spawns overlap in-flight
		// BEFORE sp.st.Workers is populated!
		for _, id := range []string{"dev2", "dev3"} {
			remoteHome := t.TempDir()
			remoteSock := filepath.Join(remoteHome, "herdr.sock")
			var seq int
			var seqMu sync.Mutex
			startFakeHerdrSocket(t, remoteSock, func(method string, params map[string]any) (any, *HerdrError, bool) {
				if method == "workspace.create" {
					seqMu.Lock()
					seq++
					n := seq
					seqMu.Unlock()
					wsID := fmt.Sprintf("rw-%s-%d", id, n)
					return map[string]any{
						"workspace": map[string]any{"workspace_id": wsID},
						"root_pane": map[string]any{"pane_id": wsID + ":p1"},
					}, nil, false
				}
				return map[string]any{}, nil, false
			})
			nodeSrv := &Server{herdr: newHerdr(remoteSock, id, remoteHome), home: remoteHome, node: true}
			baseMux := nodeSrv.NodeRoutes()
			slowMux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/node/ensure-dir" {
					time.Sleep(40 * time.Millisecond)
				}
				baseMux.ServeHTTP(w, r)
			})
			nodeTS := httptest.NewServer(slowMux)
			t.Cleanup(nodeTS.Close)

			srv.herdr.attach(&Machine{
				ID:     id,
				Name:   id,
				Home:   remoteHome,
				Agents: []string{"codex"},
				Online: true,
				conn:   &herdrConn{dial: unixDialer(remoteSock)},
				client: rewriteHostClient(nodeTS),
			})
		}

		sp.memGuard.mu.Lock()
		for _, id := range []string{"", "dev2", "dev3"} {
			sp.memGuard.entryLocked(id).recordSample(HostMemorySample{
				TotalBytes: 32 * herdrGiB, AvailableBytes: 24 * herdrGiB,
				CPUs: 8, Load1: 0.0, Load1Known: true,
			}, now, "")
		}
		sp.memGuard.mu.Unlock()

		// Also configure default WorkerMachine = "auto" and mix explicit & omitted machine.
		sp.mu.Lock()
		sp.st.Settings.WorkerMachine = "auto"
		sp.st.Settings.WorkerCwd = "~"
		sp.mu.Unlock()

		const totalSpawns = 10
		startCh := make(chan struct{})
		var wg sync.WaitGroup
		var resMu sync.Mutex
		counts := map[string]int{}
		var errs []string

		for i := range totalSpawns {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-startCh
				payload := map[string]any{
					"name": fmt.Sprintf("burst-%d", idx),
					"task": fmt.Sprintf("parallel task %d", idx),
				}
				if idx%2 == 0 {
					payload["machine"] = "auto"
				}
				rec := call(http.MethodPost, "/api/super/spawn", payload)
				if rec.Code != http.StatusAccepted {
					resMu.Lock()
					errs = append(errs, fmt.Sprintf("spawn %d status=%d body=%s", idx, rec.Code, rec.Body.String()))
					resMu.Unlock()
					return
				}
				var resp map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
					resMu.Lock()
					errs = append(errs, err.Error())
					resMu.Unlock()
					return
				}
				picked, _ := resp["machine"].(string)
				resMu.Lock()
				counts[picked]++
				resMu.Unlock()
			}(i)
		}
		close(startCh)
		wg.Wait()

		if len(errs) > 0 {
			t.Fatalf("concurrent auto spawns failed:\n%s", strings.Join(errs, "\n"))
		}
		if len(counts) != 3 {
			t.Fatalf("expected all 3 machines (hub, dev2, dev3) to receive work, got counts=%v", counts)
		}
		for _, m := range []string{"hub", "dev2", "dev3"} {
			if counts[m] < 3 || counts[m] > 4 {
				t.Fatalf("uneven spread across 3 idle 8c nodes for 10 concurrent spawns: %v", counts)
			}
		}
		// After all spawns complete, in-flight reservations must be cleanly drained to 0.
		sp.mu.Lock()
		leftover := len(sp.autoSpawning)
		sp.mu.Unlock()
		if leftover != 0 {
			t.Fatalf("expected autoSpawning to drain to 0, got %d entries", leftover)
		}

		// Synchronous spawn error (duplicate worker name) must also release autoSpawning cleanly.
		recDup := call(http.MethodPost, "/api/super/spawn", map[string]any{
			"name":    "burst-0",
			"machine": "auto",
			"task":    "duplicate name should fail cleanly without leaking autoSpawning",
		})
		if recDup.Code != http.StatusBadRequest {
			t.Fatalf("duplicate auto spawn status=%d, want 400: %s", recDup.Code, recDup.Body.String())
		}
		sp.mu.Lock()
		leftoverAfterErr := len(sp.autoSpawning)
		sp.mu.Unlock()
		if leftoverAfterErr != 0 {
			t.Fatalf("expected autoSpawning to stay 0 after sync error, got %d entries", leftoverAfterErr)
		}
	})
}

func TestCrossMachineDefaultCwdAndCreatedEmptyFlag(t *testing.T) {
	t.Run("defaultWorkerCwd", func(t *testing.T) {
		homes := []string{"/home/alice", "/var/home/alice"}
		for in, want := range map[string]string{
			"": "", "~": "~", "/home/alice": "~", "/home/alice/ws": "~/ws", "/var/home/alice/ws/sub": "~/ws/sub",
			"~/ws": "~/ws", "ws": "~/ws", "/opt/hub-only": "", "/home/alice2/ws": "", "~/../etc": "",
		} {
			if got := defaultWorkerCwd(in, homes...); got != want {
				t.Errorf("defaultWorkerCwd(%q) = %q, want %q", in, got, want)
			}
		}
	})

	t.Run("remote_spawn_aligns_default_cwd_and_reports_cwd_created_empty", func(t *testing.T) {
		stubLocalAgentList(t, []string{"codex"})

		remoteHome := t.TempDir()
		remoteSock := filepath.Join(remoteHome, "dev2-herdr.sock")
		var mu sync.Mutex
		var remoteCwds []string
		seq := 0
		startFakeHerdrSocket(t, remoteSock, func(method string, params map[string]any) (any, *HerdrError, bool) {
			if method == "workspace.create" {
				cwd, _ := params["cwd"].(string)
				mu.Lock()
				remoteCwds = append(remoteCwds, cwd)
				seq++
				n := seq
				mu.Unlock()
				return map[string]any{
					"workspace": map[string]any{"workspace_id": fmt.Sprintf("rw%d", n)},
					"root_pane": map[string]any{"pane_id": fmt.Sprintf("rw%d:p1", n)},
				}, nil, false
			}
			return map[string]any{}, nil, false
		})

		nodeSrv := &Server{herdr: newHerdr(remoteSock, "dev2", remoteHome), home: remoteHome, node: true}
		nodeTS := httptest.NewServer(nodeSrv.NodeRoutes())
		defer nodeTS.Close()

		srv, sp, hubHome, call := newSpawnCwdTestEnv(t, func(_, _ string) (string, string, *HerdrError) {
			return "hw1", "hw1:p1", nil
		})
		srv.herdr.attach(&Machine{
			ID:     "dev2",
			Name:   "dev2",
			Home:   remoteHome,
			Agents: []string{"codex"},
			Online: true,
			conn:   &herdrConn{dial: unixDialer(remoteSock)},
			client: rewriteHostClient(nodeTS),
		})

		// Default machine is Hub (""), default WorkerCwd is <hubHome>/agent-workspace.
		sp.mu.Lock()
		sp.st.Settings.WorkerMachine = ""
		sp.st.Settings.WorkerCwd = filepath.Join(hubHome, "agent-workspace")
		sp.mu.Unlock()

		// 1) First spawn on dev2 omitting --cwd -> maps to <remoteHome>/agent-workspace,
		// creates missing dir on dev2, and returns cwd_created_empty: true + machine: "dev2".
		wantRemoteDir := filepath.Join(remoteHome, "agent-workspace")
		rec1 := call(http.MethodPost, "/api/super/spawn", map[string]any{
			"name":    "align-first",
			"machine": "dev2",
			"task":    "first spawn on dev2 without explicit cwd",
		})
		if rec1.Code != http.StatusAccepted {
			t.Fatalf("first remote spawn = %d: %s", rec1.Code, rec1.Body.String())
		}
		var resp1 map[string]any
		if err := json.Unmarshal(rec1.Body.Bytes(), &resp1); err != nil {
			t.Fatal(err)
		}
		if resp1["machine"] != "dev2" {
			t.Fatalf("resp1 machine = %v, want dev2", resp1["machine"])
		}
		if resp1["cwd"] != wantRemoteDir {
			t.Fatalf("resp1 cwd = %v, want %q", resp1["cwd"], wantRemoteDir)
		}
		if resp1["cwd_created_empty"] != true {
			t.Fatalf("resp1 cwd_created_empty = %v, want true (full resp: %v)", resp1["cwd_created_empty"], resp1)
		}
		if !isDir(wantRemoteDir) {
			t.Fatalf("expected %s to exist on dev2", wantRemoteDir)
		}

		// 2) Second spawn on dev2 omitting --cwd -> dir ALREADY exists, so cwd_created_empty is OMITTED!
		rec2 := call(http.MethodPost, "/api/super/spawn", map[string]any{
			"name":    "align-second",
			"machine": "dev2",
			"task":    "second spawn on dev2 when dir already exists",
		})
		if rec2.Code != http.StatusAccepted {
			t.Fatalf("second remote spawn = %d: %s", rec2.Code, rec2.Body.String())
		}
		var resp2 map[string]any
		if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
			t.Fatal(err)
		}
		if resp2["cwd"] != wantRemoteDir {
			t.Fatalf("resp2 cwd = %v, want %q", resp2["cwd"], wantRemoteDir)
		}
		if _, present := resp2["cwd_created_empty"]; present {
			t.Fatalf("resp2 must omit cwd_created_empty when dir already existed: %v", resp2)
		}

		// 3) Hub default WorkerCwd outside home -> remote spawn omitting --cwd falls back safely to remoteHome (~)
		// and omits cwd_created_empty.
		outsideDir := t.TempDir()
		sp.mu.Lock()
		sp.st.Settings.WorkerCwd = outsideDir
		sp.mu.Unlock()
		rec3 := call(http.MethodPost, "/api/super/spawn", map[string]any{
			"name":    "outside-fallback",
			"machine": "dev2",
			"task":    "spawn on dev2 when default cwd is outside hub home",
		})
		if rec3.Code != http.StatusAccepted {
			t.Fatalf("outside fallback spawn = %d: %s", rec3.Code, rec3.Body.String())
		}
		var resp3 map[string]any
		if err := json.Unmarshal(rec3.Body.Bytes(), &resp3); err != nil {
			t.Fatal(err)
		}
		if resp3["cwd"] != remoteHome {
			t.Fatalf("resp3 cwd = %v, want remoteHome %q", resp3["cwd"], remoteHome)
		}
		if _, present := resp3["cwd_created_empty"]; present {
			t.Fatalf("resp3 must omit cwd_created_empty for ~: %v", resp3)
		}

		// auto placed on the hub (dev2 gone) uses the folder as set, outside home or not.
		sp.mu.Lock()
		sp.st.Settings.WorkerMachine = machineAuto
		sp.mu.Unlock()
		srv.herdr.detach("dev2", nil)
		recAuto := call(http.MethodPost, "/api/super/spawn", map[string]any{"name": "auto-hub", "task": "auto on the hub"})
		var respAuto map[string]any
		if err := json.Unmarshal(recAuto.Body.Bytes(), &respAuto); err != nil || respAuto["machine"] != "hub" || respAuto["cwd"] != outsideDir {
			t.Fatalf("auto on the hub = %d %v, want the hub in %s", recAuto.Code, respAuto, outsideDir)
		}

		// 4) A spawn on the hub names no machine and does not set cwd_created_empty.
		localFresh := filepath.Join(hubHome, "local-new-dir")
		rec4 := call(http.MethodPost, "/api/super/spawn", map[string]any{
			"name":    "local-fresh",
			"machine": "hub",
			"cwd":     localFresh,
			"task":    "local hub spawn in new dir",
		})
		if rec4.Code != http.StatusAccepted {
			t.Fatalf("local fresh spawn = %d: %s", rec4.Code, rec4.Body.String())
		}
		var resp4 map[string]any
		if err := json.Unmarshal(rec4.Body.Bytes(), &resp4); err != nil {
			t.Fatal(err)
		}
		if resp4["machine"] != nil {
			t.Fatalf("resp4 machine = %v, want none", resp4["machine"])
		}
		if _, present := resp4["cwd_created_empty"]; present {
			t.Fatalf("local hub spawn must omit cwd_created_empty: %v", resp4)
		}
	})
}

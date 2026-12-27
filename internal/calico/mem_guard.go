package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	memWarnPctEnv        = "CALICO_MEM_WARN_PCT"
	workerRSSWarnEnv     = "CALICO_WORKER_RSS_WARN"
	workerRSSMaxEnv      = "CALICO_WORKER_RSS_MAX"
	memGuardRef          = "mem-guard"
	memCacheTTL          = 15 * time.Second
	memStaleTTL          = 60 * time.Second
	memRemoteTimeout     = 2 * time.Second
	memAlertCooldown     = 15 * time.Minute
	memWarnAlertCooldown = 2 * time.Hour
	memRSSNormalInterval = 30 * time.Second
	memConfirmSamples    = 2
	memWarnIdleLimit     = 2 * time.Minute
	memCritIdleLimit     = 30 * time.Second
	memWarnFloorLarge    = 4 * herdrGiB
	memWarnFloorSmall    = 2 * herdrGiB
	memWarnFloorDesktop  = 1536 * herdrMiB
	memWarnDesktopMax    = 16 * herdrGiB
	memWarnSmallHostMax  = 32 * herdrGiB
	memCritFloor         = 2 * herdrGiB
	memCritFloorDesktop  = 1 * herdrGiB
	memWorkerRSSWarnCap  = 48 * herdrGiB
	memWorkerRSSHardCap  = 64 * herdrGiB
	memHysteresisMinGap  = 512 * herdrMiB
	memMaxNodeQueryPIDs  = 32
)

var (
	memGuardGOOS           = runtime.GOOS
	memGuardProcRoot       = "/proc"
	memGuardCgroupRoot     = "/sys/fs/cgroup"
	memGuardGetenv         = os.Getenv
	memGuardReadHostMemory = readHostMemory
	memGuardReadTreeRSS    = readProcessTreeRSSMap
	memGuardRunCmd         = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, name, args...).Output()
	}
	memGuardSelfPID = os.Getpid
	memGuardCPUs    = func() int { return runtime.GOMAXPROCS(0) } // a container's CPU quota counts
)

// HostMemorySample captures a point-in-time RAM, CPU count and load snapshot (Linux /proc + cgroup v2 scope or macOS sysctl+vm_stat).
type HostMemorySample struct {
	TotalBytes         uint64    `json:"total_bytes"`
	AvailableBytes     uint64    `json:"available_bytes"`
	HostTotalBytes     uint64    `json:"host_total_bytes,omitempty"`
	CgroupLimitBytes   uint64    `json:"cgroup_limit_bytes,omitempty"`
	CgroupCurrentBytes uint64    `json:"cgroup_current_bytes,omitempty"`
	SwapTotalBytes     uint64    `json:"swap_total_bytes,omitempty"`
	SwapFreeBytes      uint64    `json:"swap_free_bytes,omitempty"`
	PSISomeAvg10       float64   `json:"psi_some_avg10,omitempty"`
	PSIFullAvg10       float64   `json:"psi_full_avg10,omitempty"`
	CPUs               int       `json:"cpus,omitempty"` // 0 from an older node
	Load1              float64   `json:"load1,omitempty"`
	Load1Known         bool      `json:"load1_known,omitempty"`
	SampledAt          time.Time `json:"sampled_at,omitempty"`
	OS                 string    `json:"os,omitempty"`
}

type nodeMemoryResponse struct {
	HostMemorySample
	TreeRSS map[int]uint64 `json:"tree_rss,omitempty"`
}

type memLevel uint8

const (
	memLevelNormal memLevel = iota
	memLevelWarning
	memLevelCritical
)

func (l memLevel) String() string {
	switch l {
	case memLevelWarning:
		return "warning"
	case memLevelCritical:
		return "critical"
	default:
		return "normal"
	}
}

type memThresholds struct {
	WarnEnter, WarnExit, CritEnter, CritExit uint64
}

type workerRSSStat struct {
	Name, Machine, PaneID, WorkspaceID string
	Worker                             *Worker
	CreatedAt, SampledAt               time.Time
	Managed                            bool
	ShellPID                           int
	RSSBytes                           uint64
}

type machineMemState struct {
	sample                    HostMemorySample
	valid, refreshing         bool
	fetchedAt, lastAttemptAt  time.Time
	lastRSSCheck              time.Time
	level, pendingLevel       memLevel
	pendingStreak             int
	transitionSeq             uint64
	lastWarnAlert, lastCritAt time.Time
	lastWarnAlertSeq          uint64
	lastRSSWarn               map[string]time.Time
	rssHardStreak             map[string]int
	rssCursor                 int
	oomAdjSynced              map[string]bool
	oomAdjLogged              bool
}

// memGuardState tracks per-machine memory samples, hysteresis state, and alert
// cooldowns. Zero-value safe; uses its own mutex and never nests with Super.mu
// or holds locks across HTTP/proc/exec I/O.
type memGuardState struct {
	mu                                              sync.Mutex
	machines                                        map[string]*machineMemState
	cacheTTL, staleTTL, alertCooldown, rssNormalInt time.Duration // optional test overrides
	warnAlertCooldown                               time.Duration // optional test override
	readHostFn                                      func() (HostMemorySample, bool)
	readTreeRSSFn                                   func([]int) map[int]uint64
	getenvFn                                        func(string) string
}

func (mg *memGuardState) entryLocked(machine string) *machineMemState {
	if mg.machines == nil {
		mg.machines = map[string]*machineMemState{}
	}
	if mg.machines[machine] == nil {
		mg.machines[machine] = &machineMemState{}
	}
	return mg.machines[machine]
}

func (mg *memGuardState) readHost() (HostMemorySample, bool) {
	if mg != nil && mg.readHostFn != nil {
		return mg.readHostFn()
	}
	return memGuardReadHostMemory()
}

func (mg *memGuardState) readTreeRSS(pids []int) map[int]uint64 {
	if mg != nil && mg.readTreeRSSFn != nil {
		return mg.readTreeRSSFn(pids)
	}
	return memGuardReadTreeRSS(pids)
}

func (mg *memGuardState) getenv(k string) string {
	if mg != nil && mg.getenvFn != nil {
		return mg.getenvFn(k)
	}
	return memGuardGetenv(k)
}

func parseMemValueBytes(fields []string) (uint64, bool) {
	if len(fields) == 0 {
		return 0, false
	}
	n, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil {
		return 0, false
	}
	mult := uint64(1)
	if len(fields) >= 2 {
		switch strings.ToLower(fields[1]) {
		case "kb", "kib", "k":
			mult = 1 << 10
		case "mb", "mib", "m":
			mult = 1 << 20
		case "gb", "gib", "g":
			mult = 1 << 30
		case "b":
			mult = 1
		default:
			return 0, false
		}
	}
	if mult > 1 && n > math.MaxUint64/mult {
		return 0, false
	}
	return n * mult, true
}

func parseLinuxMemInfo(raw string) (HostMemorySample, bool) {
	var s HostMemorySample
	var memFree, buffers, cached uint64
	hasAvail, hasFree := false, false
	for _, line := range strings.Split(raw, "\n") {
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v, vok := parseMemValueBytes(strings.Fields(rest))
		if !vok {
			continue
		}
		switch key {
		case "MemTotal":
			s.TotalBytes = v
		case "MemAvailable":
			s.AvailableBytes, hasAvail = v, true
		case "MemFree":
			memFree, hasFree = v, true
		case "Buffers":
			buffers = v
		case "Cached":
			cached = v
		case "SwapTotal":
			s.SwapTotalBytes = v
		case "SwapFree":
			s.SwapFreeBytes = v
		}
	}
	// Fail open when critical fields are missing; never treat missing values as 0 available.
	if s.TotalBytes == 0 || (!hasAvail && !hasFree) {
		return HostMemorySample{}, false
	}
	if !hasAvail {
		s.AvailableBytes = memFree + buffers + cached
	}
	s.AvailableBytes = min(s.AvailableBytes, s.TotalBytes)
	return s, true
}

func parseLinuxPSIMemory(raw string) (someAvg10, fullAvg10 float64) {
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		var dst *float64
		if fields[0] == "some" {
			dst = &someAvg10
		} else if fields[0] == "full" {
			dst = &fullAvg10
		} else {
			continue
		}
		for _, tok := range fields[1:] {
			if valStr, ok := strings.CutPrefix(tok, "avg10="); ok {
				if v, err := strconv.ParseFloat(valStr, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 {
					*dst = v
				}
				break
			}
		}
	}
	return someAvg10, fullAvg10
}

func parseDarwinVMStat(raw string, memTotal uint64) (HostMemorySample, bool) {
	if memTotal == 0 {
		return HostMemorySample{}, false
	}
	pageSize := uint64(4096)
	var freeP, inactiveP, specP, purgeableP uint64
	found := false
	for _, line := range strings.Split(raw, "\n") {
		if idx := strings.Index(line, "page size of "); idx >= 0 {
			if f := strings.Fields(line[idx+len("page size of "):]); len(f) > 0 {
				if ps, err := strconv.ParseUint(f[0], 10, 64); err == nil && ps > 0 {
					pageSize = ps
				}
			}
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimRight(strings.TrimSpace(val), "."), 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(key) {
		case "Pages free":
			freeP, found = n, true
		case "Pages inactive":
			inactiveP, found = n, true
		case "Pages speculative":
			specP, found = n, true
		case "Pages purgeable":
			purgeableP, found = n, true
		}
	}
	if !found {
		return HostMemorySample{}, false
	}
	// Include instantly reclaimable purgeable pages on macOS while clamping to
	// physical RAM in an overflow-safe way.
	var availBytes uint64
	for _, pages := range []uint64{freeP, inactiveP, specP, purgeableP} {
		if pages > memTotal/pageSize || pages*pageSize >= memTotal-availBytes {
			availBytes = memTotal
			break
		}
		availBytes += pages * pageSize
	}
	return HostMemorySample{TotalBytes: memTotal, AvailableBytes: availBytes}, true
}

func readCgroupV2BudgetForRelPath(cgroupRoot, rel string) (limitBytes, currentBytes, availBytes uint64, ok bool) {
	if cgroupRoot == "" {
		return 0, 0, 0, false
	}
	curRel := strings.Trim(rel, "/")
	for {
		dir := cgroupRoot
		if curRel != "" {
			dir = filepath.Join(cgroupRoot, filepath.FromSlash(curRel))
		}
		if rawMax, err := os.ReadFile(filepath.Join(dir, "memory.max")); err == nil {
			ms := strings.TrimSpace(string(rawMax))
			if ms != "" && ms != "max" {
				if maxB, perr := strconv.ParseUint(ms, 10, 64); perr == nil && maxB > 0 {
					if rawCur, cerr := os.ReadFile(filepath.Join(dir, "memory.current")); cerr == nil {
						if curB, uerr := strconv.ParseUint(strings.TrimSpace(string(rawCur)), 10, 64); uerr == nil {
							var avail uint64
							if maxB > curB {
								avail = maxB - curB
							}
							if !ok || avail < availBytes || (avail == availBytes && maxB < limitBytes) {
								limitBytes, currentBytes, availBytes, ok = maxB, curB, avail, true
							}
						}
					}
				}
			}
		}
		if curRel == "" {
			break
		}
		if idx := strings.LastIndexByte(curRel, '/'); idx >= 0 {
			curRel = curRel[:idx]
		} else {
			curRel = ""
		}
	}
	return limitBytes, currentBytes, availBytes, ok
}

func findLocalHerdrServerPIDs(procRoot string) []int {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil
	}
	wantUID := strconv.Itoa(herdrGetUID())
	selfPID := memGuardSelfPID()
	var pids []int
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 1 || pid == selfPID {
			continue
		}
		rawCmd, err := os.ReadFile(filepath.Join(procRoot, e.Name(), "cmdline"))
		if err != nil || len(rawCmd) == 0 {
			continue
		}
		args := strings.Split(strings.TrimRight(string(rawCmd), "\x00"), "\x00")
		if len(args) < 2 || filepath.Base(args[0]) != "herdr" || args[1] != "server" {
			continue
		}
		if rawStatus, serr := os.ReadFile(filepath.Join(procRoot, e.Name(), "status")); serr == nil {
			matchedUID := true
			for _, line := range strings.Split(string(rawStatus), "\n") {
				if rest, ok := strings.CutPrefix(line, "Uid:"); ok {
					if f := strings.Fields(rest); len(f) > 0 && f[0] != wantUID {
						matchedUID = false
					}
					break
				}
			}
			if !matchedUID {
				continue
			}
		}
		pids = append(pids, pid)
	}
	return pids
}

// applyLocalCgroupV2Limit intersects host RAM availability with any active
// cgroup v2 memory.max budget on the current process or the local herdr server
// scope so software watermarks trip before the kernel OOM-kills inside a scope.
func applyLocalCgroupV2Limit(s HostMemorySample, procRoot, cgroupRoot string) HostMemorySample {
	if s.TotalBytes == 0 || procRoot == "" || cgroupRoot == "" {
		return s
	}
	if _, err := os.ReadFile(filepath.Join(cgroupRoot, "cgroup.controllers")); err != nil {
		return s
	}
	seenRel := map[string]bool{}
	var rels []string
	addCgroupFile := func(path string) {
		raw, err := os.ReadFile(path)
		if err != nil {
			return
		}
		rel := parseUnifiedCgroupRelPath(string(raw))
		if !seenRel[rel] {
			seenRel[rel] = true
			rels = append(rels, rel)
		}
	}
	addCgroupFile(filepath.Join(procRoot, "self", "cgroup"))
	for _, pid := range findLocalHerdrServerPIDs(procRoot) {
		addCgroupFile(filepath.Join(procRoot, strconv.Itoa(pid), "cgroup"))
	}
	var bestLimit, bestCur, bestAvail uint64
	found := false
	for _, rel := range rels {
		lim, cur, avail, ok := readCgroupV2BudgetForRelPath(cgroupRoot, rel)
		if !ok {
			continue
		}
		if !found || avail < bestAvail || (avail == bestAvail && lim < bestLimit) {
			bestLimit, bestCur, bestAvail, found = lim, cur, avail, true
		}
	}
	if !found {
		return s
	}
	s.CgroupLimitBytes = bestLimit
	s.CgroupCurrentBytes = bestCur
	if bestLimit < s.TotalBytes {
		s.HostTotalBytes = s.TotalBytes
		s.TotalBytes = bestLimit
	}
	s.AvailableBytes = min(min(s.AvailableBytes, bestAvail), s.TotalBytes)
	return s
}

// parseLoad1 is the 1-minute load average from /proc/loadavg, or macOS's
// `sysctl -n vm.loadavg` ("{ 1.23 1.45 1.67 }").
func parseLoad1(raw []byte) (float64, bool) {
	f := strings.Fields(strings.Trim(string(raw), "{} \n"))
	if len(f) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(f[0], 64)
	return v, err == nil && v >= 0 && !math.IsInf(v, 0)
}

// readHostMemory samples host RAM, CPUs and load across Linux (/proc/meminfo + optional PSI +
// cgroup v2 scope limit) and macOS (sysctl + vm_stat, zero CGO).
func readHostMemory() (HostMemorySample, bool) {
	switch memGuardGOOS {
	case "linux":
		data, err := os.ReadFile(filepath.Join(memGuardProcRoot, "meminfo"))
		if err != nil {
			return HostMemorySample{}, false
		}
		s, ok := parseLinuxMemInfo(string(data))
		if !ok {
			return HostMemorySample{}, false
		}
		if psi, err := os.ReadFile(filepath.Join(memGuardProcRoot, "pressure", "memory")); err == nil {
			s.PSISomeAvg10, s.PSIFullAvg10 = parseLinuxPSIMemory(string(psi))
		}
		s = applyLocalCgroupV2Limit(s, memGuardProcRoot, memGuardCgroupRoot)
		if raw, err := os.ReadFile(filepath.Join(memGuardProcRoot, "loadavg")); err == nil {
			s.Load1, s.Load1Known = parseLoad1(raw)
		}
		s.OS, s.CPUs, s.SampledAt = "linux", memGuardCPUs(), time.Now().UTC()
		return s, true
	case "darwin":
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		rawTotal, err := memGuardRunCmd(ctx, "sysctl", "-n", "hw.memsize")
		if err != nil {
			return HostMemorySample{}, false
		}
		total, err := strconv.ParseUint(strings.TrimSpace(string(rawTotal)), 10, 64)
		if err != nil || total == 0 {
			return HostMemorySample{}, false
		}
		rawVM, err := memGuardRunCmd(ctx, "vm_stat")
		if err != nil {
			return HostMemorySample{}, false
		}
		s, ok := parseDarwinVMStat(string(rawVM), total)
		if !ok {
			return HostMemorySample{}, false
		}
		if raw, err := memGuardRunCmd(ctx, "sysctl", "-n", "vm.loadavg"); err == nil {
			s.Load1, s.Load1Known = parseLoad1(raw)
		}
		s.OS, s.CPUs, s.SampledAt = "darwin", memGuardCPUs(), time.Now().UTC()
		return s, true
	default:
		return HostMemorySample{}, false
	}
}

// ---- Process tree RSS aggregation (cross cgroup v1/v2 & macOS) ----

func parseLinuxProcStatus(raw string) (ppid int, rssBytes uint64, ok bool) {
	hasPPid := false
	for sc := bufio.NewScanner(strings.NewReader(raw)); sc.Scan(); {
		line := sc.Text()
		if rest, matched := strings.CutPrefix(line, "PPid:"); matched {
			if p, err := strconv.Atoi(strings.TrimSpace(rest)); err == nil {
				ppid, hasPPid = p, true
			}
		} else if rest, matched := strings.CutPrefix(line, "VmRSS:"); matched {
			if v, vok := parseMemValueBytes(strings.Fields(rest)); vok {
				rssBytes = v
			}
			if hasPPid {
				break
			}
		}
	}
	return ppid, rssBytes, hasPPid
}

func readLinuxProcTree(procRoot string) (map[int][]int, map[int]uint64) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, nil
	}
	children, rss := make(map[int][]int, 256), make(map[int]uint64, 256)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(procRoot, e.Name(), "status"))
		if err != nil {
			continue
		}
		if ppid, bytes, ok := parseLinuxProcStatus(string(data)); ok {
			children[ppid] = append(children[ppid], pid)
			rss[pid] = bytes
		}
	}
	return children, rss
}

func parsePSProcessTree(raw string) (map[int][]int, map[int]uint64) {
	children, rss := make(map[int][]int, 256), make(map[int]uint64, 256)
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		ppid, e2 := strconv.Atoi(f[1])
		rssKB, e3 := strconv.ParseUint(f[2], 10, 64)
		if e1 != nil || e2 != nil || e3 != nil || pid <= 0 {
			continue
		}
		children[ppid] = append(children[ppid], pid)
		rss[pid] = rssKB * 1024
	}
	return children, rss
}

func aggregateTreeRSS(rootPIDs []int, children map[int][]int, rss map[int]uint64) map[int]uint64 {
	out := make(map[int]uint64, len(rootPIDs))
	for _, root := range rootPIDs {
		if root <= 0 {
			continue
		}
		visited := map[int]bool{root: true}
		var sum uint64
		for q := []int{root}; len(q) > 0; q = q[1:] {
			cur := q[0]
			sum += rss[cur]
			for _, ch := range children[cur] {
				if ch > 0 && !visited[ch] {
					visited[ch] = true
					q = append(q, ch)
				}
			}
		}
		out[root] = sum
	}
	return out
}

func readProcessTreeRSSMap(rootPIDs []int) map[int]uint64 {
	if len(rootPIDs) == 0 {
		return nil
	}
	switch memGuardGOOS {
	case "linux":
		ch, rss := readLinuxProcTree(memGuardProcRoot)
		if len(rss) == 0 {
			return nil
		}
		return aggregateTreeRSS(rootPIDs, ch, rss)
	case "darwin":
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		raw, err := memGuardRunCmd(ctx, "ps", "-axo", "pid=,ppid=,rss=")
		if err != nil {
			return nil
		}
		ch, rss := parsePSProcessTree(string(raw))
		if len(rss) == 0 {
			return nil
		}
		return aggregateTreeRSS(rootPIDs, ch, rss)
	default:
		return nil
	}
}

// ---- Remote Node API (GET /api/node/memory) ----

func (s *Server) handleNodeMemory(w http.ResponseWriter, r *http.Request) {
	sample, ok := memGuardReadHostMemory()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "host memory unavailable"})
		return
	}
	resp := nodeMemoryResponse{HostMemorySample: sample}
	if rawPIDs := strings.TrimSpace(r.URL.Query().Get("pids")); rawPIDs != "" {
		var pids []int
		for _, tok := range strings.Split(rawPIDs, ",") {
			if len(pids) >= memMaxNodeQueryPIDs {
				break
			}
			if pid, err := strconv.Atoi(strings.TrimSpace(tok)); err == nil && pid > 0 {
				pids = append(pids, pid)
			}
		}
		if len(pids) > 0 {
			resp.TreeRSS = memGuardReadTreeRSS(pids)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) fetchRemoteNodeMemory(ctx context.Context, machine string, pids []int) (nodeMemoryResponse, bool) {
	if s == nil || s.herdr == nil || machine == "" {
		return nodeMemoryResponse{}, false
	}
	client, err := s.herdr.Client(machine)
	if err != nil || client == nil {
		return nodeMemoryResponse{}, false
	}
	tctx, cancel := context.WithTimeout(ctx, memRemoteTimeout)
	defer cancel()
	endpoint := "http://node/api/node/memory"
	if len(pids) > 0 {
		parts := make([]string, 0, min(len(pids), memMaxNodeQueryPIDs))
		for _, pid := range pids {
			if pid > 0 {
				parts = append(parts, strconv.Itoa(pid))
				if len(parts) >= memMaxNodeQueryPIDs {
					break
				}
			}
		}
		if len(parts) > 0 {
			endpoint += "?pids=" + strings.Join(parts, ",")
		}
	}
	req, err := http.NewRequestWithContext(tctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nodeMemoryResponse{}, false
	}
	resp, err := client.Do(req)
	if err != nil {
		return nodeMemoryResponse{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nodeMemoryResponse{}, false
	}
	var out nodeMemoryResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.TotalBytes == 0 {
		return nodeMemoryResponse{}, false
	}
	return out, true
}

// ---- Watermarks, hysteresis, 2-sample confirmation & worker RSS thresholds ----

func pctBytes(total uint64, pct float64) uint64 {
	if total == 0 || pct <= 0 {
		return 0
	}
	return uint64(float64(total) * (pct / 100.0))
}

func calcMemThresholds(totalBytes uint64, warnPctEnv string) (memThresholds, bool) {
	if totalBytes == 0 {
		return memThresholds{}, false
	}
	isDesktop := totalBytes <= memWarnDesktopMax
	warnPct := 15.0
	warnExitDelta := 4.0
	if isDesktop {
		// Small desktop/laptop hosts (<=16 GiB) routinely sit around 12-19%
		// available RAM under browser + IM workloads; relax Warning hysteresis
		// to avoid chronic false positives while preserving reliable Critical
		// OOM protection.
		warnPct = 10.0
		warnExitDelta = 3.0
	}
	if s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(warnPctEnv), "%")); s != "" {
		if v, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 && v <= 95 {
			warnPct = v
		}
	}
	warnFloor := memWarnFloorLarge
	if isDesktop {
		warnFloor = memWarnFloorDesktop
	} else if totalBytes < memWarnSmallHostMax {
		warnFloor = memWarnFloorSmall
	}
	warnFloor = min(warnFloor, totalBytes/3)
	warnEnter := max(pctBytes(totalBytes, warnPct), warnFloor)

	critPct := 8.0
	if warnPct < 13.5 {
		critPct = warnPct * 0.6
	}
	// Guarantee a non-empty Warning band between Critical and Warning even on
	// small hosts while preserving the 2 GiB Critical floor on > 16 GiB hosts.
	minBand := min(400*herdrMiB, max(uint64(2), warnEnter/4))
	critCap := warnEnter - minBand
	baseCritFloor := uint64(memCritFloor)
	if isDesktop {
		baseCritFloor = memCritFloorDesktop
	}
	critFloor := min(baseCritFloor, critCap)
	critEnter := min(max(pctBytes(totalBytes, critPct), critFloor), critCap)
	if critEnter == 0 {
		critEnter = max(uint64(1), warnEnter/2)
	}

	critGap := min(memHysteresisMinGap, max(uint64(1), (warnEnter-critEnter)/2))
	critExitPct := min(12.0, critPct*1.5)
	critExit := max(pctBytes(totalBytes, critExitPct), critEnter+critGap)
	if critExit > warnEnter {
		critExit = warnEnter
	}

	warnGap := min(memHysteresisMinGap, max(uint64(1), (totalBytes-warnEnter)/4))
	warnExit := max(pctBytes(totalBytes, min(warnPct+warnExitDelta, 98.0)), warnEnter+warnGap)
	if warnExit >= totalBytes {
		warnExit = warnEnter + max(uint64(1), (totalBytes-warnEnter)/2)
	}
	return memThresholds{WarnEnter: warnEnter, WarnExit: warnExit, CritEnter: critEnter, CritExit: critExit}, true
}

func classifyMemCandidate(cur memLevel, avail uint64, th memThresholds) memLevel {
	switch {
	case avail < th.CritEnter || (cur == memLevelCritical && avail < th.CritExit):
		return memLevelCritical
	case avail < th.WarnEnter || (cur >= memLevelWarning && avail < th.WarnExit):
		// Recovering from Critical above CritExit still respects WarnExit hysteresis.
		return memLevelWarning
	default:
		return memLevelNormal
	}
}

func (m *machineMemState) recordSample(sample HostMemorySample, now time.Time, warnPctEnv string) (prevLevel, newLevel memLevel, changed bool) {
	prevLevel = m.level
	m.sample = sample
	m.valid = sample.TotalBytes > 0
	m.fetchedAt = now
	m.lastAttemptAt = now
	th, ok := calcMemThresholds(sample.TotalBytes, warnPctEnv)
	if !ok {
		return prevLevel, m.level, false
	}
	cand := classifyMemCandidate(m.level, sample.AvailableBytes, th)
	if cand == m.level {
		m.pendingLevel, m.pendingStreak = m.level, 0
		return prevLevel, m.level, false
	}
	if cand == m.pendingLevel {
		m.pendingStreak++
	} else if cand > m.level && m.pendingLevel > m.level && m.pendingStreak >= memConfirmSamples-1 {
		// Normal -> Warning(1) -> Critical(2): 2 consecutive samples below warnEnter confirms Warning immediately.
		m.level, m.pendingLevel, m.pendingStreak = min(cand, m.pendingLevel), cand, 1
		if m.level != prevLevel {
			m.transitionSeq++
			return prevLevel, m.level, true
		}
		return prevLevel, m.level, false
	} else {
		m.pendingLevel, m.pendingStreak = cand, 1
	}
	if m.pendingStreak >= memConfirmSamples {
		m.level, m.pendingLevel, m.pendingStreak = cand, cand, 0
		if m.level != prevLevel {
			m.transitionSeq++
			return prevLevel, m.level, true
		}
	}
	return prevLevel, m.level, false
}

// recordSampleFailure updates lastAttemptAt for refresh throttling without
// refreshing fetchedAt, clears any unconfirmed pending streak, and expires
// stale Critical/Warning state to fail-open Normal once staleTTL has elapsed.
func (m *machineMemState) recordSampleFailure(now time.Time, staleTTL time.Duration) {
	m.lastAttemptAt = now
	m.pendingLevel = m.level
	m.pendingStreak = 0
	if m.fetchedAt.IsZero() || now.Sub(m.fetchedAt) > staleTTL {
		m.valid = false
		m.level = memLevelNormal
		m.pendingLevel = memLevelNormal
		m.pendingStreak = 0
	}
}

func calcWorkerRSSThresholds(totalBytes uint64, warnEnv, maxEnv string) (softBytes, hardBytes uint64, explicitHard bool) {
	softBytes = memWorkerRSSWarnCap
	if totalBytes > 0 {
		softBytes = min(softBytes, pctBytes(totalBytes, 30.0))
	}
	if t := strings.TrimSpace(warnEnv); t != "" && !strings.EqualFold(t, "auto") {
		if v, disabled, ok := parseHerdrMemoryMaxValue(t, totalBytes); ok {
			if disabled {
				softBytes = 0
			} else {
				softBytes = v
			}
		}
	}
	hardBytes = memWorkerRSSHardCap
	if totalBytes > 0 {
		hardBytes = min(hardBytes, pctBytes(totalBytes, 50.0))
	}
	if softBytes > 0 && hardBytes < softBytes {
		hardBytes = softBytes
	}
	if t := strings.TrimSpace(maxEnv); t != "" && !strings.EqualFold(t, "auto") {
		if v, disabled, ok := parseHerdrMemoryMaxValue(t, totalBytes); ok {
			if disabled {
				hardBytes = 0
			} else {
				hardBytes, explicitHard = v, true
			}
		}
	}
	return softBytes, hardBytes, explicitHard
}

func formatBytesIEC(b uint64) string {
	switch {
	case b >= herdrGiB:
		return fmt.Sprintf("%.1f GiB", float64(b)/float64(herdrGiB))
	case b >= herdrMiB:
		return fmt.Sprintf("%.0f MiB", float64(b)/float64(herdrMiB))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

type machineStatus struct {
	HostMemorySample
	critical bool // short of memory
}

// machineStatuses is each machine's latest sample, by machine ID, without the
// ones too old to go by.
func (sp *Super) machineStatuses() map[string]machineStatus {
	now, stale := sp.now(), gcDur(sp.memGuard.staleTTL, memStaleTTL)
	sp.memGuard.mu.Lock()
	defer sp.memGuard.mu.Unlock()
	out := map[string]machineStatus{}
	for id, m := range sp.memGuard.machines {
		if m != nil && m.valid && now.Sub(m.fetchedAt) <= stale {
			out[id] = machineStatus{m.sample, m.level == memLevelCritical}
		}
	}
	return out
}

func memAvailPct(s HostMemorySample) float64 {
	if s.TotalBytes == 0 {
		return 100
	}
	return float64(s.AvailableBytes) * 100.0 / float64(s.TotalBytes)
}

func formatTopWorkerRSS(stats []workerRSSStat, limit int) string {
	if len(stats) == 0 || limit <= 0 {
		return ""
	}
	sorted := append([]workerRSSStat(nil), stats...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].RSSBytes != sorted[j].RSSBytes {
			return sorted[i].RSSBytes > sorted[j].RSSBytes
		}
		return sorted[i].Name < sorted[j].Name
	})
	var parts []string
	for _, st := range sorted {
		if st.RSSBytes == 0 {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %s", st.Name, formatBytesIEC(st.RSSBytes)))
		if len(parts) >= limit {
			break
		}
	}
	return strings.Join(parts, ", ")
}

// ---- Hub cache, Spawn circuit breaker, watchdog loop & RSS enforcement ----

func (sp *Super) fetchHostSample(ctx context.Context, machineID string, readHost func() (HostMemorySample, bool)) (HostMemorySample, bool) {
	if machineID == "" {
		return readHost()
	}
	if sp.s == nil {
		return HostMemorySample{}, false
	}
	resp, ok := sp.s.fetchRemoteNodeMemory(ctx, machineID, nil)
	return resp.HostMemorySample, ok
}

func (sp *Super) refreshMachineMemoryAsync(machineID string) {
	if sp == nil || sp.s == nil {
		return
	}
	now := sp.now()
	readHost := sp.memGuard.readHost
	warnPctEnv := sp.memGuard.getenv(memWarnPctEnv)
	staleTTL := gcDur(sp.memGuard.staleTTL, memStaleTTL)
	sp.memGuard.mu.Lock()
	st := sp.memGuard.entryLocked(machineID)
	if st.refreshing {
		sp.memGuard.mu.Unlock()
		return
	}
	st.refreshing = true
	sp.memGuard.mu.Unlock()
	go func() {
		defer func() {
			sp.memGuard.mu.Lock()
			sp.memGuard.entryLocked(machineID).refreshing = false
			sp.memGuard.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), memRemoteTimeout+time.Second)
		defer cancel()
		sample, ok := sp.fetchHostSample(ctx, machineID, readHost)
		sp.memGuard.mu.Lock()
		cur := sp.memGuard.entryLocked(machineID)
		if ok {
			cur.recordSample(sample, now, warnPctEnv)
		} else {
			cur.recordSampleFailure(now, staleTTL)
		}
		sp.memGuard.mu.Unlock()
	}()
}

// checkMachineMemoryForSpawn enforces the Critical circuit breaker at
// SpawnWithTopic entry. Strictly fail-open and never performs HTTP under lock.
func (sp *Super) checkMachineMemoryForSpawn(m *Machine) error {
	if sp == nil || m == nil {
		return nil
	}
	now := sp.now()
	ttl, staleTTL := gcDur(sp.memGuard.cacheTTL, memCacheTTL), gcDur(sp.memGuard.staleTTL, memStaleTTL)

	sp.memGuard.mu.Lock()
	st := sp.memGuard.machines[m.ID]
	var critical, needRefresh bool
	var sample HostMemorySample
	if st == nil || st.lastAttemptAt.IsZero() {
		needRefresh = !m.Local
	} else {
		if now.Sub(st.lastAttemptAt) >= ttl && !st.refreshing {
			needRefresh = true
		}
		if st.valid && !st.fetchedAt.IsZero() {
			if now.Sub(st.fetchedAt) > staleTTL {
				st.valid, st.level, st.pendingLevel, st.pendingStreak = false, memLevelNormal, memLevelNormal, 0
			} else if st.level == memLevelCritical {
				critical, sample = true, st.sample
			}
		}
	}
	sp.memGuard.mu.Unlock()

	if needRefresh {
		sp.refreshMachineMemoryAsync(m.ID)
	}
	if !critical {
		return nil
	}
	label := firstNonEmpty(strings.TrimSpace(m.Alias), strings.TrimSpace(m.Name), "hub")
	return fmt.Errorf(
		"machine %s memory critical (available %s / %s, %.1f%%): refusing to spawn new worker; stop unused workers (`calico stop <name>`), wait for idle workers to hibernate, or pick another machine",
		label, formatBytesIEC(sample.AvailableBytes), formatBytesIEC(sample.TotalBytes), memAvailPct(sample),
	)
}

// maybeRunMemGuard schedules single-flight asynchronous memory checks every 15s
// per online machine without blocking tick() or holding locks over I/O.
func (sp *Super) maybeRunMemGuard(parent context.Context, live map[string]liveAgent, answered map[string]bool, now time.Time) {
	if sp == nil || sp.s == nil || sp.s.herdr == nil || (parent != nil && parent.Err() != nil) {
		return
	}
	ttl := gcDur(sp.memGuard.cacheTTL, memCacheTTL)
	for _, mc := range sp.s.herdr.Machines() {
		if !mc.Local && !mc.Online {
			continue
		}
		mID := mc.ID
		mName := firstNonEmpty(strings.TrimSpace(mc.Alias), strings.TrimSpace(mc.Name), "hub")
		sp.memGuard.mu.Lock()
		st := sp.memGuard.entryLocked(mID)
		if st.refreshing || (!st.lastAttemptAt.IsZero() && now.Sub(st.lastAttemptAt) < ttl) {
			sp.memGuard.mu.Unlock()
			continue
		}
		st.refreshing = true
		sp.memGuard.mu.Unlock()

		liveSnap, ansSnap := maps.Clone(live), maps.Clone(answered)
		go func() {
			defer func() {
				sp.memGuard.mu.Lock()
				sp.memGuard.entryLocked(mID).refreshing = false
				sp.memGuard.mu.Unlock()
			}()
			sp.evaluateMachineMemory(parent, mID, mName, liveSnap, ansSnap, now)
		}()
	}
}

func (sp *Super) evaluateMachineMemory(ctx context.Context, machineID, machineName string, live map[string]liveAgent, answered map[string]bool, now time.Time) {
	if sp == nil || sp.s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if machineName == "" {
		machineName = "hub"
	}
	sample, ok := sp.fetchHostSample(ctx, machineID, sp.memGuard.readHost)
	staleTTL := gcDur(sp.memGuard.staleTTL, memStaleTTL)
	alertCD := gcDur(sp.memGuard.alertCooldown, memAlertCooldown)
	warnAlertCD := gcDur(sp.memGuard.warnAlertCooldown, memWarnAlertCooldown)
	rssInterval := gcDur(sp.memGuard.rssNormalInt, memRSSNormalInterval)
	warnPctEnv := sp.memGuard.getenv(memWarnPctEnv)

	sp.memGuard.mu.Lock()
	st := sp.memGuard.entryLocked(machineID)
	if !ok {
		st.recordSampleFailure(now, staleTTL)
		sp.memGuard.mu.Unlock()
		return
	}
	_, level, changed := st.recordSample(sample, now, warnPctEnv)
	transSeq := st.transitionSeq
	if st.lastRSSCheck.IsZero() {
		st.lastRSSCheck = now
	}
	wantCritAlert := level == memLevelCritical && (changed || st.lastCritAt.IsZero() || now.Sub(st.lastCritAt) >= alertCD)
	if wantCritAlert {
		st.lastCritAt = now
	}
	// Only wake Router on actual level transitions so sustained pressure does not spam Router.
	wantCritRouterHint := changed && level == memLevelCritical
	wantRSS := level >= memLevelWarning || now.Sub(st.lastRSSCheck) >= rssInterval
	if wantRSS {
		st.lastRSSCheck = now
	}
	sp.memGuard.mu.Unlock()

	if level == memLevelWarning {
		n := sp.maybeRunEmergencyWorkerGC(ctx, live, answered, machineID, memWarnIdleLimit, "宿主机内存告警，紧急无损休眠", now)
		if n > 0 {
			// Only notify the main chat when emergency hibernation actually selected
			// at least one worker, throttled to state transitions or the long 2h
			// Warning cooldown so sustained Warning pressure never spams chat.
			sp.memGuard.mu.Lock()
			st := sp.memGuard.entryLocked(machineID)
			newTransition := transSeq > st.lastWarnAlertSeq
			wantWarnAlert := newTransition || st.lastWarnAlert.IsZero() || now.Sub(st.lastWarnAlert) >= warnAlertCD
			if wantWarnAlert {
				st.lastWarnAlert = now
				st.lastWarnAlertSeq = transSeq
			}
			sp.memGuard.mu.Unlock()
			if wantWarnAlert {
				msg := fmt.Sprintf("内存告警（%s）：可用 %s / %s（%.1f%%），已触发闲置 ≥2m 的托管 Worker 紧急无损休眠（本轮选中 %d 个）",
					machineName, formatBytesIEC(sample.AvailableBytes), formatBytesIEC(sample.TotalBytes), memAvailPct(sample), n)
				hint, hintKey := "", ""
				if newTransition {
					hint = fmt.Sprintf("mem-guard warning on %s: available %s / %s (%.1f%%). Emergency lossless hibernation triggered (idle >=2m, selected=%d). Avoid unnecessary parallel spawns on %s and stop finished workers.",
						machineName, formatBytesIEC(sample.AvailableBytes), formatBytesIEC(sample.TotalBytes), memAvailPct(sample), n, machineName)
					hintKey = fmt.Sprintf("mem-guard:%s:warning:%d", machineID, transSeq)
				}
				sp.emitMemGuardAlert(msg, hint, hintKey, false)
			}
		} else if changed {
			log.Printf("mem guard: warning on %s (avail=%s/%s, %.1f%%), 0 workers eligible for emergency hibernation; suppressing chat alert",
				machineName, formatBytesIEC(sample.AvailableBytes), formatBytesIEC(sample.TotalBytes), memAvailPct(sample))
		}
	} else if level == memLevelCritical {
		sp.maybeRunEmergencyWorkerGC(ctx, live, answered, machineID, memCritIdleLimit, "宿主机内存危急，紧急无损休眠", now)
	}

	var rssStats []workerRSSStat
	if wantRSS {
		rssStats = sp.collectMachineWorkerRSS(ctx, machineID, live, now)
	}
	if wantCritAlert {
		top := formatTopWorkerRSS(rssStats, 3)
		msg := fmt.Sprintf("内存危急（%s）：可用 %s / %s（%.1f%%），已熔断新派 Worker 并触发 ≥30s 紧急无损休眠",
			machineName, formatBytesIEC(sample.AvailableBytes), formatBytesIEC(sample.TotalBytes), memAvailPct(sample))
		hint, hintKey := "", ""
		if wantCritRouterHint {
			hint = fmt.Sprintf("mem-guard CRITICAL on %s: available %s / %s (%.1f%%). New spawns on %s are circuit-broken and emergency hibernation (idle >=30s) is active.",
				machineName, formatBytesIEC(sample.AvailableBytes), formatBytesIEC(sample.TotalBytes), memAvailPct(sample), machineName)
			hintKey = fmt.Sprintf("mem-guard:%s:critical:%d", machineID, transSeq)
		}
		if top != "" {
			msg += "；Top Worker RSS：" + top
			if hint != "" {
				hint += " Top Worker RSS: " + top + "."
			}
		}
		sp.emitMemGuardAlert(msg, hint, hintKey, true)
	}
	if len(rssStats) > 0 {
		sp.enforceWorkerRSSLimits(ctx, machineID, machineName, level, sample.TotalBytes, rssStats, now)
	}
}

func (sp *Super) emitMemGuardAlert(userMsg, routerHint, routerKey string, highPriority bool) {
	if sp == nil {
		return
	}
	sp.mu.Lock()
	if highPriority {
		sp.addEntryReplyLocked("event", mainThread, userMsg, memGuardRef, "error", nil, nil, true)
	} else {
		e := sp.addEntryLocked("event", mainThread, userMsg, memGuardRef, "info")
		if sp.queueNotifyWithOriginLocked("event", userMsg, "info", nil, false, false) && len(sp.notifyBuf) > 0 && e != nil {
			sp.notifyBuf[len(sp.notifyBuf)-1].entryID = e.ID
		}
	}
	if routerHint != "" {
		sp.ingestLocked("system", mainThread, memGuardRef, routerHint, routerKey, routerName, memGuardRef)
	}
	sp.mu.Unlock()
}

func rssWorkerKey(name, paneID string, shellPID int) string {
	return name + "\x00" + paneID + "\x00" + strconv.Itoa(shellPID)
}

func (sp *Super) collectMachineWorkerRSS(ctx context.Context, machineID string, live map[string]liveAgent, now time.Time) []workerRSSStat {
	if sp == nil || sp.s == nil || sp.s.herdr == nil {
		return nil
	}
	type liveWk struct {
		name, paneID, wsID string
		worker             *Worker
		createdAt          time.Time
		managed            bool
	}
	sp.mu.Lock()
	var targets []liveWk
	for _, name := range slices.Sorted(maps.Keys(sp.st.Workers)) {
		w := sp.st.Workers[name]
		if w == nil || w.Ended || w.Stopped || isHubSystemName(w.Name) || workerMachineID(w) != machineID || sp.isQuarantinedWorkerLocked(w) {
			continue
		}
		// Strictly require explicit pane & workspace bound to machineID; never overwrite
		// PaneID from the global name-keyed live map to prevent cross-machine/rebind PID mixups.
		if w.PaneID == "" || w.WorkspaceID == "" || machineOf(w.PaneID) != machineID || machineOf(w.WorkspaceID) != machineID {
			continue
		}
		if live != nil {
			if a, ok := live[w.Name]; ok && a.Pane != "" && (a.Pane != w.PaneID || machineOf(a.Pane) != machineID) {
				continue
			}
		}
		targets = append(targets, liveWk{
			name: w.Name, paneID: w.PaneID, wsID: w.WorkspaceID,
			worker: w, createdAt: w.CreatedAt, managed: isManagedWorker(w),
		})
	}
	sp.mu.Unlock()
	if len(targets) == 0 {
		return nil
	}

	// Rotate through workers on remote nodes when count exceeds memMaxNodeQueryPIDs (32)
	// so tail workers are never starved.
	if machineID != "" && len(targets) > memMaxNodeQueryPIDs {
		sp.memGuard.mu.Lock()
		st := sp.memGuard.entryLocked(machineID)
		start := st.rssCursor % len(targets)
		st.rssCursor = (start + memMaxNodeQueryPIDs) % len(targets)
		sp.memGuard.mu.Unlock()

		rotated := make([]liveWk, 0, memMaxNodeQueryPIDs)
		for i := 0; i < memMaxNodeQueryPIDs; i++ {
			rotated = append(rotated, targets[(start+i)%len(targets)])
		}
		targets = rotated
	}

	pidByWorker := make(map[string]int, len(targets))
	extraByWorker := make(map[string][]int, len(targets))
	var rootPIDs []int
	for _, t := range targets {
		pctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		pi, err := sp.s.herdr.ProcessInfo(pctx, t.paneID)
		cancel()
		if err != nil || pi.ShellPID <= 0 {
			continue
		}
		if pi.PaneID != "" {
			wantLocal, _ := split(t.paneID)
			gotLocal, _ := split(pi.PaneID)
			if wantLocal != gotLocal {
				continue
			}
		}
		pidByWorker[t.name] = pi.ShellPID
		rootPIDs = append(rootPIDs, pi.ShellPID)
		if machineID == "" && t.managed && memGuardGOOS == "linux" && len(pi.ForegroundProcesses) > 0 {
			extras := make([]int, 0, len(pi.ForegroundProcesses))
			for _, fp := range pi.ForegroundProcesses {
				if fp.PID > 1 {
					extras = append(extras, fp.PID)
				}
			}
			extraByWorker[t.name] = extras
		}
	}
	if len(rootPIDs) == 0 {
		return nil
	}

	// Best-effort retroactive oom_score_adj=+500 sync for pre-existing local Linux
	// non-system managed workers on first observation (rate-limited single log).
	if machineID == "" && memGuardGOOS == "linux" {
		totalBumped := 0
		for _, t := range targets {
			pid := pidByWorker[t.name]
			if !t.managed || pid <= 1 {
				continue
			}
			k := rssWorkerKey(t.name, t.paneID, pid)
			sp.memGuard.mu.Lock()
			st := sp.memGuard.entryLocked(machineID)
			already := st.oomAdjSynced != nil && st.oomAdjSynced[k]
			sp.memGuard.mu.Unlock()
			if already {
				continue
			}
			totalBumped += bumpProcessTreeOOMScoreAdj(pid, extraByWorker[t.name], workerOOMScoreAdj)
			sp.memGuard.mu.Lock()
			st = sp.memGuard.entryLocked(machineID)
			if st.oomAdjSynced == nil {
				st.oomAdjSynced = map[string]bool{}
			}
			st.oomAdjSynced[k] = true
			sp.memGuard.mu.Unlock()
		}
		if totalBumped > 0 {
			sp.memGuard.mu.Lock()
			st := sp.memGuard.entryLocked(machineID)
			shouldLog := !st.oomAdjLogged
			if shouldLog {
				st.oomAdjLogged = true
			}
			sp.memGuard.mu.Unlock()
			if shouldLog {
				log.Printf("mem guard: raised oom_score_adj=%d for %d process(es) across pre-existing managed workers", workerOOMScoreAdj, totalBumped)
			}
		}
	}

	var rssByPID map[int]uint64
	if machineID == "" {
		rssByPID = sp.memGuard.readTreeRSS(rootPIDs)
	} else if resp, ok := sp.s.fetchRemoteNodeMemory(ctx, machineID, rootPIDs); ok {
		rssByPID = resp.TreeRSS
	}
	if len(rssByPID) == 0 {
		return nil
	}
	out := make([]workerRSSStat, 0, len(targets))
	for _, t := range targets {
		if pid := pidByWorker[t.name]; pid > 0 {
			out = append(out, workerRSSStat{
				Name: t.name, Machine: machineID, PaneID: t.paneID, WorkspaceID: t.wsID,
				Worker: t.worker, CreatedAt: t.createdAt, SampledAt: now,
				Managed: t.managed, ShellPID: pid, RSSBytes: rssByPID[pid],
			})
		}
	}
	return out
}

// stopRunawayWorker stops a single confirmed runaway managed worker while
// strictly respecting GC mutual exclusion, Paused/Handover/Dream/HubUpdating
// protection windows, live PID/Pane/Workspace ownership, exclusive 1-pane
// workspace isolation, and single-workspace teardown (never WorkspaceHistory).
func (sp *Super) stopRunawayWorker(ctx context.Context, ws workerRSSStat, now time.Time) (stopped bool, archived bool) {
	if sp == nil || sp.s == nil || sp.s.herdr == nil || ws.Worker == nil || ws.Name == "" || ws.PaneID == "" || ws.WorkspaceID == "" {
		return false, false
	}
	staleTTL := gcDur(sp.memGuard.staleTTL, memStaleTTL)
	if !ws.SampledAt.IsZero() && now.Sub(ws.SampledAt) > staleTTL {
		return false, false
	}

	// Phase 1: check protected window, binding, and acquire GC closing lock.
	sp.mu.Lock()
	if !sp.memGuardWindowReadyLocked() {
		sp.mu.Unlock()
		return false, false
	}
	w, ok := sp.workerMatchesGenerationLocked(ws.Name, ws.Worker, ws.CreatedAt)
	if !ok || w.Stopped || w.Ended || w.Hibernating || !isManagedWorker(w) ||
		workerMachineID(w) != ws.Machine || w.PaneID != ws.PaneID || w.WorkspaceID != ws.WorkspaceID ||
		sp.gc.closing[ws.Name] != nil || sp.gc.closingPane[ws.PaneID] != nil {
		sp.mu.Unlock()
		return false, false
	}
	if sp.gc.closing == nil {
		sp.gc.closing, sp.gc.closingPane = map[string]*Worker{}, map[string]*Worker{}
	}
	sp.gc.closing[ws.Name], sp.gc.closingPane[ws.PaneID] = w, w
	probeRef := sp.workerRefLocked(w)
	wkCopy := *cloneWorker(w)
	sp.mu.Unlock()
	defer func() {
		sp.mu.Lock()
		if sp.gc.closing[ws.Name] == ws.Worker {
			delete(sp.gc.closing, ws.Name)
		}
		if sp.gc.closingPane[ws.PaneID] == ws.Worker {
			delete(sp.gc.closingPane, ws.PaneID)
		}
		sp.mu.Unlock()
	}()

	// Phase 2: outside lock, re-verify live ShellPID ownership and exclusive 1-pane workspace.
	pctx, pcancel := context.WithTimeout(ctx, 2*time.Second)
	pi, err := sp.s.herdr.ProcessInfo(pctx, ws.PaneID)
	pcancel()
	if err != nil || pi.ShellPID != ws.ShellPID {
		return false, false
	}
	if pi.PaneID != "" {
		wantLocal, _ := split(ws.PaneID)
		gotLocal, _ := split(pi.PaneID)
		if wantLocal != gotLocal {
			return false, false
		}
	}
	panes, err := sp.s.herdr.PanesOnMachine(ctx, ws.Machine)
	if err != nil {
		return false, false
	}
	wsCount := 0
	var targetPane *Pane
	for i := range panes {
		if panes[i].WorkspaceID == ws.WorkspaceID {
			wsCount++
			if panes[i].ID == ws.PaneID {
				targetPane = &panes[i]
			}
		}
	}
	if wsCount != 1 || targetPane == nil {
		// Never close a split-pane workspace shared with another pane/shell.
		return false, false
	}

	// Best-effort resolve Session before tearing down the workspace so archived
	// status accurately reflects whether the conversation can be resumed.
	if strings.TrimSpace(wkCopy.Session) == "" {
		local, m := split(ws.PaneID)
		sess := sp.s.titlesFor(m, ctx)[local].Session
		txKind := sp.s.resolveTranscriptKind(wkCopy.Kind)
		if sess == "" && m == "" && txKind == "claude" {
			if p, _ := sp.s.findTranscript("claude", "", "", local, wkCopy.Cwd); p != "" {
				sess = claudeSessionID(p)
			}
		} else if sess == "" && m == "" && txKind == "codex" {
			if p, _ := sp.s.findTranscript("codex", "", "", local, wkCopy.Cwd); p != "" {
				sess = codexSessionID(p)
			}
		} else if sess == "" && m == "" && txKind == "agy" {
			if p, _ := sp.s.findTranscript("agy", "", "", local, wkCopy.Cwd); p != "" {
				sess = agySessionIDFromPath(p)
			}
		}
		if sess != "" {
			wkCopy.Session = sess
		}
	}

	// Phase 3: TOCTOU re-verify under sp.mu and transition state before close.
	sp.mu.Lock()
	if !sp.memGuardWindowReadyLocked() {
		sp.mu.Unlock()
		return false, false
	}
	w = sp.activeWorkerForRefLocked(probeRef)
	if w == nil || !isManagedWorker(w) {
		sp.mu.Unlock()
		return false, false
	}
	subs := sp.workerSubscribersLocked(w.Name)
	stop := sp.beginWorkerStopLocked(w, now)
	if stop == nil {
		sp.mu.Unlock()
		return false, false
	}
	session := firstNonEmpty(strings.TrimSpace(w.Session), wkCopy.Session)
	wkCopy = stop.before
	wkCopy.Session = session
	hasDB := sp.db != nil
	sp.mu.Unlock()

	// Phase 4: interrupt and close ONLY the verified target workspace.
	if sp.workerRefCurrent(stop.ref) {
		_ = sp.s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": ws.PaneID, "keys": []string{"esc"}}, nil)
		if kinds[wkCopy.Kind] == "codex" && session != "" {
			_ = sp.s.stopCodexTurn(ctx, wkCopy.Machine, session)
		}
	}
	var closeErr error
	if sp.workerRefCurrent(stop.ref) {
		closeErr = sp.s.herdr.Call(ctx, "workspace.close", map[string]any{"workspace_id": ws.WorkspaceID}, nil)
	}
	sp.mu.Lock()
	if closeErr != nil && !isHerdrNotFoundErr(closeErr) {
		cur := sp.workerForGenerationLocked(stop.ref)
		if sp.rollbackWorkerStopLocked(cur, stop, "", "", nil, time.Time{}) {
			sp.changedLocked()
		}
		sp.finishWorkerStopAttemptLocked(stop, http.StatusBadGateway, map[string]any{"error": closeErr.Error()})
		sp.mu.Unlock()
		return false, false
	}
	if !sp.completeWorkerStopLocked(stop, session, remove(wkCopy.WorkspaceHistory, ws.WorkspaceID), now) {
		cur := sp.workerForGenerationLocked(stop.ref)
		if sp.rollbackWorkerStopLocked(cur, stop, "", "", nil, time.Time{}) {
			sp.changedLocked()
		}
		sp.finishWorkerStopAttemptLocked(stop, http.StatusOK, map[string]any{"ok": true, "superseded": true})
		sp.mu.Unlock()
		return false, false
	}
	archiveReason := "stopped"
	if isWorkerAborted(sp.workerForGenerationLocked(stop.ref)) {
		archiveReason = "aborted"
	}
	sp.recordRecentlyClosedPaneLocked(ws.PaneID, now)
	sp.changedLocked()
	sp.finishWorkerStopAttemptLocked(stop, http.StatusOK, map[string]any{"ok": true})
	sp.mu.Unlock()
	sp.s.herdr.ForgetPane(ws.PaneID)

	if strings.TrimSpace(wkCopy.Session) != "" {
		sp.archiveWorkerSession(&wkCopy, subs, archiveReason, now)
		archived = true
	}
	if hasDB {
		sp.flush()
	}
	return true, archived
}

func (sp *Super) enforceWorkerRSSLimits(ctx context.Context, machineID, machineName string, hostLevel memLevel, memTotal uint64, stats []workerRSSStat, now time.Time) {
	softBytes, hardBytes, explicitHard := calcWorkerRSSThresholds(memTotal, sp.memGuard.getenv(workerRSSWarnEnv), sp.memGuard.getenv(workerRSSMaxEnv))
	alertCD := gcDur(sp.memGuard.alertCooldown, memAlertCooldown)

	// Prune stale hard-streak entries for workers no longer live on machineID.
	sp.mu.Lock()
	liveNames := make(map[string]bool, len(sp.st.Workers))
	for _, w := range sp.st.Workers {
		if w != nil && !w.Ended && !w.Stopped && workerMachineID(w) == machineID {
			liveNames[w.Name] = true
		}
	}
	sp.mu.Unlock()
	sp.memGuard.mu.Lock()
	st := sp.memGuard.entryLocked(machineID)
	for k := range st.rssHardStreak {
		name, _, _ := strings.Cut(k, "\x00")
		if !liveNames[name] {
			delete(st.rssHardStreak, k)
		}
	}
	sp.memGuard.mu.Unlock()

	for _, ws := range stats {
		if ws.RSSBytes == 0 || isHubSystemName(ws.Name) {
			continue
		}
		streakKey := rssWorkerKey(ws.Name, ws.PaneID, ws.ShellPID)
		hardCandidate := ws.Managed && hardBytes > 0 && ws.RSSBytes >= hardBytes && (explicitHard || hostLevel == memLevelCritical)
		streak := 0
		sp.memGuard.mu.Lock()
		st := sp.memGuard.entryLocked(machineID)
		if st.rssHardStreak == nil {
			st.rssHardStreak = map[string]int{}
		}
		if hardCandidate {
			st.rssHardStreak[streakKey]++
			streak = st.rssHardStreak[streakKey]
		} else {
			delete(st.rssHardStreak, streakKey)
		}
		sp.memGuard.mu.Unlock()

		if hardCandidate && streak >= memConfirmSamples {
			stopCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			stopped, archived := sp.stopRunawayWorker(stopCtx, ws, now)
			cancel()
			if stopped {
				sp.memGuard.mu.Lock()
				delete(sp.memGuard.entryLocked(machineID).rssHardStreak, streakKey)
				sp.memGuard.mu.Unlock()

				reason := "整机内存危急且单 Worker 连续超硬阈值"
				if explicitHard {
					reason = "单 Worker 连续超过 CALICO_WORKER_RSS_MAX 硬阈值"
				}
				var msg, hint string
				if archived {
					msg = fmt.Sprintf("已自动归档停止失控 Worker %s（%s，进程树 RSS %s ≥ 硬阈值 %s，原因：%s）；内存恢复后可用 `calico spawn --resume %s` 续跑",
						ws.Name, machineName, formatBytesIEC(ws.RSSBytes), formatBytesIEC(hardBytes), reason, ws.Name)
					hint = fmt.Sprintf("mem-guard stopped runaway worker %s on %s (tree RSS %s >= hard limit %s; %s). Session archived; resume later with `calico spawn --resume %s`.",
						ws.Name, machineName, formatBytesIEC(ws.RSSBytes), formatBytesIEC(hardBytes), reason, ws.Name)
				} else {
					msg = fmt.Sprintf("已自动停止失控 Worker %s（%s，进程树 RSS %s ≥ 硬阈值 %s，原因：%s）；该 Worker 未产生可续跑会话（Session 为空），无法 `--resume` 续跑",
						ws.Name, machineName, formatBytesIEC(ws.RSSBytes), formatBytesIEC(hardBytes), reason)
					hint = fmt.Sprintf("mem-guard stopped runaway worker %s on %s (tree RSS %s >= hard limit %s; %s). No resumable session was recorded (cannot --resume); respawn fresh if needed.",
						ws.Name, machineName, formatBytesIEC(ws.RSSBytes), formatBytesIEC(hardBytes), reason)
				}
				hintKey := fmt.Sprintf("mem-guard:stop:%s:%s:%d", machineID, ws.Name, ws.CreatedAt.Unix())
				sp.emitMemGuardAlert(msg, hint, hintKey, true)
				log.Printf("mem guard: auto-stopped runaway worker %s on %s (rss=%s hard=%s host=%s archived=%v)", ws.Name, machineName, formatBytesIEC(ws.RSSBytes), formatBytesIEC(hardBytes), hostLevel, archived)
				continue
			}
		}

		if softBytes > 0 && ws.RSSBytes >= softBytes {
			sp.memGuard.mu.Lock()
			st := sp.memGuard.entryLocked(machineID)
			if st.lastRSSWarn == nil {
				st.lastRSSWarn = map[string]time.Time{}
			}
			allow := st.lastRSSWarn[ws.Name].IsZero() || now.Sub(st.lastRSSWarn[ws.Name]) >= alertCD
			if allow {
				st.lastRSSWarn[ws.Name] = now
			}
			sp.memGuard.mu.Unlock()
			if allow {
				msg := fmt.Sprintf("Worker 内存告警：%s（%s）进程树 RSS 达 %s（软阈值 %s），当前仅告警未自动停止",
					ws.Name, machineName, formatBytesIEC(ws.RSSBytes), formatBytesIEC(softBytes))
				hint := fmt.Sprintf("mem-guard soft RSS warning: worker %s on %s tree RSS is %s (soft threshold %s); alert only, not auto-stopped.",
					ws.Name, machineName, formatBytesIEC(ws.RSSBytes), formatBytesIEC(softBytes))
				hintKey := fmt.Sprintf("mem-guard:soft:%s:%s:%d", machineID, ws.Name, now.Unix()/int64(max(time.Second, alertCD)/time.Second))
				sp.emitMemGuardAlert(msg, hint, hintKey, false)
			}
		}
	}
}

package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// herdrConn is a minimal client for one herdr socket API: newline-delimited
// JSON requests of the form {"id","method","params"} answered by
// {"id","result"} or {"id","error":{"code","message"}}. dial reaches the socket
// either directly (this machine) or through a node tunnel (another machine).
type herdrConn struct {
	dial           func(ctx context.Context) (net.Conn, error)
	seq            atomic.Uint64
	reconnectEpoch atomic.Uint64
}

var herdrReconnectEpoch atomic.Uint64

func noteHerdrReconnect(cfg herdrDialConfig) {
	herdrReconnectEpoch.Add(1)
	if cfg.ReconnectEpoch != nil {
		cfg.ReconnectEpoch.Add(1)
	}
}

func newUnixHerdrConn(cfg herdrDialConfig) *herdrConn {
	hc := &herdrConn{}
	cfg.ReconnectEpoch = &hc.reconnectEpoch
	hc.dial = unixDialerWithConfig(cfg)
	return hc
}

var (
	herdrBootWait                       = 10 * time.Second
	herdrReconnectWait                  = 4 * time.Second
	herdrDialPollInterval               = 200 * time.Millisecond
	herdrRetryDelay                     = 150 * time.Millisecond
	herdrStartCooldown                  = int64(30)
	herdrRecoveredGuard                 = int64(5)
	herdrSystemdProbeTimeout            = 2 * time.Second
	herdrSystemdFallbackWindow          = 2 * time.Second
	startHerdrServerFn                  = startHerdrServerWithReq
	herdrGOOS                           = runtime.GOOS
	herdrLookPath                       = exec.LookPath
	herdrSystemdUserReachable           = probeHerdrSystemdUserSession
	herdrSystemdUserMemoryAvailable     = probeHerdrSystemdUserMemoryController
	herdrSystemdScopeOOMPolicySupported = probeHerdrSystemdScopeOOMPolicy
	herdrMemTotalBytes                  = readLinuxMemTotalBytes
	herdrGetenv                         = os.Getenv
	herdrCgroupRoot                     = "/sys/fs/cgroup"
	herdrProcSelfCgroupPath             = "/proc/self/cgroup"
	herdrProcMeminfoPath                = "/proc/meminfo"
	herdrGetUID                         = os.Getuid
	herdrUserHomeDir                    = os.UserHomeDir
	herdrFindBin                        = findBin
	herdrStartCmd                       = func(cmd *exec.Cmd) error { return cmd.Start() }
	herdrWaitCmd                        = func(cmd *exec.Cmd) error { return cmd.Wait() }
)

const (
	herdrMemoryMaxEnv               = "CALICO_HERDR_MEMORY_MAX"
	herdrMiB                        = uint64(1 << 20)
	herdrGiB                        = uint64(1 << 30)
	herdrAutoMemMinHost             = 8 * herdrGiB
	herdrAutoMemLargeHost           = 32 * herdrGiB
	herdrAutoMemSmallMinReserve     = 2 * herdrGiB
	herdrAutoMemMinReserve          = 32 * herdrGiB
	herdrOverrideMinMemory          = 64 * herdrMiB
	herdrMemoryHighPct              = 85
	herdrMinSystemdOOMPolicyVersion = 253
)

func unixDialer(socket string) func(ctx context.Context) (net.Conn, error) {
	return unixDialerWithConfig(herdrDialConfig{Socket: socket})
}

func unixDialerWithConfig(cfg herdrDialConfig) func(ctx context.Context) (net.Conn, error) {
	var everConnected atomic.Bool
	return func(ctx context.Context) (net.Conn, error) {
		c, err := dialHerdrWithConfig(ctx, cfg, &everConnected)
		if err != nil {
			return nil, fmt.Errorf("herdr socket unavailable (is `herdr server` running?): %w", err)
		}
		return c, nil
	}
}

// dialHerdr connects to this computer's herdr. Nothing there (a restart, a
// logout: herdr stopped with the session, Calico's service came back on its
// own): start herdr's server in the background and try again.
func dialHerdr(ctx context.Context, socket string) (net.Conn, error) {
	return dialHerdrWithState(ctx, socket, nil)
}

func dialHerdrWithState(ctx context.Context, socket string, everConnected *atomic.Bool) (net.Conn, error) {
	return dialHerdrWithConfig(ctx, herdrDialConfig{Socket: socket}, everConnected)
}

func dialHerdrWithConfig(ctx context.Context, cfg herdrDialConfig, everConnected *atomic.Bool) (net.Conn, error) {
	socket := cfg.Socket
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", socket)
	if err == nil {
		if everConnected != nil {
			everConnected.Store(true)
		}
		if clearHerdrBootWait(socket) {
			// A fresh boot succeeded; allow a future crash restart after a brief
			// anti-thrash guard instead of waiting out the full 30s failure cooldown.
			relaxHerdrStartCooldown()
			cfg.Tracker.relaxCooldown(herdrStartCooldown, herdrRecoveredGuard)
			noteHerdrReconnect(cfg)
		}
		return c, nil
	}
	if ctx.Err() != nil {
		return nil, err
	}

	now := time.Now()
	var waitUntil time.Time
	mode := resolveHerdrLifecycleMode(socket, cfg.CalicoHome, cfg.UserHome, cfg.Isolated)
	launched := startHerdrServerFn(herdrStartRequest{
		Socket:     socket,
		CalicoHome: cfg.CalicoHome,
		UserHome:   cfg.UserHome,
		Mode:       mode,
		Tracker:    cfg.Tracker,
	})
	if launched {
		waitUntil = now.Add(herdrBootWait)
		setHerdrBootWait(socket, waitUntil)
	} else if until := activeHerdrBootWait(socket, now); !until.IsZero() {
		// Another goroutine just launched herdr for this socket; share its boot wait window.
		waitUntil = until
	} else if everConnected != nil && everConnected.Load() && isHerdrTransientDialErr(err) {
		// Socket was healthy before and just dropped (e.g. systemd restarting
		// herdr-server); wait briefly for the restarted process to re-bind.
		waitUntil = now.Add(herdrReconnectWait)
	}
	if waitUntil.IsZero() {
		return nil, err
	}

	poll := herdrDialPollInterval
	if poll <= 0 {
		poll = 200 * time.Millisecond
	}
	for time.Now().Before(waitUntil) {
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(poll):
		}
		if c, err2 := d.DialContext(ctx, "unix", socket); err2 == nil {
			if everConnected != nil {
				everConnected.Store(true)
			}
			clearHerdrBootWait(socket)
			if launched {
				relaxHerdrStartCooldown()
				cfg.Tracker.relaxCooldown(herdrStartCooldown, herdrRecoveredGuard)
			}
			noteHerdrReconnect(cfg)
			return c, nil
		} else {
			err = err2
		}
	}
	return nil, err
}

func relaxHerdrStartCooldown() {
	if herdrStartCooldown <= herdrRecoveredGuard {
		return
	}
	floor := time.Now().Unix() - (herdrStartCooldown - herdrRecoveredGuard)
	for {
		cur := herdrStarted.Load()
		if cur <= floor {
			return
		}
		if herdrStarted.CompareAndSwap(cur, floor) {
			return
		}
	}
}

func isHerdrTransientDialErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, os.ErrNotExist) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "connection refused") || strings.Contains(low, "no such file") || strings.Contains(low, "connection reset")
}

func isHerdrIdempotentRead(method string) bool {
	switch method {
	case "workspace.list", "pane.list", "agent.list", "agent.get", "pane.get", "pane.read", "pane.layout", "pane.process_info":
		return true
	}
	return false
}

func isHerdrTransportErr(err error) bool {
	if err == nil {
		return false
	}
	var he *HerdrError
	if errors.As(err, &he) {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "eof") || strings.Contains(low, "broken pipe") ||
		strings.Contains(low, "connection reset") || strings.Contains(low, "connection refused") ||
		strings.Contains(low, "no such file")
}

func isHerdrUnavailableErr(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "herdr socket unavailable") || isHerdrTransportErr(err)
}

var (
	herdrStarted    atomic.Int64 // unix seconds of the last start we made
	herdrBootMu     sync.Mutex
	herdrBootSocket string
	herdrBootUntil  time.Time // until which an in-flight start may still be binding
)

func setHerdrBootWait(socket string, until time.Time) {
	herdrBootMu.Lock()
	herdrBootSocket = socket
	herdrBootUntil = until
	herdrBootMu.Unlock()
}

func activeHerdrBootWait(socket string, now time.Time) time.Time {
	herdrBootMu.Lock()
	defer herdrBootMu.Unlock()
	if herdrBootSocket == socket && herdrBootUntil.After(now) {
		return herdrBootUntil
	}
	return time.Time{}
}

func clearHerdrBootWait(socket string) bool {
	herdrBootMu.Lock()
	defer herdrBootMu.Unlock()
	if herdrBootSocket == socket && !herdrBootUntil.IsZero() {
		herdrBootSocket = ""
		herdrBootUntil = time.Time{}
		return true
	}
	return false
}

const minHerdrVersion = "0.9.0"

var (
	herdrVerCacheMu sync.Mutex
	herdrVerCache   = map[string]struct {
		ver string
		at  time.Time
	}{}
	probeHerdrVersionFn = probeHerdrVersionExec
)

// parseHerdrVersion extracts a normalized major.minor.patch string from output
// like "herdr 0.9.5" or "0.9.5-beta". Returns "" if no semver prefix is found.
func parseHerdrVersion(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	for _, tok := range strings.Fields(s) {
		t := strings.TrimPrefix(strings.TrimPrefix(tok, "v"), "V")
		if cut := strings.IndexAny(t, "-+"); cut >= 0 {
			t = t[:cut]
		}
		parts := strings.Split(t, ".")
		if len(parts) < 2 || len(parts) > 3 {
			continue
		}
		ok := true
		for _, p := range parts {
			if p == "" {
				ok = false
				break
			}
			for i := 0; i < len(p); i++ {
				if p[i] < '0' || p[i] > '9' {
					ok = false
					break
				}
			}
		}
		if ok {
			if len(parts) == 2 {
				return parts[0] + "." + parts[1] + ".0"
			}
			return t
		}
	}
	return ""
}

// herdrVersionOutdated reports whether ver is a known herdr version strictly
// older than minHerdrVersion (0.9.0). Empty/unparseable versions return false.
func herdrVersionOutdated(ver string) bool {
	got := parseHerdrVersion(ver)
	min := parseHerdrVersion(minHerdrVersion)
	if got == "" || min == "" {
		return false
	}
	gp := strings.Split(got, ".")
	mp := strings.Split(min, ".")
	for i := 0; i < 3; i++ {
		gv, _ := strconv.Atoi(gp[i])
		mv, _ := strconv.Atoi(mp[i])
		if gv != mv {
			return gv < mv
		}
	}
	return false
}

func probeHerdrVersionExec(home string) string {
	bin := findBin("herdr", home)
	if bin == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return ""
	}
	return parseHerdrVersion(string(out))
}

func localHerdrVersion(home string) string {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	now := time.Now()
	herdrVerCacheMu.Lock()
	if c, ok := herdrVerCache[home]; ok && now.Sub(c.at) < 60*time.Second {
		herdrVerCacheMu.Unlock()
		return c.ver
	}
	herdrVerCacheMu.Unlock()

	ver := probeHerdrVersionFn(home)
	herdrVerCacheMu.Lock()
	herdrVerCache[home] = struct {
		ver string
		at  time.Time
	}{ver: ver, at: now}
	herdrVerCacheMu.Unlock()
	return ver
}

func probeHerdrSystemdUserSession() bool {
	systemctl, err := herdrLookPath("systemctl")
	if err != nil || systemctl == "" {
		return false
	}
	timeout := herdrSystemdProbeTimeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return exec.CommandContext(ctx, systemctl, "--user", "show-environment").Run() == nil
}

// parseSystemdMajorVersion extracts the major version number from `systemctl --version`
// output such as "systemd 252 (252.30-1~deb12u2)" or "systemd 255.4".
func parseSystemdMajorVersion(raw string) (int, bool) {
	line := strings.TrimSpace(raw)
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	fields := strings.Fields(line)
	for i := 0; i < len(fields)-1; i++ {
		if !strings.EqualFold(fields[i], "systemd") {
			continue
		}
		tok := strings.TrimPrefix(strings.TrimPrefix(fields[i+1], "v"), "V")
		end := 0
		for end < len(tok) && tok[end] >= '0' && tok[end] <= '9' {
			end++
		}
		if end == 0 {
			return 0, false
		}
		v, err := strconv.Atoi(tok[:end])
		if err != nil || v <= 0 {
			return 0, false
		}
		return v, true
	}
	return 0, false
}

// probeHerdrSystemdScopeOOMPolicy reports whether systemd is >= v253, which
// introduced OOMPolicy= support on transient .scope units. Older versions
// (e.g. v249/v252) reject -p OOMPolicy=continue on --scope and would fall back
// to unguarded setsid, dropping MemoryHigh/MemoryMax isolation.
func probeHerdrSystemdScopeOOMPolicy() bool {
	if herdrGOOS != "linux" {
		return false
	}
	systemctl, err := herdrLookPath("systemctl")
	if err != nil || systemctl == "" {
		return false
	}
	timeout := herdrSystemdProbeTimeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, systemctl, "--version").Output()
	if err != nil {
		return false
	}
	ver, ok := parseSystemdMajorVersion(string(out))
	return ok && ver >= herdrMinSystemdOOMPolicyVersion
}

func herdrSystemdRunPath() string {
	if herdrGOOS != "linux" {
		return ""
	}
	sr, err := herdrLookPath("systemd-run")
	if err != nil || sr == "" || !herdrSystemdUserReachable() {
		return ""
	}
	return sr
}

type herdrMemoryLimits struct {
	HighBytes uint64
	MaxBytes  uint64
}

func alignDownMiB(bytes uint64) uint64 {
	return (bytes / herdrMiB) * herdrMiB
}

func formatSystemdMemorySize(bytes uint64) string {
	if bytes >= herdrGiB && bytes%herdrGiB == 0 {
		return strconv.FormatUint(bytes/herdrGiB, 10) + "G"
	}
	return strconv.FormatUint(bytes/herdrMiB, 10) + "M"
}

func parseMemInfoTotalBytes(raw string) (uint64, bool) {
	for _, line := range strings.Split(raw, "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "MemTotal:"))
		if len(fields) == 0 {
			return 0, false
		}
		n, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil || n == 0 {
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
		if n > math.MaxUint64/mult {
			return 0, false
		}
		return n * mult, true
	}
	return 0, false
}

func readLinuxMemTotalBytes() (uint64, bool) {
	if herdrGOOS != "linux" {
		return 0, false
	}
	data, err := os.ReadFile(herdrProcMeminfoPath)
	if err != nil {
		return 0, false
	}
	return parseMemInfoTotalBytes(string(data))
}

func cgroupControllersHasMemory(raw string) bool {
	for _, tok := range strings.Fields(raw) {
		if tok == "memory" {
			return true
		}
	}
	return false
}

func parseUnifiedCgroupRelPath(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(line, "0::") {
			rel := strings.TrimSpace(strings.TrimPrefix(line, "0::"))
			return strings.TrimPrefix(rel, "/")
		}
	}
	return ""
}

// probeHerdrSystemdUserMemoryController reports whether the current Linux user
// systemd manager has the cgroup v2 memory controller delegated so that
// systemd-run --user --scope -p MemoryHigh=... -p MemoryMax=... is supported.
func probeHerdrSystemdUserMemoryController() bool {
	if herdrGOOS != "linux" {
		return false
	}
	root := herdrCgroupRoot
	if root == "" {
		return false
	}
	// Unified cgroup v2 exposes cgroup.controllers at the cgroupfs root.
	if _, err := os.ReadFile(filepath.Join(root, "cgroup.controllers")); err != nil {
		return false
	}

	uid := herdrGetUID()
	userSvc := fmt.Sprintf("user@%d.service", uid)
	candidates := []string{
		filepath.Join(root, "user.slice", fmt.Sprintf("user-%d.slice", uid), userSvc, "cgroup.controllers"),
	}
	if rawSelf, err := os.ReadFile(herdrProcSelfCgroupPath); err == nil {
		if rel := parseUnifiedCgroupRelPath(string(rawSelf)); rel != "" {
			if idx := strings.Index(rel, userSvc); idx >= 0 {
				prefix := rel[:idx+len(userSvc)]
				candidates = append(candidates, filepath.Join(root, filepath.FromSlash(prefix), "cgroup.controllers"))
			}
			candidates = append(candidates, filepath.Join(root, filepath.FromSlash(rel), "cgroup.controllers"))
		}
	}
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err == nil && cgroupControllersHasMemory(string(data)) {
			return true
		}
	}
	return false
}

// parseHerdrMemoryMaxValue parses CALICO_HERDR_MEMORY_MAX values:
//   - "" / "auto" -> (0, false, false) for automatic host-based calculation
//   - "off" / "0" / "false" / "no" / "none" / "disable" / "disabled" / "infinity" -> disabled
//   - "<N>%" -> percentage of memTotal (requires memTotal > 0)
//   - "<N>[B|K|KiB|KB|M|MiB|MB|G|GiB|GB|T|TiB|TB]" -> IEC binary size (systemd convention)
func parseHerdrMemoryMaxValue(raw string, memTotal uint64) (maxBytes uint64, disabled bool, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false, false
	}
	low := strings.ToLower(s)
	switch low {
	case "auto":
		return 0, false, false
	case "off", "0", "false", "no", "none", "disable", "disabled", "infinity":
		return 0, true, true
	}
	if strings.HasSuffix(low, "%") {
		numStr := strings.TrimSpace(strings.TrimSuffix(low, "%"))
		pct, err := strconv.ParseFloat(numStr, 64)
		if err != nil || math.IsNaN(pct) || math.IsInf(pct, 0) || pct <= 0 || pct > 100 || memTotal == 0 {
			return 0, false, false
		}
		bytes := uint64(float64(memTotal) * (pct / 100.0))
		if bytes < herdrOverrideMinMemory {
			return 0, false, false
		}
		return bytes, false, true
	}

	split := len(low)
	for i := 0; i < len(low); i++ {
		c := low[i]
		if (c >= '0' && c <= '9') || c == '.' {
			continue
		}
		split = i
		break
	}
	numStr := strings.TrimSpace(low[:split])
	unit := strings.TrimSpace(low[split:])
	if numStr == "" {
		return 0, false, false
	}
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return 0, false, false
	}
	var mult float64
	switch unit {
	case "", "b":
		mult = 1
	case "k", "kb", "kib":
		mult = float64(uint64(1) << 10)
	case "m", "mb", "mib":
		mult = float64(uint64(1) << 20)
	case "g", "gb", "gib":
		mult = float64(uint64(1) << 30)
	case "t", "tb", "tib":
		mult = float64(uint64(1) << 40)
	default:
		return 0, false, false
	}
	prod := val * mult
	if math.IsNaN(prod) || math.IsInf(prod, 0) || prod < float64(herdrOverrideMinMemory) || prod > float64(math.MaxUint64/2) {
		return 0, false, false
	}
	return uint64(prod), false, true
}

// calcHerdrMemoryLimits computes MemoryHigh and MemoryMax for the herdr
// systemd-run user scope. Hosts with 8–32 GiB RAM automatically reserve
// max(20%, 2 GiB), and hosts with >= 32 GiB RAM reserve max(20%, 32 GiB)
// (capped at 50% on 32–64 GiB hosts) for OS/Hub/SSH/PageCache, with
// MemoryHigh = 85% * MemoryMax to apply gentle kernel pressure before the
// hard OOM boundary.
func calcHerdrMemoryLimits(memTotal uint64, envOverride string) (herdrMemoryLimits, bool) {
	trimmed := strings.TrimSpace(envOverride)
	if trimmed != "" && !strings.EqualFold(trimmed, "auto") {
		overrideBytes, disabled, ok := parseHerdrMemoryMaxValue(trimmed, memTotal)
		if disabled {
			return herdrMemoryLimits{}, false
		}
		if ok {
			maxB := alignDownMiB(overrideBytes)
			if maxB < herdrOverrideMinMemory {
				maxB = herdrOverrideMinMemory
			}
			highB := alignDownMiB(maxB * herdrMemoryHighPct / 100)
			if highB == 0 || highB >= maxB {
				highB = maxB
			}
			return herdrMemoryLimits{HighBytes: highB, MaxBytes: maxB}, true
		}
		log.Printf("ignoring invalid %s=%q; falling back to auto herdr memory limit", herdrMemoryMaxEnv, trimmed)
	}

	if memTotal < herdrAutoMemMinHost {
		return herdrMemoryLimits{}, false
	}
	reserve := memTotal / 5 // 20%
	minReserve := herdrAutoMemMinReserve
	if memTotal < herdrAutoMemLargeHost {
		minReserve = herdrAutoMemSmallMinReserve
	}
	if reserve < minReserve {
		reserve = minReserve
	}
	if maxReserve := memTotal / 2; reserve > maxReserve {
		reserve = maxReserve
	}
	maxB := alignDownMiB(memTotal - reserve)
	if maxB < herdrOverrideMinMemory {
		return herdrMemoryLimits{}, false
	}
	highB := alignDownMiB(maxB * herdrMemoryHighPct / 100)
	if highB == 0 || highB >= maxB {
		highB = maxB
	}
	return herdrMemoryLimits{HighBytes: highB, MaxBytes: maxB}, true
}

func herdrScopeMemoryArgs() []string {
	if herdrGOOS != "linux" {
		return nil
	}
	envOverride := herdrGetenv(herdrMemoryMaxEnv)
	if _, disabled, ok := parseHerdrMemoryMaxValue(envOverride, 0); ok && disabled {
		return nil
	}
	if !herdrSystemdUserMemoryAvailable() {
		return nil
	}
	memTotal, _ := herdrMemTotalBytes()
	limits, ok := calcHerdrMemoryLimits(memTotal, envOverride)
	if !ok {
		return nil
	}
	args := make([]string, 0, 6)
	if herdrSystemdScopeOOMPolicySupported() {
		args = append(args, "-p", "OOMPolicy=continue")
	}
	args = append(args,
		"-p", "MemoryHigh="+formatSystemdMemorySize(limits.HighBytes),
		"-p", "MemoryMax="+formatSystemdMemorySize(limits.MaxBytes),
	)
	return args
}

func herdrCmdMemorySummary(cmd *exec.Cmd) string {
	if cmd == nil {
		return ""
	}
	var parts []string
	for i := 0; i < len(cmd.Args)-1; i++ {
		if cmd.Args[i] == "-p" && (strings.HasPrefix(cmd.Args[i+1], "OOMPolicy=") || strings.HasPrefix(cmd.Args[i+1], "MemoryHigh=") || strings.HasPrefix(cmd.Args[i+1], "MemoryMax=")) {
			parts = append(parts, cmd.Args[i+1])
		}
	}
	return strings.Join(parts, ", ")
}

func buildHerdrServerCmd(bin, home, systemdRun string) *exec.Cmd {
	var cmd *exec.Cmd
	if systemdRun != "" {
		args := []string{"--user", "--scope", "--collect", "--quiet", "--description=herdr server"}
		args = append(args, herdrScopeMemoryArgs()...)
		args = append(args, "--", bin, "server")
		cmd = exec.Command(systemdRun, args...)
	} else {
		cmd = exec.Command(bin, "server")
	}
	cmd.Dir = home
	if herdrGOOS == "darwin" && strings.TrimSpace(home) != "" {
		safeDir := filepath.Join(filepath.Clean(home), ".calico")
		if os.MkdirAll(safeDir, 0o700) == nil {
			cmd.Dir = safeDir
		}
	}
	// herdr starts agents by name in a shell that inherits its PATH.
	if codex := desktopCodex(home); codex != "" {
		dirs := append(filepath.SplitList(os.Getenv("PATH")), filepath.Dir(codex))
		cmd.Env = append(cmd.Environ(), "PATH="+strings.Join(dirs, string(os.PathListSeparator)))
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // outlives us, like the one a terminal starts
	return cmd
}

func cmdPid(cmd *exec.Cmd) int {
	if cmd != nil && cmd.Process != nil {
		return cmd.Process.Pid
	}
	return 0
}

// startHerdrServer runs `herdr server` detached, at most once in herdrStartCooldown seconds.
// On Linux with a reachable user systemd session, it launches inside a transient user scope
// so restarting calico-hub.service cannot cgroup-kill herdr or its running workers.
func startHerdrServer() bool {
	return startHerdrServerWithReq(herdrStartRequest{Mode: herdrLifecyclePersistent})
}

func startHerdrServerWithReq(req herdrStartRequest) bool {
	if req.Mode == herdrLifecycleIsolated {
		return startIsolatedHerdrServer(req)
	}
	now := time.Now().Unix()
	last := herdrStarted.Load()
	if now-last < herdrStartCooldown || !herdrStarted.CompareAndSwap(last, now) {
		return false
	}
	home := req.UserHome
	if strings.TrimSpace(home) == "" {
		home, _ = herdrUserHomeDir()
	}
	bin := herdrFindBin("herdr", home)
	if bin == "" {
		return false
	}
	attachCustomSocket := func(cmd *exec.Cmd) {
		if cmd == nil || strings.TrimSpace(req.Socket) == "" {
			return
		}
		if sameBindingPath(req.Socket, defaultHerdrSocket(home)) && strings.TrimSpace(herdrGetenv("HERDR_SOCKET_PATH")) == "" {
			return
		}
		baseEnv := cmd.Env
		if baseEnv == nil {
			baseEnv = os.Environ()
		}
		cmd.Env = withEnvOverrides(baseEnv, map[string]string{"HERDR_SOCKET_PATH": req.Socket})
	}
	startFn := herdrStartCmd
	waitFn := herdrWaitCmd
	fbWindow := herdrSystemdFallbackWindow
	if sr := herdrSystemdRunPath(); sr != "" {
		cmd := buildHerdrServerCmd(bin, home, sr)
		attachCustomSocket(cmd)
		err := startFn(cmd)
		if err == nil {
			startedAt := time.Now()
			if memInfo := herdrCmdMemorySummary(cmd); memInfo != "" {
				log.Printf("herdr was not running: started `herdr server` via systemd-run scope (pid %d, %s)", cmdPid(cmd), memInfo)
			} else {
				log.Printf("herdr was not running: started `herdr server` via systemd-run scope (pid %d)", cmdPid(cmd))
			}
			go func() {
				if werr := waitFn(cmd); werr != nil && time.Since(startedAt) < fbWindow {
					log.Printf("systemd-run herdr server exited early (%v); falling back to setsid", werr)
					fb := buildHerdrServerCmd(bin, home, "")
					attachCustomSocket(fb)
					if ferr := startFn(fb); ferr != nil {
						log.Printf("start herdr server fallback: %v", ferr)
						return
					}
					log.Printf("herdr was not running: started `herdr server` via setsid fallback (pid %d)", cmdPid(fb))
					_ = waitFn(fb)
				}
			}()
			return true
		}
		log.Printf("start herdr server via systemd-run: %v; falling back to setsid", err)
	}
	cmd := buildHerdrServerCmd(bin, home, "")
	attachCustomSocket(cmd)
	if err := startFn(cmd); err != nil {
		log.Printf("start herdr server: %v", err)
		return false
	}
	log.Printf("herdr was not running: started `herdr server` (pid %d)", cmdPid(cmd))
	go func() { _ = waitFn(cmd) }()
	return true
}

func startIsolatedHerdrServer(req herdrStartRequest) bool {
	now := time.Now().Unix()
	if req.Tracker != nil {
		if !req.Tracker.allowStart(now, herdrStartCooldown) {
			return false
		}
	} else {
		last := herdrStarted.Load()
		if now-last < herdrStartCooldown || !herdrStarted.CompareAndSwap(last, now) {
			return false
		}
	}
	home := req.UserHome
	if strings.TrimSpace(home) == "" {
		home, _ = herdrUserHomeDir()
	}
	bin := herdrFindBin("herdr", home)
	if bin == "" {
		return false
	}
	g, err := startManagedIsolatedHerdr(bin, home, req.Socket, nil, req.Tracker)
	if err != nil {
		log.Printf("start isolated herdr server: %v", err)
		return false
	}
	if g.viaGuard {
		log.Printf("herdr was not running: started isolated `herdr server` via parent-death guard (guard pid %d, socket %s)", g.PID(), req.Socket)
	} else {
		log.Printf("herdr was not running: started isolated `herdr server` in owned process group (pid %d, socket %s)", g.PID(), req.Socket)
	}
	return true
}

type HerdrError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *HerdrError) Error() string { return e.Code + ": " + e.Message }

// call sends one request on a fresh connection and returns the raw result.
// Safe read-only methods retry once on a mid-flight transport drop so a herdr
// restart heals transparently without surfacing transient errors.
func (h *herdrConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	res, err := h.callOnce(ctx, method, params)
	if err == nil || ctx.Err() != nil || !isHerdrIdempotentRead(method) || !isHerdrTransportErr(err) {
		return res, err
	}
	delay := herdrRetryDelay
	if delay > 0 {
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(delay):
		}
	}
	res, err = h.callOnce(ctx, method, params)
	if err == nil {
		herdrReconnectEpoch.Add(1)
		h.reconnectEpoch.Add(1)
	}
	return res, err
}

func (h *herdrConn) callOnce(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if params == nil {
		params = map[string]any{}
	}
	conn, err := h.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	// ctx alone ends a call that has a deadline: a conn deadline for the same
	// moment could fire first, and callers would not see ctx expired.
	if _, ok := ctx.Deadline(); !ok {
		conn.SetDeadline(time.Now().Add(30 * time.Second))
	}
	if ctx.Done() != nil {
		stopCancel := context.AfterFunc(ctx, func() {
			_ = conn.SetDeadline(time.Now())
		})
		defer stopCancel()
	}

	id := "co-" + strconv.FormatUint(h.seq.Add(1), 10)
	req, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if _, err := conn.Write(append(req, '\n')); err != nil {
		return nil, err
	}

	r := bufio.NewReaderSize(conn, 256*1024)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return nil, fmt.Errorf("herdr %s: %w", method, err)
		}
		var env struct {
			ID     string          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *HerdrError     `json:"error"`
		}
		if json.Unmarshal(line, &env) != nil || env.ID != id {
			continue
		}
		if env.Error != nil {
			return nil, env.Error
		}
		return env.Result, nil
	}
}

// ---- typed views over the parts of the API Calico uses ----

type Workspace struct {
	ID          string `json:"workspace_id"`
	Label       string `json:"label"`
	Number      int    `json:"number"`
	AgentStatus string `json:"agent_status"`
	PaneCount   int    `json:"pane_count"`
	Focused     bool   `json:"focused"`
}

type Pane struct {
	ID            string  `json:"pane_id"`
	WorkspaceID   string  `json:"workspace_id"`
	TabID         string  `json:"tab_id"`
	Agent         *string `json:"agent"`
	DisplayAgent  *string `json:"display_agent"`
	AgentStatus   string  `json:"agent_status"`
	Cwd           *string `json:"cwd"`
	ForegroundCwd *string `json:"foreground_cwd"`
	Title         *string `json:"terminal_title_stripped"`
	Revision      uint64  `json:"revision"`
	Focused       bool    `json:"focused"`
	TerminalID    string  `json:"terminal_id"` // one per terminal: a reused pane id gets a new one
}

type Agent struct {
	Name          *string `json:"name"`
	PaneID        string  `json:"pane_id"`
	WorkspaceID   string  `json:"workspace_id"`
	Agent         *string `json:"agent"`
	DisplayAgent  *string `json:"display_agent"`
	AgentStatus   string  `json:"agent_status"`
	Cwd           *string `json:"cwd"`
	Ready         bool    `json:"interactive_ready"`
	LaunchPending bool    `json:"launch_pending"`
	StateSeq      uint64  `json:"state_change_seq"`
	TerminalTitle string  `json:"terminal_title_stripped"`
	Session       *struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	} `json:"agent_session"`
}

type ReadResult struct {
	Text      string `json:"text"`
	Revision  uint64 `json:"revision"`
	Truncated bool   `json:"truncated"`
}

type Rect struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type PaneProcess struct {
	PID     int      `json:"pid"`
	Name    string   `json:"name"`
	Argv    []string `json:"argv"`
	Cmdline string   `json:"cmdline"`
	Cwd     string   `json:"cwd"`
}

type PaneProcessInfo struct {
	PaneID              string        `json:"pane_id"`
	ShellPID            int           `json:"shell_pid"`
	ForegroundGroupID   int           `json:"foreground_process_group_id"`
	ForegroundProcesses []PaneProcess `json:"foreground_processes"`
}

func (h *Herdr) Workspaces(ctx context.Context) ([]Workspace, error) {
	var r struct {
		Workspaces []Workspace `json:"workspaces"`
	}
	err := h.Call(ctx, "workspace.list", nil, &r)
	return r.Workspaces, err
}

func (h *Herdr) Panes(ctx context.Context) ([]Pane, error) {
	var r struct {
		Panes []Pane `json:"panes"`
	}
	err := h.Call(ctx, "pane.list", nil, &r)
	return r.Panes, err
}

func (h *Herdr) Agents(ctx context.Context) ([]Agent, error) {
	var r struct {
		Agents []Agent `json:"agents"`
	}
	err := h.Call(ctx, "agent.list", nil, &r)
	return r.Agents, err
}

func (h *Herdr) Read(ctx context.Context, paneID, source, format string, lines int) (ReadResult, error) {
	p := map[string]any{"pane_id": paneID, "source": source, "format": format, "strip_ansi": format != "ansi"}
	if lines > 0 {
		p["lines"] = lines
	}
	var r struct {
		Read ReadResult `json:"read"`
	}
	err := h.Call(ctx, "pane.read", p, &r)
	return r.Read, err
}

func (h *Herdr) ProcessInfo(ctx context.Context, paneID string) (PaneProcessInfo, error) {
	var r struct {
		ProcessInfo PaneProcessInfo `json:"process_info"`
	}
	err := h.Call(ctx, "pane.process_info", map[string]any{"pane_id": paneID}, &r)
	return r.ProcessInfo, err
}

func (h *Herdr) PaneSize(ctx context.Context, paneID string) (Rect, error) {
	var r struct {
		Layout struct {
			Panes []struct {
				ID   string `json:"pane_id"`
				Rect Rect   `json:"rect"`
			} `json:"panes"`
		} `json:"layout"`
	}
	if err := h.Call(ctx, "pane.layout", map[string]any{"pane_id": paneID}, &r); err != nil {
		return Rect{}, err
	}
	for _, p := range r.Layout.Panes {
		if p.ID == paneID {
			return p.Rect, nil
		}
	}
	return Rect{Width: 120, Height: 40}, nil
}

// CreateWorkspace opens a new workspace (one shell pane) without stealing the
// TUI user's focus and returns its root pane id. env, if any, is added to the
// pane's shell environment.
func (h *Herdr) CreateWorkspace(ctx context.Context, machine, cwd, label string, env map[string]string) (workspaceID, paneID string, err error) {
	pane, err := h.createWorkspace(ctx, machine, cwd, label, env)
	return pane.WorkspaceID, pane.ID, err
}

func (h *Herdr) createWorkspace(ctx context.Context, machine, cwd, label string, env map[string]string) (Pane, error) {
	var r struct {
		Workspace Workspace `json:"workspace"`
		RootPane  Pane      `json:"root_pane"`
	}
	p := map[string]any{"label": label, "focus": false, "_machine": machine}
	if cwd != "" {
		p["cwd"] = cwd
	}
	if len(env) > 0 {
		p["env"] = env
	}
	err := h.Call(ctx, "workspace.create", p, &r)
	r.RootPane.WorkspaceID = r.Workspace.ID
	return r.RootPane, err
}

const workerOOMScoreAdj = 500

// bumpProcessOOMScoreAdj performs a best-effort one-way increase of Linux
// /proc/<pid>/oom_score_adj to targetAdj (unprivileged users may raise but not
// lower it). Never touches PID <= 1 or the current Calico process.
func bumpProcessOOMScoreAdj(pid, targetAdj int) bool {
	if memGuardGOOS != "linux" || pid <= 1 || pid == memGuardSelfPID() || targetAdj <= 0 || targetAdj > 1000 {
		return false
	}
	p := filepath.Join(memGuardProcRoot, strconv.Itoa(pid), "oom_score_adj")
	raw, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	cur, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || cur >= targetAdj {
		return false
	}
	return os.WriteFile(p, []byte(strconv.Itoa(targetAdj)+"\n"), 0o644) == nil
}

func bumpProcessTreeOOMScoreAdj(rootPID int, extraPIDs []int, targetAdj int) int {
	if memGuardGOOS != "linux" || targetAdj <= 0 {
		return 0
	}
	seen, targets := map[int]bool{}, []int{}
	add := func(pid int) {
		if pid > 1 && pid != memGuardSelfPID() && !seen[pid] {
			seen[pid] = true
			targets = append(targets, pid)
		}
	}
	if rootPID > 1 {
		children, _ := readLinuxProcTree(memGuardProcRoot)
		add(rootPID)
		for q := []int{rootPID}; len(q) > 0; q = q[1:] {
			for _, ch := range children[q[0]] {
				if !seen[ch] {
					add(ch)
					q = append(q, ch)
				}
			}
		}
	}
	for _, pid := range extraPIDs {
		add(pid)
	}
	bumped := 0
	for _, pid := range targets {
		if bumpProcessOOMScoreAdj(pid, targetAdj) {
			bumped++
		}
	}
	return bumped
}

// raiseWorkerPaneOOMScoreAdj raises Linux oom_score_adj for a local non-Router
// worker pane's shell and descendant tree so global OOM kills workers first.
func (s *Server) raiseWorkerPaneOOMScoreAdj(ctx context.Context, paneID, name string) {
	if s == nil || s.herdr == nil || memGuardGOOS != "linux" || paneID == "" || name == "" || isHubSystemName(name) || machineOf(paneID) != "" {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	pi, err := s.herdr.ProcessInfo(pctx, paneID)
	if err != nil {
		return
	}
	extra := make([]int, 0, len(pi.ForegroundProcesses))
	for _, p := range pi.ForegroundProcesses {
		if p.PID > 1 {
			extra = append(extra, p.PID)
		}
	}
	bumpProcessTreeOOMScoreAdj(pi.ShellPID, extra, workerOOMScoreAdj)
}

package calico

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Local token usage aggregation & generic usage-plugin discovery for the
// subscription quota panel footer.
//
// Design guardrails:
//   - Zero external plugin dependency: aggregates today & 7-day token totals
//     directly from local agent session transcripts (Claude Code, Codex,
//     Antigravity, and Calico bridge transcripts).
//   - Zero blocking on panel open: serves cached totals immediately from memory
//     or disk cache and refreshes changed files asynchronously via singleflight.
//   - Zero PII or path leakage: persisted file cache keys are truncated SHA-256
//     hashes of file paths; only per-day, per-model totals are stored or emitted.
//   - Pure generic plugin discovery: discovers installed usage/analytics web
//     pages from standard plugin manifest metadata and capabilities without
//     hardcoding any specific plugin name, ID, or URL.

const (
	tokenUsageCacheTTL       = 2 * time.Minute
	tokenUsageScanTimeout    = 12 * time.Second
	tokenUsageWorkerDebounce = 30 * time.Second
	tokenUsageWindowDays     = 7
	tokenUsageMaxFilesPerSrc = 2000
	tokenUsageMaxLineBytes   = 4 << 20
	tokenUsageDiskVersion    = 2 // 2: each day's tokens by model
	tokenModelUnknown        = "unknown"
)

// QuotaTokenUsage holds a restrained local token usage overview for the
// subscription quota panel footer (omitted when zero / unavailable).
type QuotaTokenUsage struct {
	TodayTokens int64                  `json:"today_tokens,omitempty"`
	WeekTokens  int64                  `json:"week_tokens,omitempty"`
	Models      []QuotaModelTokenUsage `json:"models,omitempty"` // they add up to the totals, most used first
}

// QuotaModelTokenUsage is one model's share, by its normalizeTokenModelName.
type QuotaModelTokenUsage struct {
	Model       string `json:"model"`
	TodayTokens int64  `json:"today_tokens,omitempty"`
	WeekTokens  int64  `json:"week_tokens,omitempty"`
}

// QuotaUsageLink describes a dynamically discovered local plugin web entry that
// provides detailed usage, analytics, or leaderboard views.
type QuotaUsageLink struct {
	PluginID string `json:"plugin_id,omitempty"`
	Name     string `json:"name"`
	URL      string `json:"url"`
}

var (
	tokenModelTagRe       = regexp.MustCompile(`(?i)\[[^\]]*\]|[\s:]*\((?:minimal|low|medium|high|xhigh|max|auto|thinking)\)\s*$|:(?:minimal|low|medium|high|xhigh|max|auto|thinking)\s*$`)
	tokenModelSepRe       = regexp.MustCompile(`[\s_-]+`)
	tokenModelClaudeDotRe = regexp.MustCompile(`^(claude-(?:[a-z]+-)?\d+)\.(\d)`)
	tokenModelDateRe      = regexp.MustCompile(`[-@](?:20\d\d-?(?:0[1-9]|1[0-2])-?(?:0[1-9]|[12]\d|3[01])|latest)$`)
)

// normalizeTokenModelName is the one name a model counts under, however the
// engine and the route to it (a gateway's "claude/claude-opus-5-5") spell it:
// without provider, [1m] or effort tags, or snapshot date.
func normalizeTokenModelName(raw string) string {
	s := strings.TrimSpace(raw)
	var path []string // a selector: ["vendor","model"]
	if json.Unmarshal([]byte(s), &path) == nil && len(path) > 0 {
		s = path[len(path)-1]
	}
	if strings.HasPrefix(s, "<") || strings.EqualFold(s, "n/a") { // Claude Code's "<synthetic>"
		return tokenModelUnknown
	}
	s = strings.TrimSpace(tokenModelTagRe.ReplaceAllString(stripQuotaProviderPrefix(s), ""))
	s = strings.Trim(tokenModelSepRe.ReplaceAllString(strings.ToLower(s), "-"), "-.")
	s = strings.TrimPrefix(s, "model-") // Antigravity's MODEL_ enum
	s = tokenModelClaudeDotRe.ReplaceAllString(s, "$1-$2")
	s = tokenModelDateRe.ReplaceAllString(s, "")
	if strings.HasPrefix(s, "placeholder") {
		return tokenModelUnknown
	}
	switch s {
	case "", "unknown", "other", "none", "null", "default", "auto":
		return tokenModelUnknown
	}
	return s
}

// tokenTally adds up tokens by model.
type tokenTally map[string]QuotaModelTokenUsage

func (t tokenTally) add(model string, today, week int64) {
	if today, week = max(0, today), max(0, week); today == 0 && week == 0 {
		return
	}
	m := t[model]
	t[model] = QuotaModelTokenUsage{Model: model, TodayTokens: m.TodayTokens + today, WeekTokens: m.WeekTokens + week}
}

func (t tokenTally) usage() *QuotaTokenUsage {
	if len(t) == 0 {
		return nil
	}
	u := &QuotaTokenUsage{Models: slices.SortedFunc(maps.Values(t), func(a, b QuotaModelTokenUsage) int {
		return cmp.Or(cmp.Compare(b.WeekTokens, a.WeekTokens), cmp.Compare(b.TodayTokens, a.TodayTokens), cmp.Compare(a.Model, b.Model))
	})}
	for _, m := range u.Models {
		u.TodayTokens += m.TodayTokens
		u.WeekTokens += m.WeekTokens
	}
	return u
}

// mergeQuotaTokenUsage adds up several machines' usage. What a machine's
// models leave out of its totals, all of it for an older node that sends no
// models, counts as unknown.
func mergeQuotaTokenUsage(list ...*QuotaTokenUsage) *QuotaTokenUsage {
	tally := tokenTally{}
	for _, u := range list {
		if u == nil {
			continue
		}
		today, week := u.TodayTokens, u.WeekTokens
		for _, m := range u.Models {
			tally.add(m.Model, m.TodayTokens, m.WeekTokens)
			today -= m.TodayTokens
			week -= m.WeekTokens
		}
		tally.add(tokenModelUnknown, today, week)
	}
	return tally.usage()
}

func cloneQuotaUsageLink(l *QuotaUsageLink) *QuotaUsageLink {
	if l == nil || strings.TrimSpace(l.Name) == "" || strings.TrimSpace(l.URL) == "" {
		return nil
	}
	cp := *l
	return &cp
}

// ---------------------------------------------------------------- local token usage collector

type tokenFileCacheEntry struct {
	Size        int64                       `json:"size"`
	ModUnixNano int64                       `json:"mod"`
	Days        map[string]map[string]int64 `json:"days,omitempty"` // day -> normalized model -> tokens
}

type tokenUsageDiskCache struct {
	Version   int                            `json:"version"`
	UpdatedAt string                         `json:"updated_at,omitempty"`
	Files     map[string]tokenFileCacheEntry `json:"files,omitempty"`
}

type tokenScanFlight struct {
	done chan struct{}
}

type tokenUsageRoots struct {
	home            string
	calicoDir       string
	cacheDir        string
	codexHome       string
	claudeConfigDir string
}

type tokenUsageCollector struct {
	mu             sync.Mutex
	rootsFn        func() tokenUsageRoots
	nowFn          func() time.Time
	ttl            time.Duration
	scanTimeout    time.Duration
	workerDebounce time.Duration

	loaded       bool
	files        map[string]tokenFileCacheEntry
	computedAt   time.Time
	inFlight     *tokenScanFlight
	lastWorkerAt time.Time
}

func newTokenUsageCollector(rootsFn func() tokenUsageRoots, nowFn func() time.Time) *tokenUsageCollector {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &tokenUsageCollector{
		rootsFn:        rootsFn,
		nowFn:          nowFn,
		ttl:            tokenUsageCacheTTL,
		scanTimeout:    tokenUsageScanTimeout,
		workerDebounce: tokenUsageWorkerDebounce,
		files:          map[string]tokenFileCacheEntry{},
	}
}

func (c *tokenUsageCollector) effectiveTTL() time.Duration {
	if c != nil && c.ttl > 0 {
		return c.ttl
	}
	return tokenUsageCacheTTL
}

func (c *tokenUsageCollector) effectiveScanTimeout() time.Duration {
	if c != nil && c.scanTimeout > 0 {
		return c.scanTimeout
	}
	return tokenUsageScanTimeout
}

func (c *tokenUsageCollector) effectiveWorkerDebounce() time.Duration {
	if c != nil && c.workerDebounce > 0 {
		return c.workerDebounce
	}
	return tokenUsageWorkerDebounce
}

func (c *tokenUsageCollector) now() time.Time {
	if c != nil && c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func (c *tokenUsageCollector) roots() tokenUsageRoots {
	if c != nil && c.rootsFn != nil {
		return c.rootsFn()
	}
	return tokenUsageRoots{}
}

func (c *tokenUsageCollector) cachePath(roots tokenUsageRoots) string {
	if strings.TrimSpace(roots.cacheDir) == "" {
		return ""
	}
	return filepath.Join(roots.cacheDir, "token-usage.json")
}

func (c *tokenUsageCollector) ensureLoadedLocked(roots tokenUsageRoots) {
	if c.loaded {
		return
	}
	c.loaded = true
	if c.files == nil {
		c.files = map[string]tokenFileCacheEntry{}
	}
	fp := c.cachePath(roots)
	if fp == "" {
		return
	}
	b, err := os.ReadFile(fp)
	if err != nil {
		return
	}
	var disk tokenUsageDiskCache
	if json.Unmarshal(b, &disk) != nil || disk.Version != tokenUsageDiskVersion {
		return
	}
	if len(disk.Files) > 0 {
		c.files = disk.Files
	}
	if disk.UpdatedAt != "" {
		if t, err := time.Parse(time.RFC3339, disk.UpdatedAt); err == nil {
			c.computedAt = t
		}
	}
}

func (c *tokenUsageCollector) saveDiskLocked(roots tokenUsageRoots, now time.Time) {
	fp := c.cachePath(roots)
	if fp == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(fp), 0o700); err != nil {
		return
	}
	payload := tokenUsageDiskCache{
		Version:   tokenUsageDiskVersion,
		UpdatedAt: now.UTC().Format(time.RFC3339),
		Files:     c.files,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	tmp := fp + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, fp)
}

func tokenUsageDayBounds(now time.Time) (loc *time.Location, todayStart time.Time, weekStart time.Time, todayKey string, weekStartKey string) {
	loc = now.Location()
	if loc == nil {
		loc = time.Local
	}
	localNow := now.In(loc)
	y, m, d := localNow.Date()
	todayStart = time.Date(y, m, d, 0, 0, 0, 0, loc)
	weekStart = todayStart.AddDate(0, 0, -(tokenUsageWindowDays - 1))
	todayKey = todayStart.Format("2006-01-02")
	weekStartKey = weekStart.Format("2006-01-02")
	return
}

func (c *tokenUsageCollector) summarizeLocked(now time.Time) *QuotaTokenUsage {
	_, _, _, todayKey, weekStartKey := tokenUsageDayBounds(now)
	tally := tokenTally{}
	for _, ent := range c.files {
		for day, models := range ent.Days {
			if day < weekStartKey || day > todayKey {
				continue
			}
			for model, tok := range models {
				if day == todayKey {
					tally.add(model, tok, tok)
				} else {
					tally.add(model, 0, tok)
				}
			}
		}
	}
	return tally.usage()
}

// Cached returns the currently cached token summary without spawning any scan.
func (c *tokenUsageCollector) Cached(now time.Time) *QuotaTokenUsage {
	if c == nil {
		return nil
	}
	roots := c.roots()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLoadedLocked(roots)
	return c.summarizeLocked(now)
}

// GetNonBlocking returns the cached summary immediately (0ms) and schedules a
// deduplicated background scan if the cache is missing or past TTL.
func (c *tokenUsageCollector) GetNonBlocking(now time.Time, onUpdated func()) *QuotaTokenUsage {
	if c == nil {
		return nil
	}
	roots := c.roots()
	c.mu.Lock()
	c.ensureLoadedLocked(roots)
	cur := c.summarizeLocked(now)
	stale := c.computedAt.IsZero() || now.Sub(c.computedAt) >= c.effectiveTTL()
	if stale && c.inFlight == nil {
		fl := &tokenScanFlight{done: make(chan struct{})}
		c.inFlight = fl
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), c.effectiveScanTimeout())
			defer cancel()
			changed := c.executeScan(bgCtx, fl)
			if changed && onUpdated != nil {
				onUpdated()
			}
		}()
	}
	c.mu.Unlock()
	return cur
}

// TriggerAsync schedules a debounced background scan (used on worker settle).
func (c *tokenUsageCollector) TriggerAsync(now time.Time, onUpdated func()) {
	if c == nil {
		return
	}
	roots := c.roots()
	c.mu.Lock()
	c.ensureLoadedLocked(roots)
	if c.inFlight != nil || (!c.lastWorkerAt.IsZero() && now.Sub(c.lastWorkerAt) < c.effectiveWorkerDebounce()) {
		c.mu.Unlock()
		return
	}
	c.lastWorkerAt = now
	fl := &tokenScanFlight{done: make(chan struct{})}
	c.inFlight = fl
	c.mu.Unlock()

	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), c.effectiveScanTimeout())
		defer cancel()
		changed := c.executeScan(bgCtx, fl)
		if changed && onUpdated != nil {
			onUpdated()
		}
	}()
}

// Refresh executes (or joins) a singleflight scan bounded by ctx and scanTimeout.
func (c *tokenUsageCollector) Refresh(ctx context.Context) *QuotaTokenUsage {
	if c == nil {
		return nil
	}
	roots := c.roots()
	c.mu.Lock()
	c.ensureLoadedLocked(roots)
	if fl := c.inFlight; fl != nil {
		c.mu.Unlock()
		select {
		case <-fl.done:
		case <-ctx.Done():
		}
		return c.Cached(c.now())
	}
	fl := &tokenScanFlight{done: make(chan struct{})}
	c.inFlight = fl
	c.mu.Unlock()

	runCtx, cancel := context.WithTimeout(context.Background(), c.effectiveScanTimeout())
	done := make(chan struct{})
	go func() {
		defer cancel()
		defer close(done)
		c.executeScan(runCtx, fl)
	}()

	select {
	case <-done:
	case <-ctx.Done():
	}
	return c.Cached(c.now())
}

func tokenFileCacheKey(source, path string) string {
	sum := sha256.Sum256([]byte(source + "\x00" + filepath.Clean(path)))
	return source + ":" + hex.EncodeToString(sum[:8])
}

func sameTokenUsage(a, b *QuotaTokenUsage) bool {
	if a == nil || b == nil {
		return a == b
	}
	return slices.Equal(a.Models, b.Models) // the totals are their sums
}

func addDayModelTokens(days map[string]map[string]int64, day, rawModel string, tok int64) {
	if days[day] == nil {
		days[day] = map[string]int64{}
	}
	days[day][normalizeTokenModelName(rawModel)] += tok
}

type tokenCandidateFile struct {
	source string
	path   string
	size   int64
	mod    time.Time
}

func (c *tokenUsageCollector) executeScan(ctx context.Context, fl *tokenScanFlight) bool {
	defer func() {
		c.mu.Lock()
		if c.inFlight == fl {
			c.inFlight = nil
		}
		close(fl.done)
		c.mu.Unlock()
	}()

	roots := c.roots()
	now := c.now()
	loc, _, weekStart, todayKey, weekStartKey := tokenUsageDayBounds(now)

	c.mu.Lock()
	c.ensureLoadedLocked(roots)
	prevSummary := c.summarizeLocked(now)
	prevFiles := make(map[string]tokenFileCacheEntry, len(c.files))
	for k, v := range c.files {
		prevFiles[k] = v
	}
	c.mu.Unlock()

	candidates := collectRecentTokenFiles(ctx, roots, weekStart)
	// Smallest first: one too big to read before the timeout can't keep the rest from ever being counted.
	slices.SortFunc(candidates, func(a, b tokenCandidateFile) int { return cmp.Compare(a.size, b.size) })
	nextFiles := make(map[string]tokenFileCacheEntry, len(candidates))

	for _, cand := range candidates {
		if ctx.Err() != nil {
			break
		}
		key := tokenFileCacheKey(cand.source, cand.path)
		modNano := cand.mod.UnixNano()
		if cached, ok := prevFiles[key]; ok && cached.Size == cand.size && cached.ModUnixNano == modNano {
			nextFiles[key] = pruneDaysEntry(cached, weekStartKey, todayKey)
			continue
		}
		days := scanTokenCandidate(ctx, cand, loc, weekStartKey, todayKey)
		if ctx.Err() != nil {
			break // read in part: read again next time
		}
		nextFiles[key] = tokenFileCacheEntry{
			Size:        cand.size,
			ModUnixNano: modNano,
			Days:        days,
		}
	}

	// If scan stopped early due to timeout/cancellation, retain prior entries for
	// files we didn't reach so partial scans never wipe already-known totals.
	if ctx.Err() != nil {
		for k, v := range prevFiles {
			if _, ok := nextFiles[k]; !ok {
				pruned := pruneDaysEntry(v, weekStartKey, todayKey)
				if len(pruned.Days) > 0 {
					nextFiles[k] = pruned
				}
			}
		}
	}

	c.mu.Lock()
	c.files = nextFiles
	c.computedAt = c.now()
	nextSummary := c.summarizeLocked(c.computedAt)
	c.saveDiskLocked(roots, c.computedAt)
	c.mu.Unlock()

	return !sameTokenUsage(prevSummary, nextSummary)
}

func pruneDaysEntry(ent tokenFileCacheEntry, minDay, maxDay string) tokenFileCacheEntry {
	ent.Days = maps.Clone(ent.Days)
	maps.DeleteFunc(ent.Days, func(day string, _ map[string]int64) bool { return day < minDay || day > maxDay })
	return ent
}

func collectRecentTokenFiles(ctx context.Context, roots tokenUsageRoots, cutoff time.Time) []tokenCandidateFile {
	var all []tokenCandidateFile
	addDir := func(source, dir string, match func(rel string, name string) bool) {
		if ctx.Err() != nil || strings.TrimSpace(dir) == "" || tccPermGuard.isDenied(dir) {
			return
		}
		var list []tokenCandidateFile
		_ = tccPermGuard.walkDir(dir, func(p string, d os.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if p != dir && strings.HasPrefix(name, ".") {
					return filepath.SkipDir
				}
				return nil
			}
			rel, _ := filepath.Rel(dir, p)
			if !match(rel, name) {
				return nil
			}
			fi, e := d.Info()
			if e != nil || fi.Size() <= 0 || fi.ModTime().Before(cutoff) {
				return nil
			}
			list = append(list, tokenCandidateFile{
				source: source,
				path:   p,
				size:   fi.Size(),
				mod:    fi.ModTime(),
			})
			return nil
		})
		if len(list) > tokenUsageMaxFilesPerSrc {
			sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
			list = list[:tokenUsageMaxFilesPerSrc]
		}
		all = append(all, list...)
	}

	// 1. Claude Code session transcripts (~/.claude/projects/**/*.jsonl)
	if roots.claudeConfigDir != "" {
		addDir("claude", filepath.Join(roots.claudeConfigDir, "projects"), func(_, name string) bool {
			return strings.HasSuffix(name, ".jsonl")
		})
	}

	// 2. Codex session rollouts (~/.codex/sessions/**/rollout-*.jsonl)
	if roots.codexHome != "" {
		addDir("codex", filepath.Join(roots.codexHome, "sessions"), func(_, name string) bool {
			return strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl")
		})
	}

	// 3. Antigravity CLI & Desktop conversation DBs
	if roots.home != "" {
		addFlatDBs := func(source, dir string) {
			if ctx.Err() != nil || tccPermGuard.isDenied(dir) {
				return
			}
			entries, err := tccPermGuard.readDir(dir)
			if err != nil {
				return
			}
			var list []tokenCandidateFile
			for _, d := range entries {
				if ctx.Err() != nil {
					break
				}
				if d.IsDir() || !strings.HasSuffix(d.Name(), ".db") {
					continue
				}
				fi, e := d.Info()
				if e != nil || fi.Size() <= 0 || fi.ModTime().Before(cutoff) {
					continue
				}
				list = append(list, tokenCandidateFile{
					source: source,
					path:   filepath.Join(dir, d.Name()),
					size:   fi.Size(),
					mod:    fi.ModTime(),
				})
			}
			if len(list) > tokenUsageMaxFilesPerSrc {
				sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
				list = list[:tokenUsageMaxFilesPerSrc]
			}
			all = append(all, list...)
		}
		addFlatDBs("agy", filepath.Join(roots.home, ".gemini", "antigravity-cli", "conversations"))
		addFlatDBs("agy", filepath.Join(roots.home, ".gemini", "antigravity", "conversations"))
	}

	// 4. Calico ACP/bridge session transcripts (~/.calico/transcripts/<kind>/*.jsonl)
	if roots.calicoDir != "" {
		addDir("bridge", filepath.Join(roots.calicoDir, "transcripts"), func(rel, name string) bool {
			return strings.HasSuffix(name, ".jsonl") && !strings.HasPrefix(rel, ".")
		})
	}

	return all
}

func scanTokenCandidate(ctx context.Context, cand tokenCandidateFile, loc *time.Location, minDay, maxDay string) map[string]map[string]int64 {
	switch cand.source {
	case "claude":
		return scanClaudeTokenFile(ctx, cand.path, cand.mod, loc, minDay, maxDay)
	case "codex":
		return scanCodexTokenFile(ctx, cand.path, cand.mod, loc, minDay, maxDay)
	case "agy":
		return scanAgyTokenDB(ctx, cand.path, cand.mod, loc, minDay, maxDay)
	case "bridge":
		return scanBridgeTokenFile(ctx, cand.path, cand.mod, loc, minDay, maxDay)
	default:
		return nil
	}
}

// forEachBoundedJSONLLine streams a JSONL file line-by-line with a bounded
// memory cap per line. Lines exceeding tokenUsageMaxLineBytes (e.g. embedded
// base64 screenshots) are safely drained and skipped without aborting the file.
func forEachBoundedJSONLLine(ctx context.Context, f io.Reader, fn func(line []byte)) {
	br := bufio.NewReaderSize(f, 64<<10)
	var buf []byte
	for {
		if ctx.Err() != nil {
			return
		}
		frag, err := br.ReadSlice('\n')
		if err == nil {
			if len(buf) == 0 {
				fn(frag)
			} else {
				if len(buf)+len(frag) <= tokenUsageMaxLineBytes {
					buf = append(buf, frag...)
					fn(buf)
				}
				buf = buf[:0]
			}
			continue
		}
		if err == bufio.ErrBufferFull {
			if len(buf)+len(frag) <= tokenUsageMaxLineBytes {
				buf = append(buf, frag...)
			} else {
				// Oversized line: drain until '\n' without retaining bytes.
				buf = buf[:0]
				for {
					_, derr := br.ReadSlice('\n')
					if derr != bufio.ErrBufferFull {
						if derr == io.EOF {
							return
						}
						break
					}
				}
			}
			continue
		}
		if len(frag) > 0 {
			if len(buf) == 0 {
				fn(frag)
			} else if len(buf)+len(frag) <= tokenUsageMaxLineBytes {
				buf = append(buf, frag...)
				fn(buf)
			}
		}
		return
	}
}

func parseTokenDay(rawTS string, fallback time.Time, loc *time.Location) string {
	s := strings.TrimSpace(rawTS)
	if s != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.In(loc).Format("2006-01-02")
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.In(loc).Format("2006-01-02")
		}
	}
	return fallback.In(loc).Format("2006-01-02")
}

func scanClaudeTokenFile(ctx context.Context, path string, mod time.Time, loc *time.Location, minDay, maxDay string) map[string]map[string]int64 {
	f, err := tccPermGuard.open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	type dedupUsage struct {
		day   string
		model string
		total int64
	}
	deduped := map[string]dedupUsage{}
	byDay := map[string]map[string]int64{}

	forEachBoundedJSONLLine(ctx, f, func(line []byte) {
		if !bytes.Contains(line, []byte(`"usage"`)) {
			return
		}
		var ev struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			RequestID string `json:"requestId"`
			// A fork's copy of a message (chat_fork.go, Claude Code's own too): the original counts it.
			ForkedFrom json.RawMessage `json:"forkedFrom"`
			Message    struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage *struct {
					In          int64 `json:"input_tokens"`
					CacheCreate int64 `json:"cache_creation_input_tokens"`
					CacheRead   int64 `json:"cache_read_input_tokens"`
					Out         int64 `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &ev) != nil || ev.Type != "assistant" || ev.ForkedFrom != nil || ev.Message.Usage == nil {
			return
		}
		u := ev.Message.Usage
		total := maxInt64(0, u.In) + maxInt64(0, u.CacheCreate) + maxInt64(0, u.CacheRead) + maxInt64(0, u.Out)
		if total <= 0 {
			return
		}
		day := parseTokenDay(ev.Timestamp, mod, loc)
		key := ""
		if ev.Message.ID != "" || ev.RequestID != "" {
			key = ev.Message.ID + "\x00" + ev.RequestID
		}
		if key != "" {
			prev, exists := deduped[key]
			if !exists || total >= prev.total {
				deduped[key] = dedupUsage{day: day, model: ev.Message.Model, total: total}
			}
			return
		}
		if day >= minDay && day <= maxDay {
			addDayModelTokens(byDay, day, ev.Message.Model, total)
		}
	})

	for _, du := range deduped {
		if du.total > 0 && du.day >= minDay && du.day <= maxDay {
			addDayModelTokens(byDay, du.day, du.model, du.total)
		}
	}
	if len(byDay) == 0 {
		return nil
	}
	return byDay
}

func scanCodexTokenFile(ctx context.Context, path string, mod time.Time, loc *time.Location, minDay, maxDay string) map[string]map[string]int64 {
	f, err := tccPermGuard.open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	byDay := map[string]map[string]int64{}
	var hasPrev bool
	var prevTotal int64
	var model string

	forEachBoundedJSONLLine(ctx, f, func(line []byte) {
		if !bytes.Contains(line, []byte(`"token_count"`)) && !bytes.Contains(line, []byte(`"turn_context"`)) &&
			!bytes.Contains(line, []byte(`"token_usage_record"`)) {
			return
		}
		var ev struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			Payload   struct {
				Type  string `json:"type"`
				Model string `json:"model"`
				Info  *struct {
					Total *struct {
						TotalTokens int64 `json:"total_tokens"`
						Input       int64 `json:"input_tokens"`
						Output      int64 `json:"output_tokens"`
					} `json:"total_token_usage"`
					Last *struct {
						TotalTokens int64 `json:"total_tokens"`
						Input       int64 `json:"input_tokens"`
						Output      int64 `json:"output_tokens"`
					} `json:"last_token_usage"`
				} `json:"info"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &ev) != nil {
			return
		}
		if ev.Type == "turn_context" || ev.Type == "token_usage_record" { // the counts that follow are this model's
			model = cmp.Or(ev.Payload.Model, model)
			return
		}
		if ev.Payload.Type != "token_count" || ev.Payload.Info == nil {
			return
		}
		info := ev.Payload.Info
		var curTotal, lastTok int64
		if info.Total != nil {
			curTotal = info.Total.TotalTokens
			if curTotal <= 0 {
				curTotal = maxInt64(0, info.Total.Input) + maxInt64(0, info.Total.Output)
			}
		}
		if info.Last != nil {
			lastTok = info.Last.TotalTokens
			if lastTok <= 0 {
				lastTok = maxInt64(0, info.Last.Input) + maxInt64(0, info.Last.Output)
			}
		}

		var delta int64
		if curTotal > 0 {
			if !hasPrev { // a fork's total starts at its parent's
				delta = cmp.Or(max(0, lastTok), curTotal)
			} else if curTotal > prevTotal {
				delta = curTotal - prevTotal
			} else if curTotal < prevTotal {
				// Counter reset within the same rollout file: count the turn's delta.
				delta = lastTok
			}
			prevTotal = curTotal
			hasPrev = true
		} else if lastTok > 0 {
			delta = lastTok
		}
		if delta <= 0 {
			return
		}
		day := parseTokenDay(ev.Timestamp, mod, loc)
		if day >= minDay && day <= maxDay {
			addDayModelTokens(byDay, day, model, delta)
		}
	})

	if len(byDay) == 0 {
		return nil
	}
	return byDay
}

func scanBridgeTokenFile(ctx context.Context, path string, mod time.Time, loc *time.Location, minDay, maxDay string) map[string]map[string]int64 {
	f, err := tccPermGuard.open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	byDay := map[string]map[string]int64{}
	forEachBoundedJSONLLine(ctx, f, func(line []byte) {
		if !bytes.Contains(line, []byte(`"usage"`)) && !bytes.Contains(line, []byte(`"usage_update"`)) {
			return
		}
		var head struct {
			Type      string          `json:"type"`
			TS        json.RawMessage `json:"ts"`
			Timestamp string          `json:"timestamp"`
			Model     string          `json:"model"` // none in a transcript from before bridges wrote it
		}
		if json.Unmarshal(line, &head) != nil || (head.Type != "usage" && head.Type != "usage_update") {
			return
		}
		used, _, inTok, outTok := parseACPUsagePayload(line)
		total := int64(used)
		if total <= 0 {
			total = int64(inTok) + int64(outTok)
		}
		if total <= 0 {
			return
		}
		day := parseBridgeDay(head.TS, head.Timestamp, mod, loc)
		if day >= minDay && day <= maxDay {
			addDayModelTokens(byDay, day, head.Model, total)
		}
	})

	if len(byDay) == 0 {
		return nil
	}
	return byDay
}

func parseBridgeDay(rawTS json.RawMessage, isoTS string, fallback time.Time, loc *time.Location) string {
	if isoTS != "" {
		return parseTokenDay(isoTS, fallback, loc)
	}
	trimmed := bytes.TrimSpace(rawTS)
	if len(trimmed) > 0 {
		if trimmed[0] == '"' {
			var s string
			if json.Unmarshal(trimmed, &s) == nil && s != "" {
				return parseTokenDay(s, fallback, loc)
			}
		} else {
			var num int64
			if json.Unmarshal(trimmed, &num) == nil && num > 0 {
				if num > 1_000_000_000_000 {
					return time.UnixMilli(num).In(loc).Format("2006-01-02")
				}
				return time.Unix(num, 0).In(loc).Format("2006-01-02")
			}
		}
	}
	return fallback.In(loc).Format("2006-01-02")
}

// scanAgyTokenDB reads read-only per-generation token usage from an Antigravity
// conversation SQLite DB (gen_metadata protobuf field 1.4: 2=input, 3=output,
// 5=cached_input; model slug/display at field 1.19 / 1.21 / 1.20). For
// single-day conversations it only touches the first and last step metadata
// rows to confirm the calendar day.
func scanAgyTokenDB(ctx context.Context, path string, mod time.Time, loc *time.Location, minDay, maxDay string) map[string]map[string]int64 {
	if ctx.Err() != nil {
		return nil
	}
	conn, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(500)")
	if err != nil {
		return nil
	}
	defer conn.Close()

	fallbackDay := mod.In(loc).Format("2006-01-02")
	firstDay := agyBoundaryStepDay(ctx, conn, "ASC", loc)
	lastDay := agyBoundaryStepDay(ctx, conn, "DESC", loc)

	singleDay := ""
	var stepDays []agyStepDayEntry
	switch {
	case firstDay != "" && lastDay != "" && firstDay == lastDay:
		singleDay = firstDay
	case firstDay == "" && lastDay == "":
		singleDay = fallbackDay
	case firstDay != "" && lastDay == "":
		singleDay = firstDay
	case firstDay == "" && lastDay != "":
		singleDay = lastDay
	default:
		// Multi-day conversation: map step indices to calendar days.
		stepDays = loadAgyStepDays(ctx, conn, loc)
	}

	if singleDay != "" && (singleDay < minDay || singleDay > maxDay) {
		return nil
	}

	rows, err := conn.QueryContext(ctx, `SELECT data FROM gen_metadata`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	byDay := map[string]map[string]int64{}
	seenReq := map[string]bool{}
	for rows.Next() {
		if ctx.Err() != nil {
			break
		}
		var blob []byte
		if rows.Scan(&blob) != nil || len(blob) == 0 {
			continue
		}
		tok, reqID, stepIdx, model := parseAgyGenMetadataTokens(blob)
		if tok <= 0 {
			continue
		}
		if reqID != "" {
			if seenReq[reqID] {
				continue
			}
			seenReq[reqID] = true
		}
		day := singleDay
		if day == "" {
			day = resolveAgyStepDay(stepDays, stepIdx, fallbackDay)
		}
		if day >= minDay && day <= maxDay {
			addDayModelTokens(byDay, day, model, tok)
		}
	}
	if len(byDay) == 0 {
		return nil
	}
	return byDay
}

type agyStepDayEntry struct {
	idx int
	day string
}

func agyBoundaryStepDay(ctx context.Context, conn *sql.DB, order string, loc *time.Location) string {
	q := `SELECT metadata FROM steps WHERE metadata IS NOT NULL ORDER BY idx ` + order + ` LIMIT 1`
	var blob []byte
	if err := conn.QueryRowContext(ctx, q).Scan(&blob); err != nil || len(blob) == 0 {
		return ""
	}
	if ts := parseAgyStepTimestamp(blob); ts > 0 {
		return time.Unix(ts, 0).In(loc).Format("2006-01-02")
	}
	return ""
}

func loadAgyStepDays(ctx context.Context, conn *sql.DB, loc *time.Location) []agyStepDayEntry {
	rows, err := conn.QueryContext(ctx, `SELECT idx, metadata FROM steps WHERE metadata IS NOT NULL ORDER BY idx ASC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []agyStepDayEntry
	for rows.Next() {
		if ctx.Err() != nil {
			break
		}
		var idx int
		var blob []byte
		if rows.Scan(&idx, &blob) != nil || len(blob) == 0 {
			continue
		}
		if ts := parseAgyStepTimestamp(blob); ts > 0 {
			out = append(out, agyStepDayEntry{
				idx: idx,
				day: time.Unix(ts, 0).In(loc).Format("2006-01-02"),
			})
		}
	}
	return out
}

func resolveAgyStepDay(steps []agyStepDayEntry, stepIdx int, fallback string) string {
	if len(steps) == 0 {
		return fallback
	}
	if stepIdx < 0 {
		return steps[len(steps)-1].day
	}
	i := sort.Search(len(steps), func(k int) bool { return steps[k].idx > stepIdx })
	if i > 0 {
		return steps[i-1].day
	}
	return steps[0].day
}

// parseAgyStepTimestamp extracts the protobuf google.protobuf.Timestamp at
// field 1 (seconds at 1.1) from a steps.metadata blob.
func parseAgyStepTimestamp(b []byte) int64 {
	for _, f1 := range pbBytes(b, 1) {
		var sec int64
		pbFields(f1, func(n, w int, v uint64, _ []byte) {
			if n == 1 && w == 0 && v >= 1_500_000_000 && v <= 4_000_000_000 {
				sec = int64(v)
			}
		})
		if sec > 0 {
			return sec
		}
	}
	return 0
}

// parseAgyGenMetadataTokens extracts total tokens (input + output + cached),
// deduplication ID, last_step_index, and normalized model name from a
// gen_metadata protobuf blob.
func parseAgyGenMetadataTokens(b []byte) (tokens int64, reqID string, stepIdx int, model string) {
	stepIdx = -1
	for _, f1 := range pbBytes(b, 1) {
		var names [4]string // slug, display name, kv model, kv enum: the first that names one counts
		named := func(i int, v string) {
			if names[i] == "" && len(v) <= 160 && utf8.ValidString(v) {
				names[i] = v
			}
		}
		pbFields(f1, func(n, w int, _ uint64, sub []byte) {
			switch {
			case n == 19 && w == 2:
				named(0, string(sub))
			case n == 21 && w == 2:
				named(1, string(sub))
			}
		})
		for _, f4 := range pbBytes(f1, 4) {
			const maxSaneFieldTokens = uint64(math.MaxInt64 / 4)
			var inTok, outTok, cachedTok int64
			pbFields(f4, func(n, w int, v uint64, sub []byte) {
				switch {
				case n == 2 && w == 0 && v <= maxSaneFieldTokens:
					inTok = int64(v)
				case n == 3 && w == 0 && v <= maxSaneFieldTokens:
					outTok = int64(v)
				case n == 5 && w == 0 && v <= maxSaneFieldTokens:
					cachedTok = int64(v)
				case n == 7 && w == 2 && reqID == "" && len(sub) > 0 && len(sub) <= 128 && utf8.Valid(sub):
					reqID = string(sub)
				}
			})
			if sum := maxInt64(0, inTok) + maxInt64(0, outTok) + maxInt64(0, cachedTok); sum > 0 {
				tokens = sum
			}
		}
		for _, kv := range pbBytes(f1, 20) {
			var k, v string
			pbFields(kv, func(n, w int, _ uint64, sub []byte) {
				if w != 2 {
					return
				}
				if n == 1 {
					k = string(sub)
				} else if n == 2 {
					v = string(sub)
				}
			})
			switch k {
			case "last_step_index":
				if idx, err := strconv.Atoi(v); err == nil && idx >= 0 {
					stepIdx = idx
				}
			case "request_id":
				if reqID == "" && v != "" && len(v) <= 128 {
					reqID = v
				}
			case "model", "model_id", "model_name":
				named(2, v)
			case "model_enum":
				named(3, v)
			}
		}
		for _, name := range names {
			if model = normalizeTokenModelName(name); model != tokenModelUnknown {
				break
			}
		}
		if tokens > 0 {
			break
		}
	}
	return tokens, reqID, stepIdx, model
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// ---------------------------------------------------------------- generic usage-plugin discovery

// The quota footer uses the manifest's quota-footer tag or the existing
// token-usage tag.
func declaresQuotaFooter(mf LocalPluginManifest) bool {
	for _, keyword := range mf.Keywords {
		switch strings.ToLower(strings.TrimSpace(keyword)) {
		case "quota-footer", "quota_footer", "token-usage", "token_usage":
			return true
		}
	}
	return false
}

// quotaUsageLinkHref returns a safe, browser-navigable href for a plugin web
// page: Hub's authenticated loopback proxy route (/plugins/<id>/) when webURL
// is loopback, or a validated https:// URL for remote pages.
func quotaUsageLinkHref(id, webURL string) string {
	if proxy := pluginWebProxyURL(id, webURL); proxy != "" {
		return proxy
	}
	clean, err := validatePluginWebURL(webURL)
	if err != nil || clean == "" {
		return ""
	}
	u, err := url.Parse(clean)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return ""
	}
	return clean
}

// DiscoverUsageLink inspects installed local plugins non-blockingly and returns
// a ready web page link from a plugin that opted in to the quota footer.
func (m *LocalPluginManager) DiscoverUsageLink(triggerProbe bool, onReady func()) *QuotaUsageLink {
	if m == nil || strings.TrimSpace(m.calicoDir) == "" {
		return nil
	}
	items, _ := m.discover()
	if len(items) == 0 {
		return nil
	}

	var best *QuotaUsageLink
	var bestService bool
	var pendingProbes []*discoveredLocalPlugin

	for _, it := range items {
		if it == nil || it.meta.Disabled || it.permError != "" || !declaresQuotaFooter(it.manifest) {
			continue
		}
		statusCmd, startCmd, _, _, _ := m.effectiveCommands(&it.manifest)
		m.mu.Lock()
		probe, hasProbe := m.probeCache[it.id]
		m.mu.Unlock()

		webURL := m.effectiveWebURL(it, probe)
		href := quotaUsageLinkHref(it.id, webURL)
		needsServiceConn := it.manifest.Kind == "service" || len(startCmd) > 0

		if hasProbe {
			if needsServiceConn && probe.state != "connected" {
				continue
			}
			if !needsServiceConn && probe.state == "disabled" {
				continue
			}
		} else if needsServiceConn || len(statusCmd) > 0 {
			if triggerProbe && len(statusCmd) > 0 {
				pendingProbes = append(pendingProbes, it)
			}
			continue
		}
		if href == "" {
			continue
		}
		name := cleanUsageLinkName(it.manifest.Name, it.id)
		if name == "" {
			continue
		}
		service := it.manifest.Kind == "service"
		if best == nil || (service && !bestService) || (service == bestService && it.id < best.PluginID) {
			best = &QuotaUsageLink{PluginID: it.id, Name: name, URL: href}
			bestService = service
		}
	}

	if triggerProbe && len(pendingProbes) > 0 {
		m.mu.Lock()
		bgCtx := m.backgroundCtxLocked()
		bgErr := bgCtx.Err()
		m.mu.Unlock()
		if bgErr == nil {
			for _, it := range pendingProbes {
				item := it
				go func() {
					pctx, cancel := context.WithTimeout(bgCtx, effectiveStatusTimeout(&item.manifest)+2*time.Second)
					defer cancel()
					pr := m.probeOne(pctx, item, false)
					if pr.state == "connected" && onReady != nil {
						onReady()
					}
				}()
			}
		}
	}

	return best
}

func cleanUsageLinkName(rawName, fallbackID string) string {
	s := strings.TrimSpace(rawName)
	if s == "" {
		s = strings.TrimSpace(fallbackID)
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

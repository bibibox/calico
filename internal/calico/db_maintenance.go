package calico

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// dbJournalSizeLimitBytes caps retained WAL size after checkpoints to 16 MiB.
	dbJournalSizeLimitBytes int64 = 16 << 20

	// Retention windows for operational/ephemeral process tables.
	// Core user data (entries, threads, kv, workers) is NEVER pruned here.
	dbMaintTriggerRetention       = 14 * 24 * time.Hour
	dbMaintApprovalRetention      = 14 * 24 * time.Hour
	dbMaintDisabledTimerRetention = 30 * 24 * time.Hour

	// Small per-transaction delete batch size keeps write locks brief so live
	// hub operations can interleave smoothly between batches.
	dbMaintDeleteBatchSize      = 500
	dbMaintIncrementalPages     = 2000 // ~8 MiB at 4 KiB page_size
	dbMaintIncrementalMaxPasses = 16
	dbMaintFullVacuumFragPct    = 20.0
	dbMaintMinInterval          = 20 * time.Hour
	dbMaintLastRunKVKey         = "last_db_maint"

	// Low-peak local-time window for fallback scheduled maintenance when Dream
	// is disabled or did not run.
	dbMaintLowPeakStartHour = 2
	dbMaintLowPeakEndHour   = 5
)

// DBHealthStats is a lightweight, read-only health snapshot of herd.db intended
// for maintenance logs and on-demand inspection (never called on /api/super).
type DBHealthStats struct {
	DBBytes          int64            `json:"db_bytes"`
	WALBytes         int64            `json:"wal_bytes"`
	SHMBytes         int64            `json:"shm_bytes,omitempty"`
	PageSize         int64            `json:"page_size"`
	PageCount        int64            `json:"page_count"`
	FreelistCount    int64            `json:"freelist_count"`
	FragPct          float64          `json:"frag_pct"`
	AutoVacuum       int              `json:"auto_vacuum"`
	JournalSizeLimit int64            `json:"journal_size_limit"`
	WALBlockedStreak int              `json:"wal_blocked_streak,omitempty"`
	RowCounts        map[string]int64 `json:"row_counts"`
}

var dbHealthTables = []string{
	"entries",
	"triggers",
	"workers",
	"threads",
	"timers",
	"approval_tokens",
	"search_docs",
}

func dbFragPct(pageCount, freelistCount int64) float64 {
	if pageCount <= 0 || freelistCount <= 0 {
		return 0
	}
	pct := float64(freelistCount) * 100.0 / float64(pageCount)
	return math.Round(pct*100) / 100
}

// decideDBVacuumAction picks the safest space-reclamation strategy given the
// current SQLite auto_vacuum mode and fragmentation ratio:
//   - "vacuum" when allowFullVacuum is true AND either migrating off
//     auto_vacuum != INCREMENTAL (2) on a non-empty DB or fragmentation > 20%.
//   - "incremental" when auto_vacuum == INCREMENTAL (2) and dead pages exist.
//   - "none" otherwise.
func decideDBVacuumAction(autoVacuum int, pageCount, freelistCount int64, allowFullVacuum bool) string {
	if pageCount <= 0 {
		return "none"
	}
	fragPct := dbFragPct(pageCount, freelistCount)
	if allowFullVacuum {
		if autoVacuum != 2 {
			return "vacuum"
		}
		if freelistCount > 0 && fragPct > dbMaintFullVacuumFragPct {
			return "vacuum"
		}
	}
	if autoVacuum == 2 && freelistCount > 0 {
		return "incremental"
	}
	return "none"
}

func isDBLowPeakHour(now time.Time) bool {
	h := now.Hour()
	return h >= dbMaintLowPeakStartHour && h < dbMaintLowPeakEndHour
}

func fileSizeOrZero(path string) int64 {
	if path == "" {
		return 0
	}
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}

// readDBHealth collects read-only SQLite storage, WAL, fragmentation, and key
// table row-count metrics without mutating database state.
func readDBHealth(db *sql.DB, dbPath string) (DBHealthStats, error) {
	stats := DBHealthStats{
		RowCounts: make(map[string]int64, len(dbHealthTables)),
	}
	if db == nil {
		return stats, nil
	}
	stats.DBBytes = fileSizeOrZero(dbPath)
	stats.WALBytes = fileSizeOrZero(dbPath + "-wal")
	stats.SHMBytes = fileSizeOrZero(dbPath + "-shm")

	if err := db.QueryRow(`PRAGMA page_size`).Scan(&stats.PageSize); err != nil {
		return stats, fmt.Errorf("pragma page_size: %w", err)
	}
	if err := db.QueryRow(`PRAGMA page_count`).Scan(&stats.PageCount); err != nil {
		return stats, fmt.Errorf("pragma page_count: %w", err)
	}
	if err := db.QueryRow(`PRAGMA freelist_count`).Scan(&stats.FreelistCount); err != nil {
		return stats, fmt.Errorf("pragma freelist_count: %w", err)
	}
	if err := db.QueryRow(`PRAGMA auto_vacuum`).Scan(&stats.AutoVacuum); err != nil {
		return stats, fmt.Errorf("pragma auto_vacuum: %w", err)
	}
	if err := db.QueryRow(`PRAGMA journal_size_limit`).Scan(&stats.JournalSizeLimit); err != nil {
		return stats, fmt.Errorf("pragma journal_size_limit: %w", err)
	}
	stats.FragPct = dbFragPct(stats.PageCount, stats.FreelistCount)

	for _, tbl := range dbHealthTables {
		var n int64
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + tbl).Scan(&n); err == nil {
			stats.RowCounts[tbl] = n
		}
	}
	return stats, nil
}

// DBHealth returns a lightweight read-only health snapshot of herd.db.
func (sp *Super) DBHealth() (DBHealthStats, error) {
	rdb := sp.readDB()
	if rdb == nil {
		return DBHealthStats{RowCounts: map[string]int64{}}, nil
	}
	dbPath := ""
	if sp.dir != "" {
		dbPath = filepath.Join(sp.dir, "herd.db")
	}
	stats, err := readDBHealth(rdb, dbPath)
	if err != nil {
		return stats, err
	}
	sp.mu.Lock()
	stats.WALBlockedStreak = sp.walBlockedStreak
	sp.mu.Unlock()
	return stats, nil
}

func timerLastActivity(t *Timer) time.Time {
	if t == nil {
		return time.Time{}
	}
	var latest time.Time
	if t.LastRun != nil && t.LastRun.After(latest) {
		latest = *t.LastRun
	}
	for _, r := range t.Runs {
		if r.EndedAt != nil && r.EndedAt.After(latest) {
			latest = *r.EndedAt
		}
		if r.FiredAt.After(latest) {
			latest = r.FiredAt
		}
	}
	if !t.NextRun.IsZero() && t.NextRun.After(latest) {
		latest = t.NextRun
	}
	return latest
}

// isStaleDisabledTimer reports whether a timer is a completed one-shot
// ("in"/"at") timer that is disabled, has actually fired, and has had no
// activity since cutoff. Enabled timers, user-paused recurring timers
// (daily/weekdays/weekly/every/cron), unfired timers, and timers without
// timestamp evidence are always preserved.
func isStaleDisabledTimer(t *Timer, cutoff time.Time) bool {
	if t == nil || t.Enabled {
		return false
	}
	if !isOneShotSpec(strings.ToLower(t.Spec)) {
		return false
	}
	if t.LastRun == nil && t.FireCount <= 0 && len(t.Runs) == 0 {
		return false
	}
	ref := timerLastActivity(t)
	if ref.IsZero() {
		return false
	}
	return ref.Before(cutoff)
}

func loadLastDBMaintFromDB(db *sql.DB) time.Time {
	if db == nil {
		return time.Time{}
	}
	var raw string
	if err := db.QueryRow(`SELECT v FROM kv WHERE k = ?`, dbMaintLastRunKVKey).Scan(&raw); err != nil {
		return time.Time{}
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts
	}
	return time.Time{}
}

func persistLastDBMaintOnDB(db *sql.DB, at time.Time) error {
	if db == nil || at.IsZero() {
		return nil
	}
	_, err := db.Exec(
		`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`,
		dbMaintLastRunKVKey, at.UTC().Format(time.RFC3339),
	)
	return err
}

func (sp *Super) loadLastDBMaint() time.Time {
	if sp == nil || sp.db == nil {
		return time.Time{}
	}
	ts := loadLastDBMaintFromDB(sp.db)
	sp.mu.Lock()
	if !ts.IsZero() && ts.After(sp.lastDBMaint) {
		sp.lastDBMaint = ts
	}
	sp.lastDBMaintLoaded = true
	out := sp.lastDBMaint
	sp.mu.Unlock()
	return out
}

func (sp *Super) lastDBMaintTime() time.Time {
	if sp == nil {
		return time.Time{}
	}
	sp.mu.Lock()
	last := sp.lastDBMaint
	loaded := sp.lastDBMaintLoaded
	sp.mu.Unlock()
	if !loaded && last.IsZero() && sp.db != nil {
		return sp.loadLastDBMaint()
	}
	return last
}

// pruneExpiredTriggersBatched deletes terminal ('delivered', 'ignored')
// triggers older than cutoff in small transactions to prevent long write locks.
// Active/queued triggers and recent rows are never touched.
func pruneExpiredTriggersBatched(db *sql.DB, cutoff time.Time, batchSize int) ([]string, error) {
	if db == nil {
		return nil, nil
	}
	if batchSize <= 0 {
		batchSize = dbMaintDeleteBatchSize
	}
	cutoffUnix := cutoff.Unix()
	var deleted []string
	for {
		tx, err := beginWriteTx(db)
		if err != nil {
			return deleted, err
		}
		rows, err := tx.Query(
			`SELECT id FROM triggers WHERE status IN ('delivered', 'ignored') AND at < ? ORDER BY at ASC LIMIT ?`,
			cutoffUnix, batchSize,
		)
		if err != nil {
			tx.Rollback()
			return deleted, err
		}
		batch := make([]string, 0, batchSize)
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				tx.Rollback()
				return deleted, err
			}
			batch = append(batch, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			tx.Rollback()
			return deleted, err
		}
		rows.Close()
		if len(batch) == 0 {
			tx.Rollback()
			break
		}
		stmt, err := tx.Prepare(`DELETE FROM triggers WHERE id = ? AND status IN ('delivered', 'ignored')`)
		if err != nil {
			tx.Rollback()
			return deleted, err
		}
		for _, id := range batch {
			if _, err := stmt.Exec(id); err != nil {
				stmt.Close()
				tx.Rollback()
				return deleted, err
			}
		}
		stmt.Close()
		if err := tx.Commit(); err != nil {
			return deleted, err
		}
		deleted = append(deleted, batch...)
		if len(batch) < batchSize {
			break
		}
	}
	return deleted, nil
}

// pruneExpiredApprovalTokensBatched deletes used/revoked or long-expired
// approval tokens older than cutoff in small batched transactions.
func pruneExpiredApprovalTokensBatched(db *sql.DB, cutoff time.Time, batchSize int) ([]string, error) {
	if db == nil {
		return nil, nil
	}
	if batchSize <= 0 {
		batchSize = dbMaintDeleteBatchSize
	}
	cutoffUnix := cutoff.Unix()
	var deleted []string
	for {
		tx, err := beginWriteTx(db)
		if err != nil {
			return deleted, err
		}
		rows, err := tx.Query(
			`SELECT token FROM approval_tokens
			 WHERE (status IN ('used', 'revoked') AND (CASE WHEN used_at > 0 THEN used_at ELSE created_at END) < ?)
			    OR (expires_at > 0 AND expires_at < ?)
			 ORDER BY created_at ASC LIMIT ?`,
			cutoffUnix, cutoffUnix, batchSize,
		)
		if err != nil {
			tx.Rollback()
			return deleted, err
		}
		batch := make([]string, 0, batchSize)
		for rows.Next() {
			var tok string
			if err := rows.Scan(&tok); err != nil {
				rows.Close()
				tx.Rollback()
				return deleted, err
			}
			batch = append(batch, tok)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			tx.Rollback()
			return deleted, err
		}
		rows.Close()
		if len(batch) == 0 {
			tx.Rollback()
			break
		}
		stmt, err := tx.Prepare(`DELETE FROM approval_tokens WHERE token = ?`)
		if err != nil {
			tx.Rollback()
			return deleted, err
		}
		for _, tok := range batch {
			if _, err := stmt.Exec(tok); err != nil {
				stmt.Close()
				tx.Rollback()
				return deleted, err
			}
		}
		stmt.Close()
		if err := tx.Commit(); err != nil {
			return deleted, err
		}
		deleted = append(deleted, batch...)
		if len(batch) < batchSize {
			break
		}
	}
	return deleted, nil
}

// pruneStaleDisabledTimersBatched deletes disabled timers whose last fire or
// scheduled run is older than cutoff in small batched transactions.
func pruneStaleDisabledTimersBatched(db *sql.DB, cutoff time.Time, batchSize int) ([]string, error) {
	if db == nil {
		return nil, nil
	}
	if batchSize <= 0 {
		batchSize = dbMaintDeleteBatchSize
	}
	rows, err := db.Query(`SELECT id, data FROM timers`)
	if err != nil {
		return nil, err
	}
	var staleIDs []string
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		var tm Timer
		if err := json.Unmarshal([]byte(raw), &tm); err != nil {
			continue
		}
		if isStaleDisabledTimer(&tm, cutoff) {
			staleIDs = append(staleIDs, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(staleIDs) == 0 {
		return nil, nil
	}

	var deleted []string
	for start := 0; start < len(staleIDs); start += batchSize {
		end := min(start+batchSize, len(staleIDs))
		chunk := staleIDs[start:end]
		tx, err := db.Begin()
		if err != nil {
			return deleted, err
		}
		stmt, err := tx.Prepare(`DELETE FROM timers WHERE id = ?`)
		if err != nil {
			tx.Rollback()
			return deleted, err
		}
		for _, id := range chunk {
			if _, err := stmt.Exec(id); err != nil {
				stmt.Close()
				tx.Rollback()
				return deleted, err
			}
		}
		stmt.Close()
		if err := tx.Commit(); err != nil {
			return deleted, err
		}
		deleted = append(deleted, chunk...)
	}
	return deleted, nil
}

func optimizeSearchFTS(db *sql.DB) (bool, error) {
	if db == nil {
		return false, nil
	}
	var exists int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='search_fts'`).Scan(&exists); err != nil {
		return false, err
	}
	if exists == 0 {
		return false, nil
	}
	if _, err := db.Exec(`INSERT INTO search_fts(search_fts) VALUES('optimize')`); err != nil {
		return false, err
	}
	return true, nil
}

type dbMaintenanceOpts struct {
	TriggerRetention       time.Duration
	ApprovalRetention      time.Duration
	DisabledTimerRetention time.Duration
	BatchSize              int
	AllowFullVacuum        bool
	IncrementalPages       int
	IncrementalMaxPasses   int
}

func defaultDBMaintenanceOpts() dbMaintenanceOpts {
	return dbMaintenanceOpts{
		TriggerRetention:       dbMaintTriggerRetention,
		ApprovalRetention:      dbMaintApprovalRetention,
		DisabledTimerRetention: dbMaintDisabledTimerRetention,
		BatchSize:              dbMaintDeleteBatchSize,
		AllowFullVacuum:        true,
		IncrementalPages:       dbMaintIncrementalPages,
		IncrementalMaxPasses:   dbMaintIncrementalMaxPasses,
	}
}

type dbMaintenanceReport struct {
	Before                DBHealthStats       `json:"before"`
	After                 DBHealthStats       `json:"after"`
	DeletedTriggers       int                 `json:"deleted_triggers"`
	DeletedApprovalTokens int                 `json:"deleted_approval_tokens"`
	DeletedTimers         int                 `json:"deleted_timers"`
	DeletedTriggerIDs     []string            `json:"-"`
	DeletedApprovalIDs    []string            `json:"-"`
	DeletedTimerIDs       []string            `json:"-"`
	FTSOptimized          bool                `json:"fts_optimized"`
	VacuumAction          string              `json:"vacuum_action"`
	IncrementalPasses     int                 `json:"incremental_passes"`
	WALCheckpointed       bool                `json:"wal_checkpointed"`
	WALResult             walCheckpointResult `json:"wal_result"`
	Duration              time.Duration       `json:"duration"`
}

// runDBMaintenanceOnDB executes Batch-1 database governance directly on db:
//  1. Batched pruning of expired terminal triggers (>14d), expired/used
//     approval_tokens (>14d), and stale disabled timers (>30d).
//     Core tables (entries, threads, kv, workers) are NEVER deleted.
//  2. FTS5 segment merge (`optimize`).
//  3. Dead-page reclamation (`auto_vacuum=INCREMENTAL` + `incremental_vacuum`,
//     or one-step low-peak `VACUUM` when migrating from auto_vacuum=0 or
//     fragmentation >20%).
//  4. `PRAGMA wal_checkpoint(TRUNCATE)` to cap/truncate lingering WAL files.
func runDBMaintenanceOnDB(db *sql.DB, dbPath string, now time.Time, opts dbMaintenanceOpts) (dbMaintenanceReport, error) {
	return runDBMaintenanceWithHook(db, dbPath, now, opts, nil)
}

func runDBMaintenanceWithHook(db *sql.DB, dbPath string, now time.Time, opts dbMaintenanceOpts, onPruned func(delTrigs, delToks, delTimers []string)) (dbMaintenanceReport, error) {
	start := time.Now()
	var rep dbMaintenanceReport
	if db == nil {
		return rep, nil
	}
	if opts.TriggerRetention <= 0 {
		opts.TriggerRetention = dbMaintTriggerRetention
	}
	if opts.ApprovalRetention <= 0 {
		opts.ApprovalRetention = dbMaintApprovalRetention
	}
	if opts.DisabledTimerRetention <= 0 {
		opts.DisabledTimerRetention = dbMaintDisabledTimerRetention
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = dbMaintDeleteBatchSize
	}
	if opts.IncrementalPages <= 0 {
		opts.IncrementalPages = dbMaintIncrementalPages
	}
	if opts.IncrementalMaxPasses <= 0 {
		opts.IncrementalMaxPasses = dbMaintIncrementalMaxPasses
	}

	var err error
	rep.Before, err = readDBHealth(db, dbPath)
	if err != nil {
		return rep, err
	}

	// Ensure WAL retention ceiling is enforced on this connection.
	_, _ = db.Exec(fmt.Sprintf(`PRAGMA journal_size_limit=%d`, dbJournalSizeLimitBytes))

	// 1. Prune expired operational rows in small transactions.
	delTrigs, err := pruneExpiredTriggersBatched(db, now.Add(-opts.TriggerRetention), opts.BatchSize)
	if err != nil {
		return rep, fmt.Errorf("prune triggers: %w", err)
	}
	rep.DeletedTriggerIDs = delTrigs
	rep.DeletedTriggers = len(delTrigs)

	delToks, err := pruneExpiredApprovalTokensBatched(db, now.Add(-opts.ApprovalRetention), opts.BatchSize)
	if err != nil {
		return rep, fmt.Errorf("prune approval_tokens: %w", err)
	}
	rep.DeletedApprovalIDs = delToks
	rep.DeletedApprovalTokens = len(delToks)

	delTimers, err := pruneStaleDisabledTimersBatched(db, now.Add(-opts.DisabledTimerRetention), opts.BatchSize)
	if err != nil {
		return rep, fmt.Errorf("prune timers: %w", err)
	}
	rep.DeletedTimerIDs = delTimers
	rep.DeletedTimers = len(delTimers)

	if onPruned != nil {
		onPruned(delTrigs, delToks, delTimers)
	}

	// 2. Merge FTS5 B-tree segments to reclaim search index fragmentation.
	ftsOpt, err := optimizeSearchFTS(db)
	if err != nil {
		return rep, fmt.Errorf("fts5 optimize: %w", err)
	}
	rep.FTSOptimized = ftsOpt

	// 3. Reclaim dead pages (auto_vacuum=INCREMENTAL + incremental_vacuum, or
	//    one-step low-peak VACUUM when switching off auto_vacuum=0 or frag >20%).
	mid, err := readDBHealth(db, dbPath)
	if err != nil {
		return rep, err
	}
	action := decideDBVacuumAction(mid.AutoVacuum, mid.PageCount, mid.FreelistCount, opts.AllowFullVacuum)
	rep.VacuumAction = action
	switch action {
	case "vacuum":
		if mid.AutoVacuum != 2 {
			if _, err := db.Exec(`PRAGMA auto_vacuum=INCREMENTAL`); err != nil {
				return rep, fmt.Errorf("pragma auto_vacuum=INCREMENTAL: %w", err)
			}
		}
		if _, err := db.Exec(`VACUUM`); err != nil {
			return rep, fmt.Errorf("vacuum: %w", err)
		}
	case "incremental":
		prevFree := mid.FreelistCount
		for pass := 0; pass < opts.IncrementalMaxPasses && prevFree > 0; pass++ {
			if _, err := db.Exec(fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, opts.IncrementalPages)); err != nil {
				return rep, fmt.Errorf("incremental_vacuum: %w", err)
			}
			rep.IncrementalPasses++
			var curFree int64
			if err := db.QueryRow(`PRAGMA freelist_count`).Scan(&curFree); err != nil || curFree >= prevFree {
				break
			}
			prevFree = curFree
		}
	}

	// 3b. Persist last maintenance timestamp in kv before the final WAL truncate
	//     so restarts within 02:00-05:00 do not repeat full VACUUM and WAL stays at 0B.
	if err := persistLastDBMaintOnDB(db, now); err != nil {
		log.Printf("db maintenance: persist %s: %v", dbMaintLastRunKVKey, err)
	}

	// 4. Truncate WAL to release accumulated journal frames back to disk.
	walRes, err := walCheckpoint(db, "TRUNCATE")
	if err != nil {
		return rep, fmt.Errorf("wal_checkpoint(TRUNCATE): %w", err)
	}
	rep.WALCheckpointed = true
	rep.WALResult = walRes

	rep.After, err = readDBHealth(db, dbPath)
	if err != nil {
		return rep, err
	}
	rep.Duration = time.Since(start)
	return rep, nil
}

// reconcilePrunedState removes IDs already pruned from SQLite out of in-memory
// working sets and flush caches so subsequent flushes never re-insert them.
func (sp *Super) reconcilePrunedState(delTrigs, delToks, delTimers []string) {
	if sp == nil || (len(delTrigs) == 0 && len(delToks) == 0 && len(delTimers) == 0) {
		return
	}
	trigSet := make(map[string]bool, len(delTrigs))
	for _, id := range delTrigs {
		trigSet[id] = true
	}
	tokSet := make(map[string]bool, len(delToks))
	for _, tok := range delToks {
		tokSet[tok] = true
	}
	timerSet := make(map[string]bool, len(delTimers))
	for _, id := range delTimers {
		timerSet[id] = true
	}

	sp.flushMu.Lock()
	defer sp.flushMu.Unlock()

	sp.mu.Lock()
	if sp.st != nil {
		if len(trigSet) > 0 && len(sp.st.Triggers) > 0 {
			kept := sp.st.Triggers[:0]
			for _, t := range sp.st.Triggers {
				if t != nil && trigSet[t.ID] && (t.Status == "delivered" || t.Status == "ignored") {
					continue
				}
				kept = append(kept, t)
			}
			sp.st.Triggers = kept
		}
		if len(timerSet) > 0 && len(sp.st.Timers) > 0 {
			kept := sp.st.Timers[:0]
			for _, tm := range sp.st.Timers {
				if tm != nil && timerSet[tm.ID] && !tm.Enabled {
					continue
				}
				kept = append(kept, tm)
			}
			sp.st.Timers = kept
		}
	}
	if len(tokSet) > 0 && len(sp.approvalTokens) > 0 {
		for tok := range tokSet {
			delete(sp.approvalTokens, tok)
		}
	}
	if sp.saved != nil {
		for id := range trigSet {
			delete(sp.saved.triggers, id)
		}
		for id := range timerSet {
			sp.saved.invalidateTimer(id)
		}
	}
	sp.mu.Unlock()
}

// runDBMaintenance executes Batch-1 database governance safely against sp.db,
// flushing pending state first and synchronizing pruned IDs with in-memory caches.
func (sp *Super) runDBMaintenance(now time.Time, opts dbMaintenanceOpts) (dbMaintenanceReport, error) {
	if sp == nil || sp.db == nil {
		return dbMaintenanceReport{}, nil
	}
	sp.dbMaintMu.Lock()
	defer sp.dbMaintMu.Unlock()

	sp.walCheckpointMu.Lock()
	defer sp.walCheckpointMu.Unlock()

	sp.flush()

	dbPath := ""
	if sp.dir != "" {
		dbPath = filepath.Join(sp.dir, "herd.db")
	}

	if opts.AllowFullVacuum && !sp.searchBackfillIdle() {
		opts.AllowFullVacuum = false
	}

	rep, err := runDBMaintenanceWithHook(sp.db, dbPath, now, opts, sp.reconcilePrunedState)
	if err != nil {
		return rep, err
	}

	sp.mu.Lock()
	sp.lastDBMaint = now
	sp.lastDBMaintLoaded = true
	sp.lastWALPassive = now
	if rep.WALResult.Busy == 0 {
		sp.lastWALTruncate = now
	}
	sp.mu.Unlock()

	log.Printf("db maintenance: deleted(triggers=%d approvals=%d timers=%d) fts_opt=%v vacuum=%s(passes=%d) db=%dB->%dB wal=%dB->%dB frag=%.1f%%->%.1f%% dur=%s",
		rep.DeletedTriggers, rep.DeletedApprovalTokens, rep.DeletedTimers,
		rep.FTSOptimized, rep.VacuumAction, rep.IncrementalPasses,
		rep.Before.DBBytes, rep.After.DBBytes,
		rep.Before.WALBytes, rep.After.WALBytes,
		rep.Before.FragPct, rep.After.FragPct,
		rep.Duration.Round(time.Millisecond),
	)
	return rep, nil
}

// startDBMaintenanceAsync runs runDBMaintenance in a non-blocking background
// goroutine protected by an atomic re-entrancy guard so Super.Run and
// post-Dream ensureRouter never block on SQLite pruning or VACUUM.
func (sp *Super) startDBMaintenanceAsync(reason string, now time.Time, opts dbMaintenanceOpts) bool {
	if sp == nil || sp.db == nil {
		return false
	}
	if !sp.dbMaintRunning.CompareAndSwap(false, true) {
		return false
	}
	sp.dbMaintWG.Add(1)
	go func() {
		defer sp.dbMaintWG.Done()
		defer sp.dbMaintRunning.Store(false)
		if _, err := sp.runDBMaintenance(now, opts); err != nil && !errors.Is(err, sql.ErrConnDone) && !strings.Contains(err.Error(), "database is closed") {
			log.Printf("db maintenance (%s): %v", reason, err)
		}
	}()
	return true
}

// startWALCheckpointAsync runs maybeCheckpointWAL in a non-blocking background
// goroutine protected by an atomic re-entrancy guard and WaitGroup so Super.Run
// never blocks router ticks, wakes, flushes, or shutdown on WAL TRUNCATE I/O.
func (sp *Super) startWALCheckpointAsync(now time.Time) bool {
	if sp == nil || sp.db == nil || sp.dbMaintRunning.Load() {
		return false
	}
	if !sp.walCheckpointRun.CompareAndSwap(false, true) {
		return false
	}
	fn := sp.walCheckpointFn
	sp.walCheckpointWG.Add(1)
	go func() {
		defer sp.walCheckpointWG.Done()
		defer sp.walCheckpointRun.Store(false)
		if fn != nil {
			fn(now)
			return
		}
		sp.maybeCheckpointWAL(now)
	}()
	return true
}

func (sp *Super) waitDBMaintenance() {
	if sp != nil {
		sp.walCheckpointWG.Wait()
		sp.dbMaintWG.Wait()
	}
}

// maybeRunNightlyDBMaintenance triggers asynchronous database maintenance at
// the end of a nightly Dream (throttled to at most once per dbMaintMinInterval
// and persisted across restarts via kv).
func (sp *Super) maybeRunNightlyDBMaintenance(now time.Time) bool {
	if sp == nil || sp.db == nil {
		return false
	}
	last := sp.lastDBMaintTime()
	if !last.IsZero() && now.Sub(last) < dbMaintMinInterval {
		return false
	}
	return sp.startDBMaintenanceAsync("nightly", now, defaultDBMaintenanceOpts())
}

// maybeRunScheduledDBMaintenance triggers asynchronous low-peak (02:00-05:00
// local time) idle maintenance for hubs where nightly Dream is disabled or
// skipped without blocking Super.Run.
func (sp *Super) maybeRunScheduledDBMaintenance(now time.Time) bool {
	if sp == nil || sp.db == nil || !isDBLowPeakHour(now) {
		return false
	}
	sp.mu.Lock()
	idle := !sp.dirty && !sp.routerLaunching && sp.handover == nil && sp.dream == nil && sp.searchBackfillIdle()
	sp.mu.Unlock()
	if !idle {
		return false
	}
	last := sp.lastDBMaintTime()
	if !last.IsZero() && now.Sub(last) < dbMaintMinInterval {
		return false
	}
	return sp.startDBMaintenanceAsync("low-peak", now, defaultDBMaintenanceOpts())
}

func formatDBHealthSummary(h DBHealthStats) string {
	var parts []string
	parts = append(parts, fmt.Sprintf("db=%dB wal=%dB pages=%d free=%d frag=%.1f%% auto_vacuum=%d journal_limit=%d",
		h.DBBytes, h.WALBytes, h.PageCount, h.FreelistCount, h.FragPct, h.AutoVacuum, h.JournalSizeLimit))
	if h.WALBlockedStreak > 0 {
		parts = append(parts, fmt.Sprintf("wal_blocked_streak=%d", h.WALBlockedStreak))
	}
	if len(h.RowCounts) > 0 {
		var tbls []string
		for _, k := range dbHealthTables {
			if v, ok := h.RowCounts[k]; ok {
				tbls = append(tbls, fmt.Sprintf("%s=%d", k, v))
			}
		}
		if len(tbls) > 0 {
			parts = append(parts, "rows("+strings.Join(tbls, " ")+")")
		}
	}
	return strings.Join(parts, " ")
}

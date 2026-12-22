package calico

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const kvHubBinding = "hub_binding"

// hubDBBinding fingerprints the canonical CALICO_HOME directory and local
// HERDR_SOCKET_PATH that own a herd.db database. Comparing this binding on
// startup prevents an isolated/temporary Hub booted against a copied database
// from recovering, relaunching, or interfering with historical production
// workers, timers, or triggers.
type hubDBBinding struct {
	CalicoHome  string    `json:"calico_home,omitempty"`
	HerdrSocket string    `json:"herdr_socket,omitempty"`
	UpdatedAt   time.Time `json:"updated_at,omitempty"`
}

type hubBindingDecision struct {
	Blocked         bool
	Adopted         bool
	LegacySuspected bool
	Reason          string
	Saved           hubDBBinding
	Current         hubDBBinding
}

// canonicalBindingPath resolves raw to an absolute, cleaned path with symlinks
// resolved on the deepest existing ancestor (so paths whose leaf does not exist
// yet, such as a not-yet-created herdr.sock under /var/folders -> /private/var/folders
// on macOS or symlinked home directories on Linux, canonicalize deterministically).
func canonicalBindingPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	abs, err := filepath.Abs(s)
	if err != nil {
		abs = filepath.Clean(s)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	// Walk upward until an existing ancestor can be symlink-resolved, then
	// re-join the non-existent suffix segments.
	var tail []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs)
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil && resolved != "" {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}

func sameBindingPath(a, b string) bool {
	ca := canonicalBindingPath(a)
	cb := canonicalBindingPath(b)
	return ca != "" && ca == cb
}

func loadHubDBBinding(db *sql.DB) (hubDBBinding, bool, error) {
	if db == nil {
		return hubDBBinding{}, false, nil
	}
	var raw string
	err := db.QueryRow(`SELECT v FROM kv WHERE k = ?`, kvHubBinding).Scan(&raw)
	if err == sql.ErrNoRows {
		return hubDBBinding{}, false, nil
	}
	if err != nil {
		return hubDBBinding{}, false, err
	}
	var b hubDBBinding
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return hubDBBinding{}, false, nil
	}
	if strings.TrimSpace(b.CalicoHome) == "" && strings.TrimSpace(b.HerdrSocket) == "" {
		return hubDBBinding{}, false, nil
	}
	return b, true, nil
}

func saveHubDBBinding(db *sql.DB, b hubDBBinding) error {
	if db == nil {
		return nil
	}
	if b.UpdatedAt.IsZero() {
		b.UpdatedAt = time.Now().UTC()
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	_, err = db.Exec(upsertKVSQL, kvHubBinding, string(raw))
	return err
}

func hasMatchingHotRestartCheckpoint(db *sql.DB) bool {
	if db == nil {
		return false
	}
	var raw string
	if db.QueryRow(`SELECT v FROM kv WHERE k = ?`, kvHubRestartCheckpoint).Scan(&raw) != nil {
		return false
	}
	var cp struct {
		PID     int    `json:"pid"`
		Version string `json:"version"`
	}
	if json.Unmarshal([]byte(raw), &cp) != nil {
		return false
	}
	return cp.PID == os.Getpid() && cp.Version == version
}

func hasPreexistingDBSessionState(db *sql.DB, st *State) (hasActiveWorkers bool, activeCount int, hasSessionKV bool) {
	if st != nil {
		for _, w := range st.Workers {
			if w != nil && !w.Ended && !w.Stopped {
				activeCount++
			}
		}
		hasActiveWorkers = activeCount > 0
		if st.routerKV != nil {
			if strings.TrimSpace(st.routerKV[routerCanonicalKVKey]) != "" ||
				strings.TrimSpace(st.routerKV[kvRouterActiveTurnKey]) != "" {
				hasSessionKV = true
			}
		}
	}
	if db != nil && !hasSessionKV {
		for _, k := range []string{"agent_names", activeDreamKVKey, activeHandoverKVKey} {
			var v string
			if db.QueryRow(`SELECT v FROM kv WHERE k = ?`, k).Scan(&v) == nil {
				t := strings.TrimSpace(v)
				if t != "" && t != "{}" && t != "null" {
					hasSessionKV = true
					break
				}
			}
		}
	}
	return hasActiveWorkers, activeCount, hasSessionKV
}

// evaluateHubDBBinding verifies whether db is bound to (dir, socket).
//   - On a fresh DB or matching binding, it records/updates kv["hub_binding"]
//     and allows normal worker recovery.
//   - On a canonical CALICO_HOME or HERDR_SOCKET_PATH mismatch (or a legacy
//     un-fingerprinted DB with pre-existing session state opened in an
//     isolated/temporary environment), it refuses automatic worker recovery
//     unless adopt is true (--adopt or CALICO_ADOPT_DB=1), leaving the stored
//     binding untouched for diagnostics and safe later adoption.
func evaluateHubDBBinding(db *sql.DB, dir, socket string, isolated, adopt bool, st *State) (hubBindingDecision, error) {
	cur := hubDBBinding{
		CalicoHome:  canonicalBindingPath(dir),
		HerdrSocket: canonicalBindingPath(socket),
	}
	dec := hubBindingDecision{Current: cur}
	if db == nil {
		return dec, nil
	}

	saved, exists, err := loadHubDBBinding(db)
	if err != nil {
		return dec, err
	}
	if exists {
		savedCanon := hubDBBinding{
			CalicoHome:  canonicalBindingPath(saved.CalicoHome),
			HerdrSocket: canonicalBindingPath(saved.HerdrSocket),
			UpdatedAt:   saved.UpdatedAt,
		}
		dec.Saved = savedCanon
		homeMismatch := savedCanon.CalicoHome != "" && cur.CalicoHome != "" && savedCanon.CalicoHome != cur.CalicoHome
		sockMismatch := savedCanon.HerdrSocket != "" && cur.HerdrSocket != "" && savedCanon.HerdrSocket != cur.HerdrSocket
		if homeMismatch || sockMismatch {
			if adopt {
				dec.Adopted = true
				dec.Reason = fmt.Sprintf(
					"adopted db binding from (calico_home=%q, herdr_socket=%q) to (calico_home=%q, herdr_socket=%q)",
					savedCanon.CalicoHome, savedCanon.HerdrSocket, cur.CalicoHome, cur.HerdrSocket,
				)
				next := cur
				if next.CalicoHome == "" {
					next.CalicoHome = savedCanon.CalicoHome
				}
				if next.HerdrSocket == "" {
					next.HerdrSocket = savedCanon.HerdrSocket
				}
				next.UpdatedAt = time.Now().UTC()
				if err := saveHubDBBinding(db, next); err != nil {
					return dec, err
				}
				dec.Current = next
				return dec, nil
			}
			dec.Blocked = true
			dec.Reason = fmt.Sprintf(
				"herd.db is bound to (calico_home=%q, herdr_socket=%q), current is (calico_home=%q, herdr_socket=%q)",
				savedCanon.CalicoHome, savedCanon.HerdrSocket, cur.CalicoHome, cur.HerdrSocket,
			)
			return dec, nil
		}
		// Same binding; backfill empty socket/home once without disturbing existing fields.
		needSave := false
		next := savedCanon
		if next.CalicoHome == "" && cur.CalicoHome != "" {
			next.CalicoHome = cur.CalicoHome
			needSave = true
		}
		if next.HerdrSocket == "" && cur.HerdrSocket != "" {
			next.HerdrSocket = cur.HerdrSocket
			needSave = true
		}
		if needSave {
			next.UpdatedAt = time.Now().UTC()
			if err := saveHubDBBinding(db, next); err != nil {
				return dec, err
			}
		}
		dec.Current = next
		return dec, nil
	}

	// No hub_binding recorded yet (fresh DB or legacy DB created before this guard).
	// Protect against copying an older un-fingerprinted production DB straight
	// into an isolated/temporary directory before production has been upgraded.
	// An active in-place hot-restart checkpoint stamped with our own PID/version
	// proves this is a live same-process cutover rather than a copied DB.
	hasActiveWorkers, activeCount, hasSessionKV := hasPreexistingDBSessionState(db, st)
	inIsolatedEnv := isolated || isTempLikePath(cur.CalicoHome) || isTempLikePath(cur.HerdrSocket)
	if !adopt && inIsolatedEnv && cur.HerdrSocket != "" && (hasActiveWorkers || hasSessionKV) && !hasMatchingHotRestartCheckpoint(db) {
		dec.Blocked = true
		dec.LegacySuspected = true
		dec.Reason = fmt.Sprintf(
			"legacy herd.db without binding fingerprint contains pre-existing session state (active_workers=%d) under isolated/temporary path (calico_home=%q, herdr_socket=%q)",
			activeCount, cur.CalicoHome, cur.HerdrSocket,
		)
		return dec, nil
	}

	next := cur
	next.UpdatedAt = time.Now().UTC()
	if next.CalicoHome != "" || next.HerdrSocket != "" {
		if err := saveHubDBBinding(db, next); err != nil {
			return dec, err
		}
	}
	dec.Current = next
	if adopt && (hasActiveWorkers || hasSessionKV) {
		dec.Adopted = true
		dec.Reason = fmt.Sprintf(
			"adopted legacy herd.db to (calico_home=%q, herdr_socket=%q)",
			next.CalicoHome, next.HerdrSocket,
		)
	}
	return dec, nil
}

// WorkerRecoveryBlocked reports whether Startup DB-binding verification tripped
// the circuit breaker to prevent recovering or relaunching historical workers.
func (sp *Super) WorkerRecoveryBlocked() bool {
	if sp == nil {
		return false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.workerRecoveryBlocked
}

// WorkerRecoveryBlockReason returns the diagnostic explanation recorded when
// WorkerRecoveryBlocked is true.
func (sp *Super) WorkerRecoveryBlockReason() string {
	if sp == nil {
		return ""
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.workerRecoveryBlockReason
}

// isQuarantinedWorkerLocked reports whether w is an exact historical *Worker
// loaded from a binding-mismatched DB whose automatic recovery/relaunch is
// blocked. Caller holds sp.mu.
func (sp *Super) isQuarantinedWorkerLocked(w *Worker) bool {
	if sp == nil || w == nil || !sp.workerRecoveryBlocked || len(sp.quarantinedWorkers) == 0 {
		return false
	}
	return sp.quarantinedWorkers[w.Name] == w
}

func (sp *Super) clearQuarantinedWorkerLocked(name string) {
	if sp == nil || name == "" || sp.quarantinedWorkers == nil {
		return
	}
	delete(sp.quarantinedWorkers, name)
}

func (sp *Super) isQuarantinedTriggerLocked(t *Trigger) bool {
	if sp == nil || t == nil || !sp.workerRecoveryBlocked || len(sp.quarantinedTriggers) == 0 {
		return false
	}
	return sp.quarantinedTriggers[t.ID]
}

func (sp *Super) applyHubBindingDecision(dec hubBindingDecision) {
	if sp == nil {
		return
	}
	sp.hubBinding = dec.Current
	if dec.Adopted {
		log.Printf("hub db binding: %s", dec.Reason)
		return
	}
	if !dec.Blocked {
		return
	}
	sp.workerRecoveryBlocked = true
	sp.workerRecoveryBlockReason = dec.Reason
	sp.quarantinedWorkers = make(map[string]*Worker, len(sp.st.Workers))
	activeWorkers := 0
	for name, w := range sp.st.Workers {
		if w == nil {
			continue
		}
		sp.quarantinedWorkers[name] = w
		if !w.Ended && !w.Stopped {
			activeWorkers++
		}
	}
	sp.quarantinedTriggers = map[string]bool{}
	queuedTriggers := 0
	for _, tr := range sp.st.Triggers {
		if tr != nil && tr.Status == "queued" && tr.ID != "" {
			sp.quarantinedTriggers[tr.ID] = true
			queuedTriggers++
		}
	}
	log.Printf(
		"WARNING: hub db binding guard tripped (%s): refusing automatic recovery/relaunch of %d historical worker(s) (%d active) and suppressing %d historical queued trigger(s) and timers. Pass --adopt or set %s=1 to adopt this database for the new location.",
		dec.Reason, len(sp.quarantinedWorkers), activeWorkers, queuedTriggers, calicoAdoptDBEnv,
	)
}

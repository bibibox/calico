package calico

import (
	"fmt"
	"time"
)

// workerRef identifies a worker and its pane binding without retaining a
// pointer to shared state. All references are captured under Super.mu.
type workerRef struct {
	name, paneID, workspaceID, session, machine string
	createdAt                                   time.Time
	generation, stopEpoch                       uint64
}

func (sp *Super) workerRefLocked(w *Worker) workerRef {
	if w == nil {
		return workerRef{}
	}
	if w.generation == 0 {
		sp.workerGeneration++
		w.generation = sp.workerGeneration
	}
	return workerRef{
		name: w.Name, paneID: w.PaneID, workspaceID: w.WorkspaceID,
		session: w.Session, machine: w.Machine, createdAt: w.CreatedAt, generation: w.generation, stopEpoch: w.stopEpoch,
	}
}

// workerRunLocked is the run's worker_run: its generation, stop attempts and
// last binding, so a same-name run, a stop or a rebind (to the same pane too)
// gives another.
func (sp *Super) workerRunLocked(w *Worker) string {
	ref := sp.workerRefLocked(w)
	return fmt.Sprintf("%d.%d.%d", ref.generation, ref.stopEpoch, w.bindingAt.UnixMicro())
}

// workerForBindingLocked omits the stop epoch for retry RPCs submitted before
// a stop that subsequently rolled back. Their own retry generation still
// fences cancellation and replacement.
func (sp *Super) workerForBindingLocked(ref workerRef) *Worker {
	w := sp.workerForGenerationLocked(ref)
	if w == nil || w.PaneID != ref.paneID || w.WorkspaceID != ref.workspaceID ||
		w.Session != ref.session || w.Machine != ref.machine {
		return nil
	}
	return w
}

func (sp *Super) workerForGenerationLocked(ref workerRef) *Worker {
	if sp.st == nil {
		return nil
	}
	w := sp.st.Workers[ref.name]
	if w == nil || ref.generation == 0 || w.generation != ref.generation || !w.CreatedAt.Equal(ref.createdAt) {
		return nil
	}
	return w
}

func (sp *Super) workerForRefLocked(ref workerRef) *Worker {
	w := sp.workerForBindingLocked(ref)
	if w == nil || w.stopEpoch != ref.stopEpoch {
		return nil
	}
	return w
}

func (sp *Super) workerRefCurrent(ref workerRef) bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.workerForRefLocked(ref) != nil
}

func (sp *Super) activeWorkerRefCurrent(ref workerRef) bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.activeWorkerForRefLocked(ref) != nil
}

func (sp *Super) activeWorkerForRefLocked(ref workerRef) *Worker {
	w := sp.workerForRefLocked(ref)
	if w == nil || w.Stopped || w.Ended || w.Hibernating {
		return nil
	}
	return w
}

// Spawn owns the initial pane and session assignment. Each subsequent probe
// uses a fresh binding after the launch callback has recorded those IDs.
func (sp *Super) spawningWorkerLocked(ref workerRef) *Worker {
	w := sp.workerForGenerationLocked(ref)
	if w == nil || w.Ended || w.Stopped {
		return nil
	}
	return w
}

// A turn-level observation also expires when the status or turn changes on the
// same pane. Stop advances stopEpoch even if its workspace close rolls back.
type workerObservation struct {
	workerRef
	status string
	turnAt time.Time
}

func (sp *Super) observeWorkerLocked(w *Worker) workerObservation {
	return workerObservation{sp.workerRefLocked(w), w.Status, sp.workerTurnAt[w.Name]}
}

func (sp *Super) observedWorkerLocked(obs workerObservation) *Worker {
	w := sp.activeWorkerForRefLocked(obs.workerRef)
	if w == nil || w.Status != obs.status || !sp.workerTurnAt[w.Name].Equal(obs.turnAt) {
		return nil
	}
	return w
}

func (sp *Super) workerObservationCurrent(obs workerObservation) bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.observedWorkerLocked(obs) != nil
}

func (sp *Super) rememberActiveWorkerPane(ref workerRef) {
	sp.mu.Lock()
	current := sp.activeWorkerForRefLocked(ref) != nil
	sp.mu.Unlock()
	if current {
		sp.s.herdr.Remember(ref.paneID, ref.name)
	}
}

func (sp *Super) forgetWorkerPaneName(ref workerRef) {
	if sp.workerRefCurrent(ref) {
		sp.s.herdr.forgetWorkerName(ref.name, ref.paneID)
	}
}

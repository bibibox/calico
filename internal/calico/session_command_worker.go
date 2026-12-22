package calico

import "net/http"

// Worker runs in POST /api/session/{action}: a command names a run by its ID
// and worker_run (workerRunLocked), never by the worker's name.

// checkCommandWorker checks a pane command against the live worker run its
// pane is bound to, as the page's liveWorkerOf finds it: such a pane takes
// one naming that run, and no close (a worker closes by stop); any other
// pane takes one naming no run. current redoes the check, under Super.mu, for
// the caller to run again right before it acts.
func (s *Server) checkCommandWorker(t commandTarget, action string) (current func() bool, ok bool) {
	current = func() bool {
		if s.sup != nil && t.PaneID != "" {
			sp := s.sup
			sp.mu.Lock()
			defer sp.mu.Unlock()
			if w := sp.paneWorkerLocked(t.PaneID); w != nil {
				return action != "close" && !w.Hibernating && w.ID == t.WorkerID && sp.workerRunLocked(w) == t.WorkerRun
			}
		}
		return t.WorkerID == "" && t.WorkerRun == ""
	}
	if !current() {
		return nil, false
	}
	return current, true
}

// paneWorkerLocked is the run bound to pane that has not ended, the newest if
// more claim it; nil for none.
func (sp *Super) paneWorkerLocked(pane string) *Worker {
	var found *Worker
	for _, w := range sp.st.Workers {
		if w != nil && !w.Ended && w.PaneID == pane && (found == nil || preferWorkerPane(w, found.Name, found.CreatedAt, true)) {
			found = w
		}
	}
	return found
}

// stopCommand stops the run the target names, one with no pane yet too. Its
// ID finds it; its worker_run, machine, pane and workspace are checked under
// Super.mu as the stop takes hold (stopWorkerGuarded), so a stale page never
// stops a newer run, a rebound one, or one a stop already took.
func (s *Server) stopCommand(w http.ResponseWriter, r *http.Request, t commandTarget) {
	matched := false
	var code int
	var res map[string]any
	if s.sup != nil {
		code, res = s.stopWorkerGuarded(r.Context(), t.WorkerID, false, func(wk *Worker) bool {
			matched = wk.ID == t.WorkerID && s.sup.workerRunLocked(wk) == t.WorkerRun && wk.Machine == t.Machine &&
				wk.PaneID == t.PaneID && wk.WorkspaceID == t.WorkspaceID
			return matched
		})
	}
	if !matched {
		rejectCommand(w)
		return
	}
	writeJSON(w, code, res)
}

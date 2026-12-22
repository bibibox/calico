package calico

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A worker ID names one run: once a newer run takes the name, the old ID
// opens only its own archive, resumes only its own conversation, and neither
// commands nor timers set for it reach the new run.
func TestWorkerIDsNameOneRun(t *testing.T) {
	resetHistoryForTest(t)
	hub := newTestAPIHub(t, "worker-ids")
	h, sp, owner := hub.srv.Routes(), hub.sup, "Bearer "+hub.token
	sp.mu.Lock()
	old := &Worker{Name: "fix", Kind: "claude", Thread: mainThread, Session: "sess-old", Status: workerStatusIdle, CreatedAt: time.Now()}
	sp.installWorkerGenerationLocked(old)
	oldID := workerShortID(old.ID)
	sp.mu.Unlock()

	// While it runs, the ID reaches it and a timer is set for this run only.
	if r := doJSONReq(t, h, http.MethodGet, "/api/super/show/"+oldID, nil, owner); r.Code != http.StatusOK ||
		!strings.HasPrefix(r.Body.String(), "worker "+oldID+" fix (claude)") {
		t.Fatalf("show by ID: HTTP %d %s", r.Code, r.Body)
	}
	if r := doJSONReq(t, h, http.MethodPost, "/api/super/timers", map[string]any{"spec": "in 1m", "text": "check", "target": oldID}, owner); r.Code != http.StatusOK {
		t.Fatalf("timer --to ID: HTTP %d %s", r.Code, r.Body)
	}

	sp.mu.Lock()
	old.markEnded(time.Now())
	cur := &Worker{Name: "fix", Kind: "claude", Thread: mainThread, Session: "sess-new", Status: workerStatusIdle, CreatedAt: time.Now()}
	sp.installWorkerGenerationLocked(cur)
	curID := workerShortID(cur.ID)
	sp.fireDueTimersLocked(time.Now().Add(2 * time.Minute))
	plan := &tickPlan{}
	sp.routeQueuedTriggersLocked(plan)
	sp.mu.Unlock()
	if len(plan.deliveries["fix"]) != 0 {
		t.Fatalf("a timer for the old run must not reach the new one: %+v", plan.deliveries["fix"])
	}
	for path, body := range map[string]map[string]any{
		"/api/super/send":   {"to": oldID, "text": "go"},
		"/api/super/stop":   {"worker": oldID},
		"/api/super/answer": {"worker": oldID, "choice": "1"},
	} {
		if r := doJSONReq(t, h, http.MethodPost, path, body, owner); r.Code != http.StatusNotFound {
			t.Fatalf("%s with the old ID must not act on the new run: HTTP %d %s", path, r.Code, r.Body)
		}
	}

	ref := func(id string) map[string]string {
		r := doJSONReq(t, h, http.MethodGet, "/api/super/ref/"+id, nil, owner)
		out := map[string]string{}
		json.Unmarshal(r.Body.Bytes(), &out)
		return out
	}
	if got := ref(oldID); got["worker"] != "" {
		t.Fatalf("an old run with no archive must not open anything: %v", got)
	}
	hub.srv.remember(&Ended{Kind: "claude", Name: "fix", Session: "sess-old", Ended: time.Now()})
	arch := hub.srv.findEndedForWorker(&Worker{Kind: "claude", Session: "sess-old"})
	if got := ref(oldID); got["worker"] != "fix" || got["hist"] != arch.ID {
		t.Fatalf("old ID opens its own archive: %v", got)
	}
	if got := ref(curID); got["worker"] != "fix" || got["hist"] != "" {
		t.Fatalf("current ID opens the current run: %v", got)
	}

	if w, err := sp.resumeFrom(oldID); err != nil || w.Session != "sess-old" {
		t.Fatalf("resume by old ID continues its own conversation: %+v %v", w, err)
	}
	sp.mu.Lock()
	cur.Session = "sess-old" // the new run carries on the old conversation
	sp.mu.Unlock()
	if _, err := sp.resumeFrom(oldID); err == nil || !strings.Contains(err.Error(), "running as "+curID) {
		t.Fatalf("resume by old ID while its conversation runs on: %v", err)
	}

	prompt := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{{ID: "t9", Thread: mainThread, Source: "worker", From: "fix", Meta: workerTriggerMeta(cur, workerTriggerReport, "")}})
	if !strings.Contains(prompt, "#t9 · chat:main · worker · from fix · "+curID+" · ") {
		t.Fatalf("worker events carry the run ID:\n%s", prompt)
	}
}

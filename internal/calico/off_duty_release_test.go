package calico

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// An own personal session off duty for good goes to history and its workspace
// closes; reopening it from there is Calico's again. Its undo window, a shared
// workspace, a send under way, a busy screen or a failed close keep it; a
// message voids that time off, so only the next one goes, a list from before
// the close takes nothing back however late it comes (a later run's does), and
// a send meanwhile is refused.
func TestOffDutySessionGoesToHistory(t *testing.T) {
	prevList, prevLoaded := history.list, history.loaded
	history.list, history.loaded = nil, true
	t.Cleanup(func() { history.list, history.loaded = prevList, prevLoaded })

	const pane, ws, sess = "w1:p1", "w1", "0b6f3c2e-1111-4222-8333-444455556666"
	kind := "claude"
	var mu sync.Mutex
	screen, closeErr, closed, closeCalls := "❯ ", (*HerdrError)(nil), []string(nil), 0
	panes := []Pane{{ID: pane, WorkspaceID: ws, Agent: &kind, AgentStatus: workerStatusIdle}}
	sp, _ := newFakeHerdrSuper(t, func(method string, p map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "pane.read":
			if len(closed) > 0 { // its workspace is gone
				return nil, &HerdrError{Code: "not_found"}, false
			}
			return map[string]any{"read": map[string]any{"text": screen}}, nil, false
		case "pane.list":
			return map[string]any{"panes": panes}, nil, false
		case "workspace.close":
			closeCalls++
			if closeErr != nil {
				return nil, closeErr, false
			}
			closed = append(closed, p["workspace_id"].(string))
			return map[string]any{}, nil, false
		}
		return nil, &HerdrError{Code: "not_found"}, false
	})
	s := sp.s
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(s.home, ".claude"))
	tr := filepath.Join(s.home, ".claude", "projects", "-proj", sess+".jsonl")
	if err := os.MkdirAll(filepath.Dir(tr), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tr, []byte(`{"type":"user","sessionId":"`+sess+`","message":{"role":"user","content":"hi"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t0 := time.Now()
	now := t0
	sp.nowFn = func() time.Time { return now }
	s.herdr.SetBorn(pane, true)
	born := s.herdr.BornAt(pane)
	s.seen.observeDuty(pane, workerStatusIdle, false, t0)
	early := t0.Add(time.Minute)
	if !s.seen.clockOut(pane, t0, early) {
		t.Fatal("clock out early")
	}
	a := AgentView{PaneID: pane, WorkspaceID: ws, Kind: kind, Status: workerStatusIdle, Duty: "off", Session: sess, Cwd: "/proj", CreatedAt: &born, Updated: &t0}
	st := PaneState{OK: true, Agents: []AgentView{a}}
	e := Ended{Kind: kind, Cwd: "/proj", Title: "fix the bug", Model: "opus", Effort: "high", CalicoBorn: true, Session: sess}
	picked := func(st PaneState) bool {
		_, ok := s.offDutyRelease(st, map[string]*endingSeen{pane: {}}, map[string]time.Time{}, time.Now())
		return ok
	}
	release := func(why string, want bool) {
		t.Helper()
		if got := s.releaseOffDuty(t.Context(), a, e); got != want {
			t.Fatalf("%s: released = %v, want %v", why, got, want)
		}
	}
	archived := func() *Ended {
		for _, h := range s.endedSessions() {
			if h.Session == sess {
				return h
			}
		}
		return nil
	}

	now = early.Add(undoClockOutFor - time.Second)
	if picked(st) {
		t.Fatal("picked within the clock-out's undo window")
	}
	now = early.Add(undoClockOutFor)
	if !picked(st) {
		t.Fatal("not picked once off duty for good")
	}
	shared := st
	shared.Shells = []AgentView{{PaneID: "w1:p2", WorkspaceID: ws}}
	if picked(shared) {
		t.Fatal("picked while sharing its workspace")
	}

	set := func(f func()) { mu.Lock(); f(); mu.Unlock() }
	sending, _ := s.holdPane(pane, false)
	release("a send under way", false)
	sending()
	set(func() { screen = "✻ Working… (3s · esc to interrupt)" })
	release("a busy screen", false)
	set(func() { screen = "❯ " })
	s.seen.noteSent(pane, time.Now())
	release("messaged a moment ago", false)

	// It settles again and clocks out once more: only this time off goes.
	t1 := t0.Add(10 * time.Minute)
	s.seen.observeDuty(pane, workerStatusIdle, false, t1)
	early = t1.Add(time.Minute)
	if !s.seen.clockOut(pane, t1, early) {
		t.Fatal("clock out early again")
	}
	now = early.Add(undoClockOutFor)
	release("the time off a message voided", false)
	a.Updated = &t1
	set(func() { closeErr = &HerdrError{Code: "internal", Message: "boom"} })
	release("a failed close", false)
	mu.Lock()
	n, calls := len(closed), closeCalls
	mu.Unlock()
	if archived() != nil || n != 0 || calls != 1 {
		t.Fatalf("a failed close kept history %+v, closed %d, close calls %d", archived(), n, calls)
	}

	a.Perm = "auto"
	set(func() { closeErr, screen = nil, modeScreen("  ⏸ plan mode on") })
	release("off duty for good", true)
	// A list taken before the close, handed over after it, neither takes its
	// entry back nor closes anything more (checked below).
	st.Agents = []AgentView{a}
	if s.observeEndings(t.Context(), st, map[string]*endingSeen{}, map[string]time.Time{}); archived() == nil {
		t.Fatal("a list from before the close forgot its history entry")
	}
	// Past the shared just-closed window, the loop that closed it still holds
	// such a list off: in that time off, or with none as when a list since
	// dropped its birth.
	sp.mu.Lock()
	sp.gc.recentCloseTTL = -1
	sp.mu.Unlock()
	mark := map[string]*endingSeen{pane: {Ended: e, closed: t1}}
	late := a
	late.Duty, late.Updated = "", nil
	for _, v := range []AgentView{a, late} {
		st.Agents = []AgentView{v}
		if s.observeEndings(t.Context(), st, mark, map[string]time.Time{}); archived() == nil || mark[pane] == nil || mark[pane].closed.IsZero() {
			t.Fatalf("a late list (time off %v) forgot its history entry or the mark: %+v", v.Updated, mark[pane])
		}
	}
	mu.Lock()
	defer mu.Unlock()
	h := archived()
	if !slices.Equal(closed, []string{ws}) || closeCalls != 2 || h == nil || h.Reason != "off_duty" || !h.CalicoBorn || !h.Ended.Equal(t1) ||
		h.Title != "fix the bug" || h.Model != "opus" || h.Effort != "high" || h.Perm == nil || *h.Perm != "plan" {
		t.Fatalf("closed %v, history %+v", closed, h)
	}
	if !s.continuesCalicoBorn(resumeArgs(kind, sess)) {
		t.Fatal("reopening it would not be Calico's own")
	}

	// While it goes, a send is refused and keeps its text with the page.
	done, _ := s.holdPane(pane, true)
	req := httptest.NewRequest(http.MethodPost, "/api/agents/"+pane+"/prompt", strings.NewReader(`{"text":"hi"}`))
	req.SetPathValue("target", pane)
	rec := httptest.NewRecorder()
	s.promptAgent(rec, req)
	done()
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "pane_released") {
		t.Fatalf("send while releasing = %d %s", rec.Code, rec.Body)
	}

	// A later time off under the pane id is a run of its own, live again: the
	// mark holds nothing back.
	t2 := t1.Add(time.Hour)
	next := a
	next.Updated = &t2
	st.Agents = []AgentView{next}
	if s.observeEndings(t.Context(), st, mark, map[string]time.Time{}); archived() != nil || mark[pane] == nil || !mark[pane].closed.IsZero() {
		t.Fatalf("a later run kept the entry %+v or the mark %+v", archived(), mark[pane])
	}
}

// A web launch reopening a session starts it once: refused while another
// launch reopens it, and naming the pane that already runs it.
func TestResumeLaunchStartsSessionOnce(t *testing.T) {
	const sess = "0b6f3c2e-1111-4222-8333-777788889999"
	kind := "claude"
	sp, _ := newFakeHerdrSuper(t, func(method string, _ map[string]any) (any, *HerdrError, bool) {
		if method == "pane.list" {
			return map[string]any{"panes": []Pane{{ID: "w2:p1", WorkspaceID: "w2", Agent: &kind, AgentStatus: workerStatusIdle}}}, nil, false
		}
		return nil, &HerdrError{Code: "not_found"}, false
	})
	s := sp.s
	launch := func() (int, map[string]any) {
		body, _ := json.Marshal(map[string]any{"kind": kind, "cwd": s.home, "args": resumeArgs(kind, sess)})
		rec := httptest.NewRecorder()
		s.launchAgent(rec, httptest.NewRequest(http.MethodPost, "/api/agents", bytes.NewReader(body)))
		var res map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res
	}

	s.resuming.Store(kind+":"+sess, true)
	if code, res := launch(); code != 409 || res["code"] != "session_resuming" {
		t.Fatalf("while another launch reopens it = %d %v", code, res)
	}
	s.resuming.Delete(kind + ":" + sess)

	s.rememberPaneSession("w2:p1", kind, sess)
	if code, res := launch(); code != 409 || res["code"] != "session_live" || res["pane_id"] != "w2:p1" {
		t.Fatalf("while a pane runs it = %d %v", code, res)
	}
	if _, busy := s.resuming.Load(kind + ":" + sess); busy {
		t.Fatal("a refused launch left its mark")
	}
}

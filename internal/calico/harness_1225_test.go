package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHarness1225ClaudeAutoMemoryOffForRouterAndWorkers(t *testing.T) {
	env := func(ctx context.Context, machine, kind string) string {
		return claudeWorkspaceEnv(ctx, machine, kind, "wk-cl", nil)[claudeDisableAutoMemoryEnv]
	}
	own := withoutAutoMemory(context.Background())

	t.Run("native claude launch uses workspace.create env field", func(t *testing.T) {
		type capturedCall struct {
			createEnv map[string]string
			sentInput []string
			paneID    string
			wsID      string
		}
		runNative := func(ctx context.Context, ov *EngineLaunchOverride, setHostEnv bool) capturedCall {
			t.Helper()
			if setHostEnv {
				t.Setenv(claudeDisableAutoMemoryEnv, "0")
			} else {
				t.Setenv(claudeDisableAutoMemoryEnv, "")
				os.Unsetenv(claudeDisableAutoMemoryEnv)
			}
			tmp := t.TempDir()
			sock := filepath.Join(tmp, "herdr.sock")
			ln, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatalf("listen unix: %v", err)
			}
			defer ln.Close()

			var mu sync.Mutex
			var capCall capturedCall
			go func() {
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					go func(c net.Conn) {
						defer c.Close()
						dec := json.NewDecoder(c)
						enc := json.NewEncoder(c)
						for {
							var req struct {
								ID     string          `json:"id"`
								Method string          `json:"method"`
								Params json.RawMessage `json:"params"`
							}
							if err := dec.Decode(&req); err != nil {
								return
							}
							switch req.Method {
							case "workspace.create":
								var p struct {
									Env map[string]string `json:"env"`
								}
								_ = json.Unmarshal(req.Params, &p)
								mu.Lock()
								capCall.createEnv = p.Env
								mu.Unlock()
								_ = enc.Encode(map[string]any{
									"id": req.ID,
									"result": map[string]any{
										"workspace": map[string]any{"workspace_id": "ws-1"},
										"root_pane": map[string]any{"pane_id": "p-1"},
									},
								})
							case "pane.send_input":
								var p struct {
									Text string `json:"text"`
								}
								_ = json.Unmarshal(req.Params, &p)
								mu.Lock()
								capCall.sentInput = append(capCall.sentInput, p.Text)
								mu.Unlock()
								_ = enc.Encode(map[string]any{"id": req.ID, "result": map[string]any{}})
							case "agent.start":
								_ = enc.Encode(map[string]any{"id": req.ID, "result": map[string]any{"ok": true}})
							default:
								_ = enc.Encode(map[string]any{"id": req.ID, "result": map[string]any{}})
							}
						}
					}(conn)
				}
			}()

			h := newHerdr(sock, "hub", tmp)
			srv := &Server{home: tmp, herdr: h}
			var paneID, wsID string
			if ov != nil { // nothing reports the agent ready here: what the shell was given is enough
				octx, cancel := context.WithTimeout(ctx, time.Second)
				defer cancel()
				_, _, _ = srv.startCustomCommandAgentWithPrompt(octx, "", "claude", *ov, "wk-cl", tmp, "wk-cl", nil, "")
			} else {
				paneID, wsID, _, err = srv.startAgentWithAnchor(ctx, "", "claude", "wk-cl", tmp, "wk-cl", nil, "", startAgentAnchor{})
			}
			if err != nil {
				t.Fatalf("start claude (setHostEnv=%v): %v", setHostEnv, err)
			}
			mu.Lock()
			defer mu.Unlock()
			capCall.paneID = paneID
			capCall.wsID = wsID
			return capCall
		}

		// Local without host env -> workspace.create receives env=1, no pane.send_input export.
		localDefault := runNative(own, nil, false)
		if localDefault.paneID != "p-1" || localDefault.wsID != "ws-1" {
			t.Fatalf("expected mock workspace.create to bind ws-1/p-1, got ws=%q pane=%q", localDefault.wsID, localDefault.paneID)
		}
		if localDefault.createEnv[claudeDisableAutoMemoryEnv] != "1" {
			t.Fatalf("expected workspace.create env %s=1, got %v", claudeDisableAutoMemoryEnv, localDefault.createEnv)
		}
		if len(localDefault.sentInput) != 0 {
			t.Fatalf("expected no pane.send_input shell export, got %v", localDefault.sentInput)
		}

		// Local with explicit host env=0 -> that value goes along, herdr's shells may not have it.
		localExplicit := runNative(own, nil, true)
		if localExplicit.createEnv[claudeDisableAutoMemoryEnv] != "0" {
			t.Fatalf("local launch must not override explicit host env, got %v", localExplicit.createEnv)
		}

		// A session a person opens keeps Claude Code's memory.
		if personal := runNative(context.Background(), nil, false); personal.createEnv[claudeDisableAutoMemoryEnv] != "" {
			t.Fatalf("a personal session must keep auto-memory, got %v", personal.createEnv)
		}

		// An engine override's shell gets it too; a wrapper that is not Claude Code does not.
		if got := runNative(own, &EngineLaunchOverride{Command: "my-claude"}, false); got.createEnv[claudeDisableAutoMemoryEnv] != "1" {
			t.Fatalf("override launch must default auto-memory off, got %v", got.createEnv)
		}
		if got := runNative(own, &EngineLaunchOverride{Command: "my-cli", DetectAs: "none"}, false); got.createEnv[claudeDisableAutoMemoryEnv] != "" {
			t.Fatalf("detect_as=none must not get claude env, got %v", got.createEnv)
		}

		// Remote machine even when Hub has host env=0 -> still injects env=1 via workspace.create.
		t.Setenv(claudeDisableAutoMemoryEnv, "0")
		if got := env(own, "box", "claude"); got != "1" {
			t.Fatalf("remote launch must not read Hub host env, expected env=1, got %q", got)
		}
		if got := env(own, "box", "codex"); got != "" {
			t.Fatalf("non-claude remote launch must not inject env, got %q", got)
		}
		if got := env(context.Background(), "box", "claude"); got != "" {
			t.Fatalf("a personal session on another machine must keep auto-memory, got %q", got)
		}
	})
}

func TestHarness1225ShowFoldAndListFilters(t *testing.T) {
	t.Run("show CLI parses --full and defaults to fold=1", func(t *testing.T) {
		cases := []struct {
			args []string
			want string
		}{
			{[]string{"wk-1"}, "/api/super/show/wk-1?fold=1"},
			{[]string{"--full", "wk-1"}, "/api/super/show/wk-1"},
			{[]string{"wk-1", "--full"}, "/api/super/show/wk-1"},
			{[]string{"--with-screen", "wk-1"}, "/api/super/show/wk-1?fold=1&with_screen=1"},
			{[]string{"--with-screen", "--full", "wk-1"}, "/api/super/show/wk-1?with_screen=1"},
			{[]string{"--screen", "wk-1"}, "/api/super/show/wk-1?screen=1"},
		}
		for _, tc := range cases {
			got, err := parseShowTargetsWithOutputs(tc.args, io.Discard, io.Discard)
			if err != nil {
				t.Fatalf("parseShowTargetsWithOutputs(%v) err=%v", tc.args, err)
			}
			if len(got) != 1 || got[0].Path != tc.want {
				t.Fatalf("parseShowTargetsWithOutputs(%v) = %+v, want %q", tc.args, got, tc.want)
			}
		}
	})

	t.Run("list CLI parses --active and --all", func(t *testing.T) {
		if p, err := parseListPath(nil, io.Discard, io.Discard); err != nil || p != "/api/super/list" {
			t.Fatalf("default list path = %q err=%v", p, err)
		}
		if p, err := parseListPath([]string{"--active"}, io.Discard, io.Discard); err != nil || p != "/api/super/list?active=1" {
			t.Fatalf("--active list path = %q err=%v", p, err)
		}
		if p, err := parseListPath([]string{"--all"}, io.Discard, io.Discard); err != nil || p != "/api/super/list?all=1" {
			t.Fatalf("--all list path = %q err=%v", p, err)
		}
		if _, err := parseListPath([]string{"--active", "--all"}, io.Discard, io.Discard); err == nil {
			t.Fatalf("expected error for mutually exclusive --active and --all")
		}
		var out bytes.Buffer
		if err := runListCLI([]string{"--active"}, func(method, path string, body any) ([]byte, error) {
			return []byte(method + " " + path), nil
		}, &out, io.Discard); err != nil {
			t.Fatalf("runListCLI: %v", err)
		}
		if out.String() != "GET /api/super/list?active=1" {
			t.Fatalf("runListCLI output = %q", out.String())
		}
	})

	t.Run("HTTP show fold/full and list filters", func(t *testing.T) {
		now := time.Now()
		longTask := "line 1 summary\nline 2 context\nline 3 details\nline 4 tail\n" + strings.Repeat("extra ", 60)
		shortTask := "short task line"
		sp := &Super{
			st: &State{
				Workers: map[string]*Worker{
					"wk-active": {Name: "wk-active", Kind: "codex", Status: "working", Thread: mainThread, Task: longTask, CreatedAt: now},
					"wk-short":  {Name: "wk-short", Kind: "claude", Status: "idle", Thread: mainThread, Task: shortTask, CreatedAt: now},
					"wk-stop":   {Name: "wk-stop", Kind: "codex", Status: "stopped", Stopped: true, Thread: mainThread, Task: "stopped", CreatedAt: now},
					"wk-hib":    {Name: "wk-hib", Kind: "codex", Status: "hibernating", Hibernating: true, Thread: mainThread, Task: "hibernating", CreatedAt: now},
					"wk-old":    {Name: "wk-old", Kind: "codex", Status: "ended", Ended: true, Thread: mainThread, Task: "old ended", CreatedAt: now.Add(-48 * time.Hour)},
				},
				Threads: map[string]*Thread{},
			},
			nowFn: func() time.Time { return now },
		}
		srv := &Server{sup: sp}

		doGET := func(handler http.HandlerFunc, target, id string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			if id != "" {
				req.SetPathValue("id", id)
			}
			rec := httptest.NewRecorder()
			handler(rec, req)
			return rec
		}

		// Plain HTTP show stays 100% lossless
		plain := doGET(srv.superShow, "/api/super/show/wk-active", "wk-active")
		if plain.Code != http.StatusOK || !strings.Contains(plain.Body.String(), longTask) {
			t.Fatalf("plain /api/super/show must stay lossless, got code=%d len=%d", plain.Code, plain.Body.Len())
		}
		// ?fold=1 folds verbose task with --full hint
		folded := doGET(srv.superShow, "/api/super/show/wk-active?fold=1", "wk-active")
		if folded.Code != http.StatusOK {
			t.Fatalf("folded show status=%d", folded.Code)
		}
		if strings.Contains(folded.Body.String(), "line 4 tail") {
			t.Fatalf("folded show should hide tail lines, got:\n%s", folded.Body.String())
		}
		if !strings.Contains(folded.Body.String(), "show --full wk-active") {
			t.Fatalf("folded show should include --full hint, got:\n%s", folded.Body.String())
		}
		// ?fold=1&full=1 overrides fold
		full := doGET(srv.superShow, "/api/super/show/wk-active?fold=1&full=1", "wk-active")
		if !strings.Contains(full.Body.String(), longTask) {
			t.Fatalf("full=1 show must restore full task, got:\n%s", full.Body.String())
		}
		// Short task is untouched even when fold=1
		shortFolded := doGET(srv.superShow, "/api/super/show/wk-short?fold=1", "wk-short")
		if !strings.Contains(shortFolded.Body.String(), shortTask) || strings.Contains(shortFolded.Body.String(), "task folded:") {
			t.Fatalf("short task must stay intact with fold=1, got:\n%s", shortFolded.Body.String())
		}

		// List default: hides ended >24h
		defList := doGET(srv.superList, "/api/super/list", "")
		if defList.Code != http.StatusOK {
			t.Fatalf("default list status=%d", defList.Code)
		}
		if !strings.Contains(defList.Body.String(), "wk-active") || !strings.Contains(defList.Body.String(), "wk-stop") || strings.Contains(defList.Body.String(), "wk-old") {
			t.Fatalf("default list mismatch:\n%s", defList.Body.String())
		}
		// List --active: hides ended/stopped/hibernating
		actList := doGET(srv.superList, "/api/super/list?active=1", "")
		if !strings.Contains(actList.Body.String(), "wk-active") || !strings.Contains(actList.Body.String(), "wk-short") {
			t.Fatalf("--active list missing active workers:\n%s", actList.Body.String())
		}
		for _, hidden := range []string{"wk-stop", "wk-hib", "wk-old"} {
			if strings.Contains(actList.Body.String(), hidden) {
				t.Fatalf("--active list must hide %s:\n%s", hidden, actList.Body.String())
			}
		}
		// List --all: includes ended >24h
		allList := doGET(srv.superList, "/api/super/list?all=1", "")
		for _, want := range []string{"wk-active", "wk-short", "wk-stop", "wk-hib", "wk-old"} {
			if !strings.Contains(allList.Body.String(), want) {
				t.Fatalf("--all list missing %s:\n%s", want, allList.Body.String())
			}
		}
		// Mutually exclusive returns 400
		badList := doGET(srv.superList, "/api/super/list?active=1&all=1", "")
		if badList.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for active=1&all=1, got %d", badList.Code)
		}
	})
}

func TestHarness1225QuotaZhAndSendStaleGuard(t *testing.T) {
	t.Run("workerHardQuotaZh matches quota-context usage and rejects non-quota limit prose", func(t *testing.T) {
		falsePositives := []string{
			"超过 128 核上限",
			"超过内存使用上限",
			"超过磁盘使用上限",
			"超过CPU使用上限",
			"任务并发已超过 64 上限",
			"超出上限已略去",
			"已达展开深度上限",
			"超过摘录截断窗口上限",
			"已达重试上限",
		}
		for _, line := range falsePositives {
			if hardQuotaLineMatches(line) || workerQuotaRe.MatchString(line) {
				t.Fatalf("false positive hard quota match on %q", line)
			}
		}

		truePositives := []string{
			"API Error: 429 已达到 模型套餐 用量上限",
			"用量已达上限",
			"用量上限已达到",
			"已超出用量上限",
			"已达到每日Token上限",
			"超出套餐调用上限",
			"已达到今日使用上限",
			"您已达到使用上限",
			"超出免费使用上限",
		}
		for _, line := range truePositives {
			if !hardQuotaLineMatches(line) {
				t.Fatalf("expected hard quota match on %q", line)
			}
		}
	})

	t.Run("calico send handoff suppresses stale report across queued and delivered ticks", func(t *testing.T) {
		t0 := time.Now().Add(-20 * time.Second)
		reportAt := t0.Add(15 * time.Second) // 5s ago
		now := reportAt.Add(5 * time.Second)
		w := &Worker{Name: "wk-send", Kind: "codex", Status: workerStatusIdle, PaneID: "p-1", Thread: mainThread, ReportAt: reportAt}
		sp := &Super{
			st: &State{
				Workers: map[string]*Worker{},
				Triggers: []*Trigger{
					{ID: "t1", Targets: []string{"wk-send"}, Status: "queued", Source: "router", Text: "follow-up", At: now.Add(-1 * time.Second)},
				},
			},
			nowFn: func() time.Time { return now },
		}
		sp.installWorkerGenerationLocked(w)
		sp.workerReportState = map[string]workerReportTrack{
			"wk-send": {reportAt: reportAt},
		}
		sp.workerPromptAt = map[string]time.Time{
			"wk-send": reportAt,
		}

		// 1) Fresh queued send suppresses both stale report settle and errorOnly.
		var plan tickPlan
		sp.reconcileWorkerStatusChangeLocked(w, liveAgent{Pane: "p-1", Status: workerStatusDone}, workerStatusIdle, now, &plan)
		if len(plan.fin) != 0 {
			t.Fatalf("fresh queued send must suppress stale status-change settle/errorOnly, got %+v", plan.fin)
		}
		sp.reconcileWorkerSteadyStateLocked(w, liveAgent{Pane: "p-1", Status: workerStatusDone}, now, &plan)
		if len(plan.fin) != 0 {
			t.Fatalf("fresh queued send must suppress stale steady-state settle/errorOnly, got %+v", plan.fin)
		}

		// 2) Stalled queued send (>15s) must NOT hide screen errors indefinitely.
		sp.st.Triggers[0].At = now.Add(-queuedSendErrorGrace - time.Second)
		w.Status = workerStatusIdle
		sp.reconcileWorkerStatusChangeLocked(w, liveAgent{Pane: "p-1", Status: workerStatusDone}, workerStatusIdle, now, &plan)
		if len(plan.fin) != 1 || !plan.fin[0].errorOnly {
			t.Fatalf("stalled queued send must resume errorOnly scan, got %+v", plan.fin)
		}

		// 3) After deliverToSnapshot marks trigger delivered and calls transitionWorkerPromptLocked:
		//    workerReportState retains stale Turn 1 reportAt with lifecycleWorked=true,
		//    but next tick (before agent enters working) MUST NOT fire full workerSettled
		//    or wipe the new turn's workerPendingAck / workerPromptAt.
		plan.fin = nil
		sp.st.Triggers[0].Status = "delivered"
		w.Status = workerStatusIdle
		deliveredAt := now.Add(1 * time.Second)
		if !sp.transitionWorkerPromptLocked(w, workerTransitionPromptDelivered, deliveredAt) {
			t.Fatal("transitionWorkerPromptLocked(PromptDelivered) failed")
		}
		sp.workerPendingAck["wk-send"] = pendingWorkerDelivery{deliveredAt: deliveredAt}

		if sp.workerPendingReportReadyLocked("wk-send") {
			t.Fatal("stale Turn 1 reportAt must not be ready after Turn 2 PromptDelivered")
		}
		sp.reconcileWorkerSteadyStateLocked(w, liveAgent{Pane: "p-1", Status: workerStatusDone}, deliveredAt.Add(500*time.Millisecond), &plan)
		if len(plan.fin) != 0 {
			t.Fatalf("delivered Turn 2 must not trigger stale Turn 1 steady-state settle, got %+v", plan.fin)
		}
		if _, ok := sp.workerPendingAck["wk-send"]; !ok {
			t.Fatal("delivered Turn 2 workerPendingAck must not be wiped by stale Turn 1 report")
		}
		if !sp.workerPromptAt["wk-send"].Equal(deliveredAt) {
			t.Fatalf("delivered Turn 2 workerPromptAt = %v, want %v", sp.workerPromptAt["wk-send"], deliveredAt)
		}
		// Status-change idle->done after delivery still runs errorOnly (not stale full settle).
		w.Status = workerStatusIdle
		sp.reconcileWorkerStatusChangeLocked(w, liveAgent{Pane: "p-1", Status: workerStatusDone}, workerStatusIdle, deliveredAt.Add(500*time.Millisecond), &plan)
		if len(plan.fin) != 1 || !plan.fin[0].errorOnly {
			t.Fatalf("post-delivery idle->done should run errorOnly (not stale full settle), got %+v", plan.fin)
		}
		if _, ok := sp.workerPendingAck["wk-send"]; !ok {
			t.Fatal("post-delivery errorOnly must not wipe workerPendingAck")
		}
	})
}

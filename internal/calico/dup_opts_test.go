package calico

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// newDupOptHarness builds the minimal in-process Super + routed mux used by
// the #t17087 dedup tests, mirroring reply_thread_test.go.
func newDupOptHarness(t *testing.T) (*Super, *http.ServeMux, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{token: "test-tok", home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	mux := http.NewServeMux()
	srv.superRoutes(mux)
	return sp, mux, dir
}

func dupPendingIDs(sp *Super) []string {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	pending := sp.pendingLocked(time.Now())
	ids := make([]string, 0, len(pending))
	for _, p := range pending {
		ids = append(ids, p.ID)
	}
	return ids
}

func dupEntry(sp *Super, id string) *Entry {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.findEntryLocked(id)
}

func TestOptionSetsDuplicateMatching(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		a, b []string
		want bool
	}{
		{"identical", []string{"直接合并", "再看看"}, []string{"直接合并", "再看看"}, true},
		{"order insensitive", []string{"A", "B", "C"}, []string{"C", "A", "B"}, true},
		{"whitespace normalized", []string{" 直接 合并 ", "再 看看"}, []string{"直接 合并", "  再 看看 "}, true},
		{"duplicate labels ignored", []string{"A", "A", "B"}, []string{"B", "A"}, true},
		{"fuzzy three of four", []string{"A", "B", "C"}, []string{"A", "B", "C", "D"}, true},          // 3/4 = 0.75
		{"fuzzy four of five", []string{"A", "B", "C", "D"}, []string{"A", "B", "C", "D", "E"}, true}, // 4/5 = 0.8
		{"disjoint", []string{"合并", "拒绝"}, []string{"重启", "回滚"}, false},
		{"only one shared", []string{"A", "B"}, []string{"A", "C"}, false},               // shared < 2
		{"below jaccard floor", []string{"A", "B", "C"}, []string{"A", "B", "D"}, false}, // 2/4 = 0.5
		{"empty", nil, []string{"A"}, false},
		{"both empty", []string{}, []string{}, false},
		{"one extra each", []string{"A", "B", "C"}, []string{"A", "B", "D", "E"}, false}, // 2/5 = 0.4
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := optionSetsDuplicate(tc.a, tc.b); got != tc.want {
				t.Fatalf("optionSetsDuplicate(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
			// Symmetry is required: the sweep compares old vs new in one
			// direction but the predicate itself must be order-independent.
			if got := optionSetsDuplicate(tc.b, tc.a); got != tc.want {
				t.Fatalf("reverse optionSetsDuplicate(%v, %v) = %v, want %v", tc.b, tc.a, got, tc.want)
			}
		})
	}
}

// (a) Same options sent twice through the real Reply chokepoint: the older
// card is auto-superseded and only the newest stays pending.
func TestDupOptionsExactRepeatSupersedesOld(t *testing.T) {
	t.Parallel()
	sp, _, _ := newDupOptHarness(t)
	opts := []string{"直接合并", "再看看"}

	old, warn := sp.Reply(mainThread, "这个分支要直接合并吗？", "", opts)
	if warn != "" {
		t.Fatalf("first Reply warning: %q", warn)
	}
	newer, warn := sp.Reply(mainThread, "同一个问题再问一次：要合并吗？", "", opts)
	if warn != "" {
		t.Fatalf("second Reply warning: %q", warn)
	}
	if old.ID == newer.ID {
		t.Fatal("two replies got the same entry ID")
	}

	oldE := dupEntry(sp, old.ID)
	if oldE.Pick == nil || oldE.Pick.State != PickStateSuperseded {
		t.Fatalf("old card Pick = %+v, want superseded", oldE.Pick)
	}
	if oldE.Pick.By != newer.ID {
		t.Fatalf("old Pick.By = %q, want %q", oldE.Pick.By, newer.ID)
	}
	if oldE.Pick.At.IsZero() {
		t.Fatal("superseded Pick.At should be set")
	}
	sp.mu.Lock()
	dismissed := sp.st.Dismissed[old.ID]
	sp.mu.Unlock()
	if !dismissed {
		t.Fatal("old card ID missing from st.Dismissed")
	}

	newE := dupEntry(sp, newer.ID)
	if newE.Pick != nil {
		t.Fatalf("new card should stay open, got Pick %+v", newE.Pick)
	}
	if ids := dupPendingIDs(sp); len(ids) != 1 || ids[0] != newer.ID {
		t.Fatalf("pending IDs = %v, want only [%s]", ids, newer.ID)
	}
}

// Repeated duplicate sends form a chain; chain compression keeps every grey
// receipt pointing directly at the currently live newest card.
func TestDupOptionsChainCompression(t *testing.T) {
	t.Parallel()
	sp, _, _ := newDupOptHarness(t)
	opts := []string{"合并", "再想想"}
	a, _ := sp.Reply(mainThread, "第一次", "", opts)
	b, _ := sp.Reply(mainThread, "第二次", "", opts)
	c, _ := sp.Reply(mainThread, "第三次", "", opts)

	aE := dupEntry(sp, a.ID)
	bE := dupEntry(sp, b.ID)
	cE := dupEntry(sp, c.ID)
	if aE.Pick == nil || aE.Pick.State != PickStateSuperseded || aE.Pick.By != c.ID {
		t.Fatalf("A Pick = %+v, want superseded directly by newest C %s", aE.Pick, c.ID)
	}
	if bE.Pick == nil || bE.Pick.State != PickStateSuperseded || bE.Pick.By != c.ID {
		t.Fatalf("B Pick = %+v, want superseded by C %s", bE.Pick, c.ID)
	}
	if cE.Pick != nil {
		t.Fatalf("C must remain open, got %+v", cE.Pick)
	}
	if ids := dupPendingIDs(sp); len(ids) != 1 || ids[0] != c.ID {
		t.Fatalf("pending = %v, want only C", ids)
	}
}

// Fuzzy overlap (Jaccard >= 0.67, >=2 shared labels) also supersedes.
func TestDupOptionsFuzzyOverlapSupersedesOld(t *testing.T) {
	t.Parallel()
	sp, _, _ := newDupOptHarness(t)
	old, _ := sp.Reply(mainThread, "部署方式选哪个？", "", []string{"灰度", "全量", "回滚"})
	newer, _ := sp.Reply(mainThread, "部署方式（多了一个选项）", "", []string{"灰度", "全量", "回滚", "蓝绿"})

	oldE := dupEntry(sp, old.ID)
	if oldE.Pick == nil || oldE.Pick.State != PickStateSuperseded || oldE.Pick.By != newer.ID {
		t.Fatalf("fuzzy duplicate old card Pick = %+v, want superseded by %s", oldE.Pick, newer.ID)
	}
	if ids := dupPendingIDs(sp); len(ids) != 1 || ids[0] != newer.ID {
		t.Fatalf("pending IDs = %v, want only [%s]", ids, newer.ID)
	}
}

// (b) Different option groups in the same thread are parallel todos and must
// never be touched; identical groups in different threads are separate
// conversations and must not cross-supersede.
func TestDupOptionsDifferentTopicsAndThreadsUntouched(t *testing.T) {
	t.Parallel()
	sp, _, _ := newDupOptHarness(t)

	a, _ := sp.Reply(mainThread, "合并策略？", "", []string{"squash", "merge commit"})
	b, _ := sp.Reply(mainThread, "要不要写回归测试？", "", []string{"补测试", "跳过"})
	c, _ := sp.Reply("chat:side-1", "另一个非主线程的同款问题？", "", []string{"直接合并", "再看看"})
	d, _ := sp.Reply("chat:side-2", "第二个非主线程的同款问题？", "", []string{"直接合并", "再看看"})

	for _, id := range []string{a.ID, b.ID, c.ID, d.ID} {
		if e := dupEntry(sp, id); e.Pick != nil {
			t.Fatalf("entry %s unexpectedly resolved: %+v", id, e.Pick)
		}
	}
	// The pending bar/count is main-thread-only by existing design; non-main
	// threads stay isolated and do not cross-supersede.
	ids := dupPendingIDs(sp)
	if len(ids) != 2 || ids[0] != b.ID || ids[1] != a.ID {
		t.Fatalf("main-thread pending IDs = %v, want [%s %s]", ids, b.ID, a.ID)
	}

	// peer:* replies fall back onto chat:main with preserved Ref and do not
	// supersede each other across distinct peer sessions.
	p1, _ := sp.Reply("peer:p1:t1", "狗友 A 的同款审批？", "", []string{"直接合并", "再看看"})
	p2, _ := sp.Reply("peer:p2:t2", "狗友 B 的同款审批？", "", []string{"直接合并", "再看看"})
	if p1.Thread != mainThread || p1.Ref != "peer:p1:t1" || p2.Thread != mainThread || p2.Ref != "peer:p2:t2" {
		t.Fatalf("peer replies must land on chat:main with preserved Ref: p1=%+v p2=%+v", p1, p2)
	}
	if e1, e2 := dupEntry(sp, p1.ID), dupEntry(sp, p2.ID); e1.Pick != nil || e2.Pick != nil {
		t.Fatalf("distinct peer sessions must not supersede each other: p1=%+v p2=%+v", e1.Pick, e2.Pick)
	}
}

// (d) The HTTP surface used by the CLI (`POST /api/super/reply`) drives the
// same hook, and `GET /api/super` exposes the superseded receipt and the
// accurate pending list to the frontend.
func TestDupOptionsReplyHTTPEndToEnd(t *testing.T) {
	t.Parallel()
	sp, mux, _ := newDupOptHarness(t)
	postReply := func(text string, opts []string) (int, map[string]any) {
		b, _ := json.Marshal(map[string]any{"text": text, "options": opts})
		req := httptest.NewRequest("POST", "/api/super/reply", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	code, r1 := postReply("第一次问：怎么处理？", []string{"选项甲", "选项乙"})
	if code != 200 || r1["ok"] != true {
		t.Fatalf("reply 1 status=%d body=%+v", code, r1)
	}
	oldID := r1["entry"].(string)
	code, r2 := postReply("第二次问（重复）：怎么处理？", []string{"选项甲", "选项乙"})
	if code != 200 || r2["ok"] != true {
		t.Fatalf("reply 2 status=%d body=%+v", code, r2)
	}
	newID := r2["entry"].(string)

	req := httptest.NewRequest("GET", "/api/super", nil)
	req.Header.Set("Authorization", "Bearer test-tok")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /api/super status=%d", rec.Code)
	}
	var snap struct {
		Pending []struct {
			ID      string   `json:"id"`
			Options []string `json:"options"`
		} `json:"pending"`
		Entries []struct {
			ID   string `json:"id"`
			Pick *struct {
				State string `json:"state"`
				By    string `json:"by"`
			} `json:"pick"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Pending) != 1 || snap.Pending[0].ID != newID {
		t.Fatalf("snapshot pending = %+v, want only %s", snap.Pending, newID)
	}
	if len(snap.Pending[0].Options) != 2 {
		t.Fatalf("pending options = %v", snap.Pending[0].Options)
	}
	var oldPick struct {
		State string `json:"state"`
		By    string `json:"by"`
	}
	foundOld := false
	for _, e := range snap.Entries {
		if e.ID == oldID {
			foundOld = true
			if e.Pick == nil {
				t.Fatal("old entry in snapshot has no pick receipt")
			}
			oldPick = *e.Pick
		}
	}
	if !foundOld {
		t.Fatal("old entry missing from snapshot entries")
	}
	if oldPick.State != PickStateSuperseded || oldPick.By != newID {
		t.Fatalf("old snapshot pick = %+v, want superseded by %s", oldPick, newID)
	}
	// The in-process sp must agree with what the HTTP layer served.
	if ids := dupPendingIDs(sp); len(ids) != 1 || ids[0] != newID {
		t.Fatalf("in-process pending = %v", ids)
	}
}

// (c) Clicking an answer on one card of an exact-duplicate cluster sweeps the
// other copies (created directly to bypass the write hook, simulating a
// pre-existing stack), while an unrelated parallel card survives.
func TestPickAnswerCleansExactDuplicatePeers(t *testing.T) {
	t.Parallel()
	sp, mux, _ := newDupOptHarness(t)
	opts := []string{"直接合并", "再看看"}
	sp.mu.Lock()
	oldA := sp.addEntryReplyLocked("calico", mainThread, "重复提问 A（旧）", "", "", nil, opts, false)
	newB := sp.addEntryReplyLocked("calico", mainThread, "重复提问 B（新）", "", "", nil, opts, false)
	unrelatedC := sp.addEntryReplyLocked("calico", mainThread, "另一个决定：测试怎么补？", "", "", nil, []string{"补单测", "补集成测"}, false)
	sp.mu.Unlock()

	postSay := func(body map[string]any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", "/api/super/say", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// Answer the OLDER card A: A is picked; the newer twin B is auto-closed.
	code, out := postSay(map[string]any{
		"text":          "直接合并",
		"re":            oldA.ID,
		"pick":          true,
		"client_msg_id": "pick-old-a-1",
	})
	if code != 200 || out["picked"] != true {
		t.Fatalf("pick A status=%d body=%+v", code, out)
	}
	a := dupEntry(sp, oldA.ID)
	if a.Pick == nil || a.Pick.State != "picked" || a.Pick.Text != "直接合并" {
		t.Fatalf("A Pick = %+v, want picked 直接合并", a.Pick)
	}
	b := dupEntry(sp, newB.ID)
	if b.Pick == nil || b.Pick.State != PickStateSuperseded || b.Pick.By != oldA.ID {
		t.Fatalf("B Pick = %+v, want superseded by A %s", b.Pick, oldA.ID)
	}
	if !sp.st.Dismissed[newB.ID] {
		t.Fatal("B not marked dismissed")
	}
	c := dupEntry(sp, unrelatedC.ID)
	if c.Pick != nil {
		t.Fatalf("unrelated C must stay open, got %+v", c.Pick)
	}
	if ids := dupPendingIDs(sp); len(ids) != 1 || ids[0] != unrelatedC.ID {
		t.Fatalf("pending = %v, want only unrelated C %s", ids, unrelatedC.ID)
	}
}

// Answering the NEWER card of a cluster also closes the older twin via the
// bidirectional scan.
func TestPickNewerCardCleansOlderPeer(t *testing.T) {
	t.Parallel()
	sp, mux, _ := newDupOptHarness(t)
	opts := []string{"选项一", "选项二"}
	sp.mu.Lock()
	oldA := sp.addEntryReplyLocked("calico", mainThread, "旧重复", "", "", nil, opts, false)
	newB := sp.addEntryReplyLocked("calico", mainThread, "新重复", "", "", nil, opts, false)
	sp.mu.Unlock()

	b, _ := json.Marshal(map[string]any{
		"text": "选项一", "re": newB.ID, "pick": true, "client_msg_id": "pick-new-b-1",
	})
	req := httptest.NewRequest("POST", "/api/super/say", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer test-tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("pick B status=%d body=%s", rec.Code, rec.Body.String())
	}
	a := dupEntry(sp, oldA.ID)
	if a.Pick == nil || a.Pick.State != PickStateSuperseded || a.Pick.By != newB.ID {
		t.Fatalf("old A Pick = %+v, want superseded by B %s", a.Pick, newB.ID)
	}
	bE := dupEntry(sp, newB.ID)
	if bE.Pick == nil || bE.Pick.State != "picked" {
		t.Fatalf("B Pick = %+v, want picked", bE.Pick)
	}
	if ids := dupPendingIDs(sp); len(ids) != 0 {
		t.Fatalf("pending = %v, want empty", ids)
	}
}

// The write-time sweep is bounded by age (30m) and by the number of recent
// same-thread entries (20): an ancient duplicate or one beyond the scan cap
// is left alone (startup reconciliation still handles loaded stacks).
func TestDupOptionsScanWindow(t *testing.T) {
	t.Parallel()

	// Age window: a 2h-old open duplicate is not auto-superseded on write.
	sp, _, _ := newDupOptHarness(t)
	opts := []string{"保留", "废弃"}
	sp.mu.Lock()
	ancient := sp.addEntryReplyLocked("calico", mainThread, "两小时前的老问题", "", "", nil, opts, false)
	ancient.At = time.Now().Add(-2 * time.Hour)
	sp.mu.Unlock()
	newer, _ := sp.Reply(mainThread, "现在又问一次", "", opts)
	if e := dupEntry(sp, ancient.ID); e.Pick != nil {
		t.Fatalf("ancient card should be outside the 30m window, got %+v", e.Pick)
	}
	if e := dupEntry(sp, newer.ID); e.Pick != nil {
		t.Fatalf("new card should stay open")
	}

	// Entry cap: 25 same-thread filler entries between the old duplicate and
	// the new one push the old card beyond the 20-entry scan.
	sp2, _, _ := newDupOptHarness(t)
	sp2.mu.Lock()
	buried := sp2.addEntryReplyLocked("calico", mainThread, "被埋在 25 条消息前的重复", "", "", nil, opts, false)
	for i := 0; i < 25; i++ {
		sp2.addEntryLocked("calico", mainThread, "filler", "", "")
	}
	sp2.mu.Unlock()
	recent, _ := sp2.Reply(mainThread, "扫描窗口外的重复", "", opts)
	if e := dupEntry(sp2, buried.ID); e.Pick != nil {
		t.Fatalf("buried card beyond 20-entry cap should not be swept on write, got %+v", e.Pick)
	}
	if e := dupEntry(sp2, recent.ID); e.Pick != nil {
		t.Fatal("recent card should stay open")
	}
}

// Startup reconciliation collapses a pre-existing duplicate stack over the
// whole loaded working set (newest wins) and persists the receipts + dismissed
// markers so a reopened Hub serves the clean state.
func TestReconcileDuplicatesOnStartupAndPersist(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{token: "test-tok", home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp

	opts := []string{"重启服务", "先观察"}
	sp.mu.Lock()
	d1 := sp.addEntryReplyLocked("calico", mainThread, "重复 1", "", "", nil, opts, false)
	d2 := sp.addEntryReplyLocked("calico", mainThread, "重复 2", "", "", nil, opts, false)
	d3 := sp.addEntryReplyLocked("calico", mainThread, "重复 3（最新）", "", "", nil, opts, false)
	other := sp.addEntryReplyLocked("calico", mainThread, "无关卡片", "", "", nil, []string{"X", "Y"}, false)
	closed := sp.reconcileDuplicateOptionsLocked(time.Now())
	sp.mu.Unlock()

	if len(closed) != 2 {
		t.Fatalf("reconcile closed %v, want [d1 d2]", closed)
	}
	for _, id := range []string{d1.ID, d2.ID} {
		e := dupEntry(sp, id)
		if e.Pick == nil || e.Pick.State != PickStateSuperseded || e.Pick.By != d3.ID {
			t.Fatalf("%s Pick = %+v, want superseded by newest %s", id, e.Pick, d3.ID)
		}
	}
	if e := dupEntry(sp, d3.ID); e.Pick != nil {
		t.Fatalf("newest duplicate must survive, got %+v", e.Pick)
	}
	if e := dupEntry(sp, other.ID); e.Pick != nil {
		t.Fatalf("unrelated card must survive, got %+v", e.Pick)
	}
	if ids := dupPendingIDs(sp); len(ids) != 2 {
		t.Fatalf("pending = %v, want newest dup + unrelated", ids)
	}
	sp.flush()

	// Persisted entry JSON carries the supersede provenance.
	for _, id := range []string{d1.ID, d2.ID} {
		var data string
		if err := db.QueryRow(`SELECT data FROM entries WHERE id = ?`, id).Scan(&data); err != nil {
			t.Fatalf("read entry %s: %v", id, err)
		}
		var persisted Entry
		if err := json.Unmarshal([]byte(data), &persisted); err != nil {
			t.Fatal(err)
		}
		if persisted.Pick == nil || persisted.Pick.State != PickStateSuperseded || persisted.Pick.By != d3.ID {
			t.Fatalf("persisted %s Pick = %+v", id, persisted.Pick)
		}
	}
	var dismissedRaw string
	if err := db.QueryRow(`SELECT v FROM kv WHERE k = 'dismissed'`).Scan(&dismissedRaw); err != nil {
		t.Fatalf("read dismissed kv: %v", err)
	}
	var dismissed []string
	if err := json.Unmarshal([]byte(dismissedRaw), &dismissed); err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, id := range dismissed {
		have[id] = true
	}
	if !have[d1.ID] || !have[d2.ID] {
		t.Fatalf("dismissed kv = %v, want %s and %s", dismissed, d1.ID, d2.ID)
	}
	_ = db.Close()

	// Reopen through the production constructor: newSuper runs the same
	// reconciliation hook on load and must not re-close the survivor.
	srv2 := &Server{token: "test-tok", home: dir}
	sp2, err := newSuper(srv2, dir)
	if err != nil {
		t.Fatalf("newSuper reopen: %v", err)
	}
	t.Cleanup(func() { _ = sp2.db.Close() })
	e3 := dupEntry(sp2, d3.ID)
	if e3.Pick != nil {
		t.Fatalf("survivor after reopen got Pick %+v", e3.Pick)
	}
	e1 := dupEntry(sp2, d1.ID)
	if e1.Pick == nil || e1.Pick.State != PickStateSuperseded {
		t.Fatalf("old card after reopen Pick = %+v", e1.Pick)
	}
	if ids := dupPendingIDs(sp2); len(ids) != 2 {
		t.Fatalf("after reopen pending = %v, want newest dup + unrelated", ids)
	}
}

// A custom (non-click) reply on a card with exact twins also triggers the
// answer-time sweep, since both paths resolve pickTarget.
func TestCustomCardReplyCleansExactPeers(t *testing.T) {
	t.Parallel()
	sp, mux, _ := newDupOptHarness(t)
	opts := []string{"方案A", "方案B"}
	sp.mu.Lock()
	target := sp.addEntryReplyLocked("calico", mainThread, "问题", "", "", nil, opts, false)
	twin := sp.addEntryReplyLocked("calico", mainThread, "重复问题", "", "", nil, opts, false)
	sp.mu.Unlock()

	b, _ := json.Marshal(map[string]any{
		"text": "我觉得还是方案A稳，先这样", "re": target.ID, "client_msg_id": "custom-reply-1",
	})
	req := httptest.NewRequest("POST", "/api/super/say", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer test-tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("custom reply status=%d body=%s", rec.Code, rec.Body.String())
	}
	tE := dupEntry(sp, target.ID)
	if tE.Pick == nil || tE.Pick.State != "custom" {
		t.Fatalf("target Pick = %+v, want custom", tE.Pick)
	}
	wE := dupEntry(sp, twin.ID)
	if wE.Pick == nil || wE.Pick.State != PickStateSuperseded || wE.Pick.By != target.ID {
		t.Fatalf("twin Pick = %+v, want superseded by target %s", wE.Pick, target.ID)
	}
	if ids := dupPendingIDs(sp); len(ids) != 0 {
		t.Fatalf("pending = %v, want empty", ids)
	}
}

// A softly receded --opt card (buttons dimmed but still clickable) must be
// eligible for upgrade to superseded via optionCardOpenLocked on both write-time
// duplicate supersession and answer-time exact-peer cleanup, including chain
// compression.
func TestDupOptionsRecededCardUpgradesToSuperseded(t *testing.T) {
	t.Parallel()
	sp, mux, _ := newDupOptHarness(t)
	opts := []string{"立即发布", "延后发布"}

	// 1) Write-time upgrade: a -> superseded by b -> b gets receded -> c supersedes b
	//    and chain-compresses a.Pick.By directly to c.ID.
	a, _ := sp.Reply(mainThread, "第一版", "", opts)
	b, _ := sp.Reply(mainThread, "第二版", "", opts)
	sp.mu.Lock()
	bE := sp.findEntryLocked(b.ID)
	bE.Pick = &DecisionPick{State: PickStateReceded, At: time.Now()}
	sp.untrackPendingLocked(b.ID)
	sp.mu.Unlock()

	c, _ := sp.Reply(mainThread, "第三版", "", opts)
	aAfter := dupEntry(sp, a.ID)
	bAfter := dupEntry(sp, b.ID)
	if aAfter.Pick == nil || aAfter.Pick.State != PickStateSuperseded || aAfter.Pick.By != c.ID {
		t.Fatalf("a.Pick = %+v, want chain-compressed superseded by %s", aAfter.Pick, c.ID)
	}
	if bAfter.Pick == nil || bAfter.Pick.State != PickStateSuperseded || bAfter.Pick.By != c.ID {
		t.Fatalf("receded b.Pick = %+v, want upgraded to superseded by %s", bAfter.Pick, c.ID)
	}
	sp.mu.Lock()
	bDismissed := sp.st.Dismissed[b.ID]
	sp.mu.Unlock()
	if !bDismissed {
		t.Fatal("upgraded b missing Dismissed=true")
	}

	// 2) Answer-time cleanup also upgrades a receded exact-duplicate peer.
	sp.mu.Lock()
	recTwin := sp.addEntryReplyLocked("calico", mainThread, "退居二线的重复卡片", "", "", nil, []string{"是", "否"}, false)
	recTwin.Pick = &DecisionPick{State: PickStateReceded, At: time.Now()}
	sp.untrackPendingLocked(recTwin.ID)
	liveTwin := sp.addEntryReplyLocked("calico", mainThread, "活跃重复卡片", "", "", nil, []string{"是", "否"}, false)
	sp.mu.Unlock()

	body, _ := json.Marshal(map[string]any{
		"text": "是", "re": liveTwin.ID, "pick": true, "client_msg_id": "pick-live-twin-1",
	})
	req := httptest.NewRequest("POST", "/api/super/say", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("pick liveTwin status=%d body=%s", rec.Code, rec.Body.String())
	}
	recAfter := dupEntry(sp, recTwin.ID)
	if recAfter.Pick == nil || recAfter.Pick.State != PickStateSuperseded || recAfter.Pick.By != liveTwin.ID {
		t.Fatalf("receded twin Pick = %+v, want superseded by %s", recAfter.Pick, liveTwin.ID)
	}
}

func postScopedOptCard(t *testing.T, sp *Super, topic, text string, opts, supersedes []string, action, target string) *Entry {
	t.Helper()
	var scope approvalScope
	if action != "" || target != "" {
		var err error
		scope, err = normalizeApprovalScope(action, target, "", nil, opts)
		if err != nil {
			t.Fatalf("normalizeApprovalScope(%q, %q): %v", action, target, err)
		}
	}
	e, _, _, err := sp.postReplyWithGroundingAndSupersedes(mainThread, text, "", "", opts, false, nil, SourceMeta{}, false, topic, supersedes, nil, scope)
	if err != nil {
		t.Fatalf("postReplyWithGroundingAndSupersedes: %v", err)
	}
	return e
}

func approvalStatusForEntry(sp *Super, entryID string) string {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	tok := sp.findApprovalByEntryLocked(entryID)
	if tok == nil {
		return ""
	}
	return tok.Status
}

// Regression: independent approval cards in the same topic with identical
// option labels but different approval targets must never auto-supersede each
// other across all four automatic paths (write, pick, reconcile, topic
// progression), and their approval tokens must remain valid.
func TestDupOptionsApprovalScopeIsolation(t *testing.T) {
	t.Parallel()
	sp, mux, _ := newDupOptHarness(t)
	opts := []string{"Approve", "Cancel"}
	const topic = "release-review"
	const action = "plugin:git:merge"

	// 1) Write-time: two approval cards for different targets coexist.
	c1 := postScopedOptCard(t, sp, topic, "Approve merge for MR !148?", opts, nil, action, "mr:148")
	c2 := postScopedOptCard(t, sp, topic, "Approve merge for MR !150?", opts, nil, action, "mr:150")
	if dupEntry(sp, c1.ID).Pick != nil {
		t.Fatalf("c1 was unexpectedly superseded on write: %+v", dupEntry(sp, c1.ID).Pick)
	}
	if got := approvalStatusForEntry(sp, c1.ID); got != approvalStatusPending {
		t.Fatalf("c1 token status = %q, want %q", got, approvalStatusPending)
	}
	if got := approvalStatusForEntry(sp, c2.ID); got != approvalStatusPending {
		t.Fatalf("c2 token status = %q, want %q", got, approvalStatusPending)
	}

	// 2) Reconcile-time: both stay open; distinct peer-event refs also stay isolated.
	if closed := func() []string {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return sp.reconcileDuplicateOptionsLocked(time.Now())
	}(); len(closed) != 0 {
		t.Fatalf("reconcileDuplicateOptionsLocked closed %v, want none", closed)
	}
	if dupEntry(sp, c1.ID).Pick != nil || dupEntry(sp, c2.ID).Pick != nil {
		t.Fatalf("approval cards changed on reconcile: c1=%+v c2=%+v", dupEntry(sp, c1.ID).Pick, dupEntry(sp, c2.ID).Pick)
	}

	sp.mu.Lock()
	peerA := sp.addEntryReplyLocked("calico", mainThread, "Peer A ask", "", "", nil, []string{"Yes", "No"}, false)
	peerA.Topic = "peer-sync"
	peerA.Ref = "peer:evt:a"
	peerB := sp.addEntryReplyLocked("calico", mainThread, "Peer B ask", "", "", nil, []string{"Yes", "No"}, false)
	peerB.Topic = "peer-sync"
	peerB.Ref = "peer:evt:b"
	peerClosed := sp.reconcileDuplicateOptionsLocked(time.Now())
	sp.mu.Unlock()
	if len(peerClosed) != 0 {
		t.Fatalf("reconcileDuplicateOptionsLocked must isolate distinct peer refs, closed=%v", peerClosed)
	}

	// 3) Topic progression: a same-topic user message followed by a new approval
	//    card for mr:150 must not supersede the open mr:148 card.
	sp.mu.Lock()
	u := sp.addEntryReplyLocked("user", mainThread, "Check the other MR too", "", "", nil, nil, false)
	u.Topic = topic
	sp.mu.Unlock()
	c3 := postScopedOptCard(t, sp, topic, "Updated merge approval for MR !150?", opts, nil, action, "mr:150")
	if dupEntry(sp, c1.ID).Pick != nil {
		t.Fatalf("c1 (mr:148) was superseded by c3 (mr:150): %+v", dupEntry(sp, c1.ID).Pick)
	}
	if got := approvalStatusForEntry(sp, c1.ID); got != approvalStatusPending {
		t.Fatalf("c1 token status after c3 = %q, want %q", got, approvalStatusPending)
	}
	// Same scope (mr:150): c3 supersedes c2 and revokes c2's token.
	if p := dupEntry(sp, c2.ID).Pick; p == nil || p.State != PickStateSuperseded || p.By != c3.ID {
		t.Fatalf("c2 (mr:150) Pick = %+v, want superseded by %s", p, c3.ID)
	}
	if got := approvalStatusForEntry(sp, c2.ID); got != approvalStatusRevoked {
		t.Fatalf("c2 token status = %q, want %q", got, approvalStatusRevoked)
	}

	// 4) Pick-time: picking c3 (mr:150) must not sweep c1 (mr:148).
	body, _ := json.Marshal(map[string]any{
		"text": "Approve", "re": c3.ID, "pick": true, "client_msg_id": "pick-mr-150",
	})
	req := httptest.NewRequest("POST", "/api/super/say", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("pick c3 status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := approvalStatusForEntry(sp, c3.ID); got != approvalStatusActive {
		t.Fatalf("c3 token status = %q, want %q", got, approvalStatusActive)
	}
	if dupEntry(sp, c1.ID).Pick != nil {
		t.Fatalf("c1 (mr:148) was swept when picking c3 (mr:150): %+v", dupEntry(sp, c1.ID).Pick)
	}
	if got := approvalStatusForEntry(sp, c1.ID); got != approvalStatusPending {
		t.Fatalf("c1 token status after picking c3 = %q, want %q", got, approvalStatusPending)
	}
}

// Re-sending an approval card with the exact same approval_action and
// approval_target continues to auto-supersede the previous card and revoke its
// pending token.
func TestDupOptionsSameApprovalScopeSupersedesOld(t *testing.T) {
	t.Parallel()
	sp, _, _ := newDupOptHarness(t)
	opts := []string{"Approve", "Cancel"}
	c1 := postScopedOptCard(t, sp, "release-review", "Merge MR !148?", opts, nil, "plugin:git:merge", "mr:148")
	c2 := postScopedOptCard(t, sp, "release-review", "Merge MR !148 (retry)?", opts, nil, "plugin:git:merge", "mr:148")
	if p := dupEntry(sp, c1.ID).Pick; p == nil || p.State != PickStateSuperseded || p.By != c2.ID {
		t.Fatalf("c1 Pick = %+v, want superseded by %s", p, c2.ID)
	}
	if got := approvalStatusForEntry(sp, c1.ID); got != approvalStatusRevoked {
		t.Fatalf("c1 token status = %q, want %q", got, approvalStatusRevoked)
	}
	if got := approvalStatusForEntry(sp, c2.ID); got != approvalStatusPending {
		t.Fatalf("c2 token status = %q, want %q", got, approvalStatusPending)
	}
}

// An approval card and a plain --opt card with identical option labels must
// never auto-supersede each other on write, reconcile, or pick.
func TestDupOptionsApprovalAndPlainCardsDoNotSupersedeEachOther(t *testing.T) {
	t.Parallel()
	sp, mux, _ := newDupOptHarness(t)
	opts := []string{"Approve", "Cancel"}
	const topic = "release-review"

	approvalCard := postScopedOptCard(t, sp, topic, "Approval card for MR !148", opts, nil, "plugin:git:merge", "mr:148")
	plainCard := postScopedOptCard(t, sp, topic, "Plain discussion card", opts, nil, "", "")
	if dupEntry(sp, approvalCard.ID).Pick != nil || dupEntry(sp, plainCard.ID).Pick != nil {
		t.Fatalf("approval/plain cards must coexist on write: approval=%+v plain=%+v", dupEntry(sp, approvalCard.ID).Pick, dupEntry(sp, plainCard.ID).Pick)
	}
	if got := approvalStatusForEntry(sp, approvalCard.ID); got != approvalStatusPending {
		t.Fatalf("approvalCard token status = %q, want %q", got, approvalStatusPending)
	}

	sp.mu.Lock()
	reconciled := sp.reconcileDuplicateOptionsLocked(time.Now())
	sp.mu.Unlock()
	if len(reconciled) != 0 {
		t.Fatalf("reconcile closed %v, want none", reconciled)
	}

	body, _ := json.Marshal(map[string]any{
		"text": "Approve", "re": plainCard.ID, "pick": true, "client_msg_id": "pick-plain-card",
	})
	req := httptest.NewRequest("POST", "/api/super/say", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("pick plainCard status=%d body=%s", rec.Code, rec.Body.String())
	}
	if dupEntry(sp, approvalCard.ID).Pick != nil {
		t.Fatalf("approvalCard was swept when picking plainCard: %+v", dupEntry(sp, approvalCard.ID).Pick)
	}
	if got := approvalStatusForEntry(sp, approvalCard.ID); got != approvalStatusPending {
		t.Fatalf("approvalCard token status after picking plainCard = %q, want %q", got, approvalStatusPending)
	}
}

// Explicit --supersedes bypasses approvalScopesConflictLocked and closes the
// specified approval card as expected.
func TestSupersedeExplicitIgnoresApprovalScopeConflict(t *testing.T) {
	t.Parallel()
	sp, _, _ := newDupOptHarness(t)
	opts := []string{"Approve", "Cancel"}
	oldCard := postScopedOptCard(t, sp, "release-review", "Merge MR !148", opts, nil, "plugin:git:merge", "mr:148")
	newCard := postScopedOptCard(t, sp, "release-review", "Merge MR !150 instead", opts, []string{oldCard.ID}, "plugin:git:merge", "mr:150")

	if p := dupEntry(sp, oldCard.ID).Pick; p == nil || p.State != PickStateSuperseded || p.By != newCard.ID {
		t.Fatalf("oldCard Pick = %+v, want superseded by %s", p, newCard.ID)
	}
	if got := approvalStatusForEntry(sp, oldCard.ID); got != approvalStatusRevoked {
		t.Fatalf("oldCard token status = %q, want %q", got, approvalStatusRevoked)
	}
}

// A card bound to its payload with no target is an approval too.
func TestDupOptionsTargetlessApprovalStaysOpen(t *testing.T) {
	t.Parallel()
	sp, _, _ := newDupOptHarness(t)
	opts := []string{"Approve", "Cancel"}
	scope, err := normalizeApprovalScope(approvalActionForgeComment, "", strings.Repeat("a", 64), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	card, _, _, err := sp.postReplyWithGroundingAndSupersedes(mainThread, "Send this exact text?", "", "", opts, false, nil, SourceMeta{}, false, "release-review", nil, nil, scope)
	if err != nil {
		t.Fatal(err)
	}
	postScopedOptCard(t, sp, "release-review", "Plain question", opts, nil, "", "")
	if p := dupEntry(sp, card.ID).Pick; p != nil {
		t.Fatalf("approval without a target was superseded by a plain card: %+v", p)
	}
}

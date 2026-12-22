package calico

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func newPendingTestEnv(t *testing.T) (*Super, *sql.DB, func(method, path string, body any) *httptest.ResponseRecorder) {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{token: "test-tok", home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	mux := http.NewServeMux()
	srv.superRoutes(mux)

	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	return sp, db, call
}

func pendingIDs(t *testing.T, call func(string, string, any) *httptest.ResponseRecorder) []string {
	t.Helper()
	rec := call("GET", "/api/super", nil)
	if rec.Code != 200 {
		t.Fatalf("GET /api/super = %d: %s", rec.Code, rec.Body.String())
	}
	var snap superView
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range snap.Pending {
		ids = append(ids, p.ID)
	}
	return ids
}

func TestPendingScopeAndFourResolutionRules(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)

	// 0 items initially; plain Calico replies and other threads never count.
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("initial pending = %v, want empty", got)
	}
	sp.Reply(mainThread, "普通进展汇报，没有选项按钮", "", nil)
	sp.Reply("github:org/repo#9", "别的线程里的按钮不计入主会话提醒", "", []string{"合并", "关闭"})
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("non-option or non-main pending = %v, want empty", got)
	}

	// Rule ① / ②: tapping an option button or quoting (re == e.ID) resolves it,
	// even if another Calico message arrived in between.
	e1, _ := sp.Reply(mainThread, "发布说明写好了，要直接开 PR 吗？", "", []string{"直接开 PR", "先不用"})
	sp.Reply(mainThread, "顺便报个进度：分页测试跑完一半了。", "", nil)
	if got := pendingIDs(t, call); !slices.Equal(got, []string{e1.ID}) {
		t.Fatalf("pending before option click = %v, want [%s]", got, e1.ID)
	}
	if rec := call("POST", "/api/super/say", map[string]any{"text": "直接开 PR", "re": e1.ID}); rec.Code != 200 {
		t.Fatalf("say status = %d", rec.Code)
	}
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("pending after option/quote reply = %v, want empty", got)
	}

	// Rule ③ (#t17337 Rule 2 boundary): plain unquoted user messages MUST NOT
	// silently dismiss unanswered --opt cards older than 5 minutes, even when no
	// intervening Calico reply sits between them.
	e2, _ := sp.Reply(mainThread, "要重跑全量算子还是复用打分表？", "", []string{"复用打分表", "重跑算子"})
	sp.mu.Lock()
	e2.At = time.Now().Add(-6 * time.Minute)
	sp.addEntryLocked("event", mainThread, "df-check 完成了一轮", "df-check", "done")
	sp.addEntryLocked("event", mainThread, "Calico 换了一个新会话，记忆已交接，点此翻看之前的对话", "h:1", "info")
	sp.mu.Unlock()
	if got := pendingIDs(t, call); !slices.Equal(got, []string{e2.ID}) {
		t.Fatalf("pending after events = %v, want [%s]", got, e2.ID)
	}
	if rec := call("POST", "/api/super/say", map[string]any{"text": "顺便帮我查下今天线上延迟"}); rec.Code != 200 {
		t.Fatalf("say status = %d", rec.Code)
	}
	if got := pendingIDs(t, call); !slices.Equal(got, []string{e2.ID}) {
		t.Fatalf("unquoted new topic must NOT resolve >5m --opt e2, got %v", got)
	}

	// Explicit reply along the SAME reply chain (quoting a follow-up Calico note
	// that chained onto e2) resolves e2 cleanly.
	e2Follow, _ := sp.Reply(mainThread, "补充：复用打分表可省 20 分钟。", e2.ID, nil)
	if rec := call("POST", "/api/super/say", map[string]any{"text": "那就复用打分表", "re": e2Follow.ID}); rec.Code != 200 {
		t.Fatalf("say quoting chain follow-up = %d", rec.Code)
	}
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("pending after quoting follow-up on same reply chain = %v, want empty", got)
	}

	// Unrelated quote or intervening Calico reply + unquoted message keeps e3 pending.
	otherCalico, _ := sp.Reply(mainThread, "另一件事：日志清理做完了", "", nil)
	e3, _ := sp.Reply(mainThread, "旧归档目录要一并删掉吗？", "", []string{"保留归档", "直接删掉"})
	// Quoting a DIFFERENT Calico message right after e3 also must not resolve e3.
	if rec := call("POST", "/api/super/say", map[string]any{"text": "日志那块收到", "re": otherCalico.ID}); rec.Code != 200 {
		t.Fatalf("say quoting other = %d", rec.Code)
	}
	if got := pendingIDs(t, call); !slices.Equal(got, []string{e3.ID}) {
		t.Fatalf("pending after quoting another entry = %v, want [%s]", got, e3.ID)
	}
	// Now Calico speaks again before the human answers e3.
	sp.Reply(mainThread, "收到，另外回归测试也全绿了。", "", nil)
	if rec := call("POST", "/api/super/say", map[string]any{"text": "太好了，辛苦"}); rec.Code != 200 {
		t.Fatalf("plain say after intervening calico = %d", rec.Code)
	}
	if got := pendingIDs(t, call); !slices.Equal(got, []string{e3.ID}) {
		t.Fatalf("e3 should stay pending when Calico spoke in between, got %v", got)
	}

	// Two consecutive option messages in the same turn (#t17337 Rule 2): an
	// unquoted message recedes ONLY the immediately preceding <5m card (e5, still
	// clickable/quotable) while keeping earlier async cards e3 and e4 pending!
	e4, _ := sp.Reply(mainThread, "问题 A：要不要升级依赖？", "", []string{"升", "不升"})
	e5, _ := sp.Reply(mainThread, "问题 B：要不要顺手发版？", "", []string{"发版", "先不发"})
	if got := pendingIDs(t, call); !slices.Equal(got, []string{e5.ID, e4.ID, e3.ID}) {
		t.Fatalf("pending before plain reply to consecutive = %v, want [%s %s %s]", got, e5.ID, e4.ID, e3.ID)
	}
	call("POST", "/api/super/say", map[string]any{"text": "先看下另一个仓库的报错"})
	if got := pendingIDs(t, call); !slices.Equal(got, []string{e4.ID, e3.ID}) {
		t.Fatalf("unquoted message must recede only immediate e5 and keep e4, e3 pending, got %v", got)
	}
	sp.mu.Lock()
	if p := sp.findEntryLocked(e5.ID).Pick; p == nil || p.State != PickStateReceded {
		sp.mu.Unlock()
		t.Fatalf("e5.Pick = %+v, want receded", p)
	}
	sp.mu.Unlock()
	// Explicitly clicking/quoting the receded e5 still settles e5 cleanly without touching e3/e4.
	call("POST", "/api/super/say", map[string]any{"text": "先不发", "re": e5.ID})
	if got := pendingIDs(t, call); !slices.Equal(got, []string{e4.ID, e3.ID}) {
		t.Fatalf("quoting receded e5 should keep e4, e3 pending, got %v", got)
	}

	// Quoting e3 many turns later resolves e3 (Rule ②).
	call("POST", "/api/super/say", map[string]any{"text": "保留归档", "re": e3.ID})
	if got := pendingIDs(t, call); !slices.Equal(got, []string{e4.ID}) {
		t.Fatalf("quoting e3 later should leave only e4, got %v", got)
	}

	// Rule ④: dismissing e4 via POST /api/super/dismiss resolves it and is idempotent.
	if rec := call("POST", "/api/super/dismiss", map[string]any{"id": ""}); rec.Code != 400 {
		t.Fatalf("empty dismiss status = %d, want 400", rec.Code)
	}
	for range 2 {
		if rec := call("POST", "/api/super/dismiss", map[string]any{"id": e4.ID}); rec.Code != 200 {
			t.Fatalf("dismiss status = %d: %s", rec.Code, rec.Body.String())
		}
	}
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("pending after dismiss = %v, want empty", got)
	}

	// Sibling --opt cards under the same user root: quoting one card only resolves that card.
	rootRec := call("POST", "/api/super/say", map[string]any{"text": "帮我看下两件事"})
	var rootOut struct {
		Entry string `json:"entry"`
	}
	json.Unmarshal(rootRec.Body.Bytes(), &rootOut)
	sibA, _ := sp.Reply(mainThread, "第一件：要合入 PR 吗？", rootOut.Entry, []string{"合入", "暂缓"})
	sibB, _ := sp.Reply(mainThread, "第二件：要清理缓存吗？", rootOut.Entry, []string{"清理", "保留"})
	call("POST", "/api/super/say", map[string]any{"text": "合入", "re": sibA.ID})
	if got := pendingIDs(t, call); !slices.Equal(got, []string{sibB.ID}) {
		t.Fatalf("picking sibA must leave sibling sibB pending, got %v", got)
	}
	// Quoting the upstream shared thread root must NOT cascade downward to dismiss child sibB.
	call("POST", "/api/super/say", map[string]any{"text": "顺便追问一下原始背景", "re": rootOut.Entry})
	if got := pendingIDs(t, call); !slices.Equal(got, []string{sibB.ID}) {
		t.Fatalf("quoting upstream thread root must keep descendant sibB pending, got %v", got)
	}
	// Quoting sibB directly resolves sibB cleanly.
	call("POST", "/api/super/say", map[string]any{"text": "缓存先保留吧", "re": sibB.ID})
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("quoting sibB directly should resolve sibB, got %v", got)
	}
}

func TestPendingDismissPersistenceAgeAndTrimmedQuote(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{token: "tok", home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp

	// Stale unanswered option older than pendingMaxAge does not surface.
	sp.mu.Lock()
	stale := &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
		Text: "两周前的陈年问题", At: time.Now().Add(-8 * 24 * time.Hour),
		Options: []string{"继续", "算了"},
	}
	sp.st.Entries = append(sp.st.Entries, stale)
	sp.changedLocked()
	sp.mu.Unlock()

	eKeep, _ := sp.Reply(mainThread, "**标题**：看 [升级指南](https://example.com/doc) 里的 `config.yaml`，要继续吗？\n```sh\nrm -rf tmp\n```", "", []string{"继续", "取消"})
	eDismiss, _ := sp.Reply(mainThread, "要清理旧镜像吗？", "", []string{"清理", "保留"})

	// Subscribe to SSE wakeup channel to verify Dismiss broadcasts immediately.
	ch, unsub := sp.subscribe()
	defer unsub()
	sp.Dismiss(eDismiss.ID)
	select {
	case <-ch:
	default:
		t.Fatal("Dismiss did not notify subscribers")
	}

	// Reload from SQLite (simulating hub restart) without an extra periodic tick:
	// Dismiss flushes immediately, so eDismiss stays dismissed after restart.
	reloaded, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	sp2 := &Super{s: srv, db: db, dir: dir, st: reloaded, subs: map[chan struct{}]bool{}}
	srv.sup = sp2

	snap := srv.superState(t.Context())
	if len(snap.Pending) != 1 || snap.Pending[0].ID != eKeep.ID {
		t.Fatalf("pending after restart = %+v, want only %s", snap.Pending, eKeep.ID)
	}
	wantSum := "标题：看 升级指南 里的 config.yaml，要继续吗？"
	if snap.Pending[0].Summary != wantSum {
		t.Fatalf("summary = %q, want %q", snap.Pending[0].Summary, wantSum)
	}

	// Verify calicoQuoteLocked still resolves quotes for an older entry trimmed
	// from in-memory st.Entries (e.g. after scrolling back via /api/super/earlier).
	oldTarget, _ := sp2.Reply(mainThread, "很早以前的一条待确认消息", "", []string{"确认"})
	for i := 0; i < 610; i++ {
		sp2.mu.Lock()
		sp2.addEntryLocked("event", mainThread, fmt.Sprintf("worker-%d 完成了一轮", i), "w", "done")
		sp2.mu.Unlock()
	}
	sp2.flush() // saves to SQLite and trims st.Entries to 600
	sp2.mu.Lock()
	inMem := false
	for _, x := range sp2.st.Entries {
		if x.ID == oldTarget.ID {
			inMem = true
		}
	}
	q := sp2.calicoQuoteLocked(oldTarget.ID)
	sp2.mu.Unlock()
	if inMem {
		t.Fatal("expected oldTarget to be trimmed from in-memory st.Entries")
	}
	if q == nil || q.Entry != oldTarget.ID || !strings.Contains(q.Text, "很早以前") {
		t.Fatalf("calicoQuoteLocked fallback from SQLite failed: %+v", q)
	}
}

func TestReplyCheckPersistencePendingAndFourResolutions(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)

	// Non-main thread --check does not enter chat:main pending.
	if rec := call("POST", "/api/super/reply", map[string]any{
		"thread": "github:org/repo#12",
		"text":   "这条 PR 线程里的待办不进主会话提醒",
		"check":  true,
	}); rec.Code != 200 {
		t.Fatalf("reply status = %d", rec.Code)
	}
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("non-main --check pending = %v, want empty", got)
	}

	// Rule ①: --check without options enters pending; clicking「已处理」calls /api/super/dismiss.
	rec1 := call("POST", "/api/super/reply", map[string]any{
		"text":  "有 2 条需要你本人线下处理的审批待办，详见清单。",
		"check": true,
	})
	if rec1.Code != 200 {
		t.Fatalf("reply --check status = %d: %s", rec1.Code, rec1.Body.String())
	}
	var r1 struct {
		Entry string `json:"entry"`
	}
	json.Unmarshal(rec1.Body.Bytes(), &r1)
	if got := pendingIDs(t, call); !slices.Equal(got, []string{r1.Entry}) {
		t.Fatalf("pending after --check = %v, want [%s]", got, r1.Entry)
	}
	if rec := call("POST", "/api/super/dismiss", map[string]any{"id": r1.Entry}); rec.Code != 200 {
		t.Fatalf("dismiss --check status = %d", rec.Code)
	}
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("pending after dismiss = %v, want empty", got)
	}

	// Rule ②: explicit quote reply (re == e.ID) resolves --check, even across intervening Calico replies.
	cQuote, _ := sp.Reply(mainThread, "测试环境证书明天到期，请手动在控制台续签。", "", nil, true)
	sp.Reply(mainThread, "顺便说下：定时巡检照常跑完了。", "", nil)
	call("POST", "/api/super/say", map[string]any{"text": "巡检收到"})
	if got := pendingIDs(t, call); !slices.Equal(got, []string{cQuote.ID}) {
		t.Fatalf("cQuote should stay pending across intervening Calico reply, got %v", got)
	}
	call("POST", "/api/super/say", map[string]any{"text": "刚在控制台续好了", "re": cQuote.ID})
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("quoting cQuote should resolve it, got %v", got)
	}

	// Guard against false dismiss: a direct unquoted user message right after a pure --check
	// external todo (with or without worker events in between) must NOT silently clear it.
	cDirect, _ := sp.Reply(mainThread, "请手动批一下权限续期工单，批完点已处理即可。", "", nil, true)
	sp.mu.Lock()
	sp.addEntryLocked("event", mainThread, "worker-a 完成了一轮", "worker-a", "done")
	sp.mu.Unlock()
	if got := pendingIDs(t, call); !slices.Equal(got, []string{cDirect.ID}) {
		t.Fatalf("cDirect pending = %v, want [%s]", got, cDirect.ID)
	}
	call("POST", "/api/super/say", map[string]any{"text": "顺手帮我查下昨晚回归测试"})
	if got := pendingIDs(t, call); !slices.Equal(got, []string{cDirect.ID}) {
		t.Fatalf("unquoted follow-up must NOT clear pure --check todo, got %v", got)
	}
	// Explicit quote or dismiss resolves it cleanly.
	call("POST", "/api/super/say", map[string]any{"text": "工单批好了", "re": cDirect.ID})
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("explicit quote should resolve cDirect, got %v", got)
	}

	// Verify routerDoc steers plain updates away from both flags, reserves --check for
	// pure offline wrap-ups with no Calico follow-up, and routes follow-up-needed
	// offline actions (login re-test, approval continuation) to a one-tap --opt button
	// that clears the todo and wakes the router.
	for _, want := range []string{
		"FYIs: no `--opt`/`--check`",
		"`--check` (excl. `--opt`) = offline wrap-up",
		"`--check` if standalone outbound draft",
		"verify/continue",
	} {
		if !strings.Contains(routerDoc, want) {
			t.Fatalf("routerDoc missing --check/--opt follow-up guidance %q", want)
		}
	}
	// The old wording wrongly grouped manual login under silent --check or left standalone --check overly broad.
	for _, bad := range []string{
		"approving a ticket, manual login",
		"(`--check` if standalone).",
	} {
		if strings.Contains(routerDoc, bad) {
			t.Fatalf("routerDoc must not contain old overly broad --check wording %q", bad)
		}
	}

	// Persistence across SQLite saveState/loadState and /api/super/earlier, plus 7-day cutoff.
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries, &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
		Text: "八天前的陈年 --check", At: time.Now().Add(-8 * 24 * time.Hour), Check: true,
	})
	sp.changedLocked()
	sp.mu.Unlock()

	cKeep, _ := sp.Reply(mainThread, "测试环境密钥需要手动轮换。", "", nil, true)
	cIgnore, _ := sp.Reply(mainThread, "这条点 × 标为已处理。", "", nil, true)
	// Rule ④: × in pending bar calls Dismiss.
	sp.Dismiss(cIgnore.ID)
	sp.flush()

	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	srv2 := &Server{token: "test-tok", home: sp.dir, web: fstest.MapFS{}}
	sp2 := &Super{s: srv2, db: db, dir: sp.dir, st: reloaded, subs: map[chan struct{}]bool{}}
	srv2.sup = sp2

	snap := srv2.superState(t.Context())
	if len(snap.Pending) != 1 || snap.Pending[0].ID != cKeep.ID || !snap.Pending[0].Check {
		t.Fatalf("reloaded pending = %+v, want only %s (check=true)", snap.Pending, cKeep.ID)
	}
	var foundCheck bool
	for _, e := range snap.Entries {
		if e.ID == cKeep.ID && e.Check {
			foundCheck = true
		}
	}
	if !foundCheck {
		t.Fatalf("reloaded entries missing Check=true for %s", cKeep.ID)
	}

	earlierRec := call("GET", "/api/super/earlier?before="+cIgnore.ID, nil)
	var earlierOut struct {
		Entries []*Entry `json:"entries"`
	}
	if err := json.Unmarshal(earlierRec.Body.Bytes(), &earlierOut); err != nil {
		t.Fatal(err)
	}
	var earlierHasCheck bool
	for _, e := range earlierOut.Entries {
		if e.ID == cKeep.ID && e.Check {
			earlierHasCheck = true
		}
	}
	if !earlierHasCheck {
		t.Fatalf("/api/super/earlier did not preserve Check=true for %s", cKeep.ID)
	}
}

func TestLaterPersistenceUnifiedSortCapAndCompatAlias(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)

	// Validation: empty id -> 400; unknown / event / other-thread entry -> 404.
	if rec := call("POST", "/api/super/pin", map[string]any{"id": "", "pinned": true}); rec.Code != 400 {
		t.Fatalf("empty pin status = %d, want 400", rec.Code)
	}
	if rec := call("POST", "/api/super/pin", map[string]any{"id": "e999", "pinned": true}); rec.Code != 404 {
		t.Fatalf("unknown pin status = %d, want 404", rec.Code)
	}
	sp.mu.Lock()
	evEntry := sp.addEntryLocked("event", mainThread, "worker-a 完成了一轮", "worker-a", "done")
	otherThread := &Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: "github:org/repo#1", Text: "other", At: time.Now()}
	sp.st.Entries = append(sp.st.Entries, otherThread)
	// Older than 7 days: pinned bookmarks do NOT expire (unlike 24h active pending).
	oldCalico := &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
		Text: "两周前的重点参考文档",
		At:   time.Now().Add(-14 * 24 * time.Hour),
	}
	sp.st.Entries = append(sp.st.Entries, oldCalico)
	sp.changedLocked()
	sp.mu.Unlock()

	if rec := call("POST", "/api/super/pin", map[string]any{"id": evEntry.ID, "pinned": true}); rec.Code != 404 {
		t.Fatalf("event pin status = %d, want 404", rec.Code)
	}
	if rec := call("POST", "/api/super/pin", map[string]any{"id": otherThread.ID, "pinned": true}); rec.Code != 404 {
		t.Fatalf("other-thread pin status = %d, want 404", rec.Code)
	}

	// Both human and Calico messages can be pinned cleanly.
	sayRec := call("POST", "/api/super/say", map[string]any{"text": "我自己的备忘消息"})
	if sayRec.Code != 200 {
		t.Fatalf("say status = %d", sayRec.Code)
	}
	var sayOut struct {
		Entry string `json:"entry"`
	}
	json.Unmarshal(sayRec.Body.Bytes(), &sayOut)
	if rec := call("POST", "/api/super/pin", map[string]any{"id": sayOut.Entry, "pinned": true}); rec.Code != 200 {
		t.Fatalf("user-message pin status = %d, want 200", rec.Code)
	}

	// Create pending items (opt + check) plus pinnable Calico messages.
	base := time.Now().Add(-30 * time.Minute)
	optEntry, _ := sp.ReplyWithTopic(mainThread, "要现在开启夜间归档吗？", "", []string{"开启", "暂缓"}, false, nil, SourceMeta{}, false, "归档开关")
	chkEntry, _ := sp.ReplyWithTopic(mainThread, "请确认测试证书已续签。", "", nil, true, nil, SourceMeta{}, false, "证书续签")
	pinnedCalico, _ := sp.ReplyWithTopic(mainThread, "**架构结论**：见 [设计文档](https://example.com/arch) 第 3 节", "", nil, false, nil, SourceMeta{}, false, "架构设计")
	fileOnlyCalico, _ := sp.ReplyFiles(mainThread, "", "", nil, false, []string{"/tmp/demo/perf-report.pdf"})
	sp.mu.Lock()
	optEntry.At = base
	chkEntry.At = base.Add(5 * time.Minute)
	pinnedCalico.At = base.Add(10 * time.Minute)
	fileOnlyCalico.At = base.Add(15 * time.Minute)
	sp.mu.Unlock()

	ch, unsub := sp.subscribe()
	defer unsub()

	// Pin via POST /api/super/pin.
	if rec := call("POST", "/api/super/pin", map[string]any{"id": pinnedCalico.ID, "pinned": true}); rec.Code != 200 {
		t.Fatalf("pin status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := call("POST", "/api/super/pin", map[string]any{"id": fileOnlyCalico.ID, "pinned": true}); rec.Code != 200 {
		t.Fatalf("pin file-only status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := call("POST", "/api/super/pin", map[string]any{"id": oldCalico.ID, "pinned": true}); rec.Code != 200 {
		t.Fatalf("pin old status = %d", rec.Code)
	}
	// Idempotent repeat call keeps no duplicates.
	if rec := call("POST", "/api/super/pin", map[string]any{"id": pinnedCalico.ID, "pinned": true}); rec.Code != 200 {
		t.Fatalf("repeat pin status = %d", rec.Code)
	}
	select {
	case <-ch:
	default:
		t.Fatal("Pin did not notify SSE subscribers")
	}

	getSnap := func(c func(string, string, any) *httptest.ResponseRecorder) superView {
		rec := c("GET", "/api/super", nil)
		if rec.Code != 200 {
			t.Fatalf("GET /api/super = %d", rec.Code)
		}
		var s superView
		if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	snap := getSnap(call)
	gotPendIDs := make([]string, 0, len(snap.Pending))
	gotPendKinds := make([]string, 0, len(snap.Pending))
	for _, p := range snap.Pending {
		gotPendIDs = append(gotPendIDs, p.ID)
		gotPendKinds = append(gotPendKinds, p.Kind)
	}
	// Pending MUST contain ONLY opt + check; pinned messages NEVER mix into Pending!
	wantPendIDs := []string{optEntry.ID, chkEntry.ID}
	wantPendKinds := []string{"opt", "check"}
	if !slices.Equal(gotPendIDs, wantPendIDs) || !slices.Equal(gotPendKinds, wantPendKinds) {
		t.Fatalf("pending = ids:%v kinds:%v, want ids:%v kinds:%v", gotPendIDs, gotPendKinds, wantPendIDs, wantPendKinds)
	}
	// Pinned contains all 4 pinned messages (newest-pinned-first), including >7d oldCalico and user message.
	gotPinByID := map[string]PinnedItem{}
	for _, p := range snap.Pinned {
		gotPinByID[p.ID] = p
	}
	if len(snap.Pinned) != 4 || snap.Pinned[0].ID != oldCalico.ID {
		t.Fatalf("pinned = %+v, want 4 items starting with %s", snap.Pinned, oldCalico.ID)
	}
	if gotPinByID[fileOnlyCalico.ID].Summary != "perf-report.pdf" {
		t.Fatalf("file-card pin summary = %q, want perf-report.pdf", gotPinByID[fileOnlyCalico.ID].Summary)
	}
	if gotPinByID[pinnedCalico.ID].Summary != "架构结论：见 设计文档 第 3 节" || gotPinByID[pinnedCalico.ID].Topic != "架构设计" {
		t.Fatalf("pinnedCalico item = %+v", gotPinByID[pinnedCalico.ID])
	}

	// Dismissing pending and quoted follow-up MUST NOT clear pinned items.
	call("POST", "/api/super/dismiss", map[string]any{"id": fileOnlyCalico.ID})
	if rec := call("POST", "/api/super/say", map[string]any{"text": "关于架构文档第 3 节补充一下", "re": pinnedCalico.ID}); rec.Code != 200 {
		t.Fatalf("quoted follow-up status = %d", rec.Code)
	}
	snapAfter := getSnap(call)
	if len(snapAfter.Pinned) != 4 {
		t.Fatalf("dismiss/quote must not drop pinned items, got %d", len(snapAfter.Pinned))
	}

	// Push 620 newer events and flush so optEntry, chkEntry, and pinned items fall out of
	// in-memory st.Entries (trimmed to 600), then reload from SQLite herd.db.
	for i := 0; i < 620; i++ {
		sp.mu.Lock()
		sp.addEntryLocked("event", mainThread, fmt.Sprintf("worker-%d 完成了一轮", i), "w", "done")
		sp.mu.Unlock()
	}
	sp.flush()

	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range reloaded.Entries {
		if e.ID == fileOnlyCalico.ID {
			t.Fatal("expected fileOnlyCalico to be trimmed out of in-memory working window")
		}
	}
	srv2 := &Server{token: "test-tok", home: sp.dir, web: fstest.MapFS{}}
	sp2 := &Super{s: srv2, db: db, dir: sp.dir, st: reloaded, subs: map[chan struct{}]bool{}}
	srv2.sup = sp2

	snap2 := srv2.superState(t.Context())
	gotIDs2 := []string{}
	for _, p := range snap2.Pending {
		gotIDs2 = append(gotIDs2, p.ID)
	}
	if !slices.Equal(gotIDs2, []string{optEntry.ID, chkEntry.ID}) {
		t.Fatalf("reloaded + SQLite fallback pending = %v, want [%s %s]", gotIDs2, optEntry.ID, chkEntry.ID)
	}
	if len(snap2.Pinned) != 4 {
		t.Fatalf("reloaded + SQLite fallback pinned = %d, want 4", len(snap2.Pinned))
	}

	// Unpinning is idempotent.
	for range 2 {
		if err := sp2.Pin(fileOnlyCalico.ID, false); err != nil {
			t.Fatalf("unpin err = %v", err)
		}
	}
	// Verify maxPinned (200) cap keeps the newest 200 items.
	sp2.DismissAll(mainThread, nil)
	var tailWant []string
	for i := 0; i < maxPinned+5; i++ {
		e, _ := sp2.Reply(mainThread, fmt.Sprintf("pin-cap-%d", i), "", nil)
		if err := sp2.Pin(e.ID, true); err != nil {
			t.Fatalf("pin cap %d: %v", i, err)
		}
		tailWant = append(tailWant, e.ID)
	}
	tailWant = tailWant[len(tailWant)-maxPinned:]
	snapCap := srv2.superState(t.Context())
	if len(snapCap.Pinned) != maxPinned {
		t.Fatalf("pinned cap len = %d, want %d", len(snapCap.Pinned), maxPinned)
	}
	if len(snapCap.Pending) != 0 {
		t.Fatalf("pinned items must never enter pending, got %d", len(snapCap.Pending))
	}
	// Newest-first ordering: snapCap.Pinned[0] is newest (tailWant[maxPinned-1]), last is tailWant[0].
	if snapCap.Pinned[0].ID != tailWant[maxPinned-1] || snapCap.Pinned[maxPinned-1].ID != tailWant[0] {
		t.Fatalf("pinned cap bounds = [%s .. %s], want [%s .. %s]",
			snapCap.Pinned[0].ID, snapCap.Pinned[maxPinned-1].ID, tailWant[maxPinned-1], tailWant[0])
	}
}

func TestLegacyLaterOneTimeMigrationToPinned(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	now := time.Now()
	st := defaultState(dir)
	add := func(e *Entry) *Entry {
		e.ID = st.nextID("e")
		e.Thread = mainThread
		st.Entries = append(st.Entries, e)
		return e
	}
	openOpt := add(&Entry{
		Role: "calico", Text: "尚未拍板的选项", Options: []string{"推进", "暂缓"}, At: now.Add(-3 * time.Hour),
	})
	userMsg := add(&Entry{
		Role: "user", Text: "人类发的消息", At: now.Add(-2 * time.Hour),
	})
	oldCalico := add(&Entry{
		Role: "calico", Text: "十天前标记的旧报告", At: now.Add(-10 * 24 * time.Hour),
	})
	freshCalico := add(&Entry{
		Role: "calico", Text: "两天前标记的重点结论", At: now.Add(-48 * time.Hour),
	})

	if err := saveState(db, st, nil); err != nil {
		t.Fatal(err)
	}
	// Simulate DB upgrading from v0.3.36 dev-239a1d1: kv.pinned has userMsg, kv.later has oldCalico + freshCalico.
	existingPinned, _ := json.Marshal([]string{userMsg.ID})
	legacyLater, _ := json.Marshal([]string{oldCalico.ID, freshCalico.ID, userMsg.ID})
	if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES('pinned',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, string(existingPinned)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES('later',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, string(legacyLater)); err != nil {
		t.Fatal(err)
	}

	// First load losslessly merges kv.later into st.Pinned (deduped) and removes kv.later.
	migrated, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(migrated.Pinned, []string{userMsg.ID, oldCalico.ID, freshCalico.ID}) {
		t.Fatalf("migrated.Pinned = %v, want [%s %s %s]", migrated.Pinned, userMsg.ID, oldCalico.ID, freshCalico.ID)
	}

	srv := &Server{token: "tok", home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, db: db, dir: dir, st: migrated, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	snap := srv.superState(t.Context())
	// Pending has ONLY openOpt; all 3 migrated items live cleanly in snap.Pinned!
	if len(snap.Pending) != 1 || snap.Pending[0].ID != openOpt.ID || snap.Pending[0].Kind != "opt" {
		t.Fatalf("post-migration pending = %+v, want [opt:%s]", snap.Pending, openOpt.ID)
	}
	if len(snap.Pinned) != 3 {
		t.Fatalf("post-migration pinned = %+v, want 3 items", snap.Pinned)
	}

	// Unpinning freshCalico and reloading must NOT re-migrate deleted kv.later.
	if err := sp.Pin(freshCalico.ID, false); err != nil {
		t.Fatal(err)
	}
	reloaded2, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(reloaded2.Pinned, freshCalico.ID) {
		t.Fatalf("deleted kv.later must not re-migrate after unpin: reloaded2.Pinned=%v", reloaded2.Pinned)
	}
}

func TestPendingBeyond600WindowP1PersistenceAndExpiry(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)

	now := time.Now()
	optOld, _ := sp.ReplyWithTopic(mainThread, "跨 600 条窗口的 24h 内拍板卡", "", []string{"执行", "延后"}, false, nil, SourceMeta{}, false, "窗口外拍板")
	chkOld, _ := sp.ReplyWithTopic(mainThread, "跨 600 条窗口的线下待办", "", nil, true, nil, SourceMeta{}, false, "窗口外待办")
	optChain, _ := sp.Reply(mainThread, "会被回复链关闭的拍板卡", "", []string{"继续", "停止"})
	optChainFollow, _ := sp.Reply(mainThread, "补充说明：按方案一即可。", optChain.ID, nil)
	optStale26h, _ := sp.Reply(mainThread, "超过 24 小时的陈旧拍板卡", "", []string{"推进", "忽略"})
	expiredOpt, _ := sp.Reply(mainThread, "超过七天的拍板卡", "", []string{"是", "否"})

	// Resolve optChain via reply chain before pushing 650 entries.
	if rec := call("POST", "/api/super/say", map[string]any{"text": "按方案一推进", "re": optChainFollow.ID}); rec.Code != 200 {
		t.Fatalf("reply-chain resolve status = %d", rec.Code)
	}
	// Also create a recent (<24h) opt card directly replied to in SQLite, then intentionally
	// force its ID into kv.pending_ids to verify loadState prunes already-replied SQLite cards!
	optDirectReplied, _ := sp.Reply(mainThread, "已回复但残留 pending_ids 的拍板卡", "", []string{"好", "不用"})
	if rec := call("POST", "/api/super/say", map[string]any{"text": "已按方案处理", "re": optDirectReplied.ID}); rec.Code != 200 {
		t.Fatalf("direct reply resolve status = %d", rec.Code)
	}

	sp.mu.Lock()
	optOld.At = now.Add(-18 * time.Hour)
	chkOld.At = now.Add(-12 * time.Hour)
	optDirectReplied.At = now.Add(-6 * time.Hour)
	optStale26h.At = now.Add(-26 * time.Hour)
	expiredOpt.At = now.Add(-8 * 24 * time.Hour)
	// Intentionally re-inject optDirectReplied & optStale26h into PendingIDs to simulate dirty pre-fix DB.
	sp.trackPendingLocked(optDirectReplied.ID)
	sp.trackPendingLocked(optStale26h.ID)
	sp.changedLocked()
	sp.mu.Unlock()

	// Push 650 newer entries so ALL cards above fall past the 600-entry memory window.
	for i := 0; i < 650; i++ {
		sp.mu.Lock()
		sp.addEntryLocked("event", mainThread, fmt.Sprintf("bg-event-%d", i), "w", "done")
		sp.mu.Unlock()
	}
	sp.flush()

	// Simulate Hub restart from SQLite.
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range reloaded.Entries {
		if e.ID == optOld.ID || e.ID == chkOld.ID || e.ID == optChain.ID || e.ID == optDirectReplied.ID {
			t.Fatalf("expected %s to be trimmed beyond 600-entry memory window", e.ID)
		}
	}
	if slices.Contains(reloaded.PendingIDs, optStale26h.ID) || slices.Contains(reloaded.PendingIDs, optDirectReplied.ID) || slices.Contains(reloaded.PendingIDs, expiredOpt.ID) {
		t.Fatalf("loadState must prune >24h and SQLite-replied ids from PendingIDs, got %v", reloaded.PendingIDs)
	}
	srv2 := &Server{token: "test-tok", home: sp.dir, web: fstest.MapFS{}}
	sp2 := &Super{s: srv2, db: db, dir: sp.dir, st: reloaded, subs: map[chan struct{}]bool{}}
	srv2.sup = sp2
	mux2 := http.NewServeMux()
	srv2.superRoutes(mux2)
	call2 := func(method, path string, body any) *httptest.ResponseRecorder {
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux2.ServeHTTP(rec, req)
		return rec
	}

	// Only <24h unanswered optOld (opt) and chkOld (check) remain; >24h optStale26h & expiredOpt faded,
	// and optChain / optDirectReplied did NOT resurrect after rolling off the 600-entry window!
	snap := srv2.superState(t.Context())
	if len(snap.Pending) != 2 ||
		snap.Pending[0].ID != optOld.ID || snap.Pending[0].Kind != "opt" || snap.Pending[0].Topic != "窗口外拍板" ||
		snap.Pending[1].ID != chkOld.ID || snap.Pending[1].Kind != "check" || snap.Pending[1].Topic != "窗口外待办" {
		t.Fatalf("off-window pending after reload = %+v, want [opt:%s, check:%s]", snap.Pending, optOld.ID, chkOld.ID)
	}

	// Tapping an option on off-window optOld settles it durably in SQLite (survives restart).
	if rec := call2("POST", "/api/super/say", map[string]any{"text": "执行", "re": optOld.ID, "pick": true}); rec.Code != 200 {
		t.Fatalf("pick off-window opt status = %d: %s", rec.Code, rec.Body.String())
	}
	// Dismissing off-window chkOld settles it durably too.
	if rec := call2("POST", "/api/super/dismiss", map[string]any{"id": chkOld.ID}); rec.Code != 200 {
		t.Fatalf("dismiss off-window check status = %d", rec.Code)
	}
	sp2.flush()

	reloaded3, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	srv3 := &Server{token: "test-tok", home: sp.dir, web: fstest.MapFS{}}
	sp3 := &Super{s: srv3, db: db, dir: sp.dir, st: reloaded3, subs: map[chan struct{}]bool{}}
	srv3.sup = sp3
	if snap3 := srv3.superState(t.Context()); len(snap3.Pending) != 0 {
		t.Fatalf("pending after resolving off-window items = %+v, want empty", snap3.Pending)
	}
	persistedOpt := loadEntryByID(db, optOld.ID)
	if persistedOpt == nil || persistedOpt.Pick == nil || persistedOpt.Pick.State != "picked" || persistedOpt.Pick.Text != "执行" {
		t.Fatalf("off-window picked entry not durably updated in SQLite: %+v", persistedOpt)
	}

	// Verify one-time bootstrap recovers ONLY <24h unanswered off-window --opt when kv.pending_ids is absent
	// (never resurrecting >24h stale or SQLite-replied historical cards!).
	optBoot, _ := sp3.Reply(mainThread, "升级前已掉出 600 窗口的 24h 内待办", "", []string{"保留", "关闭"})
	for i := 0; i < 620; i++ {
		sp3.mu.Lock()
		sp3.addEntryLocked("event", mainThread, fmt.Sprintf("boot-ev-%d", i), "w", "done")
		sp3.mu.Unlock()
	}
	sp3.flush()
	if _, err := db.Exec(`DELETE FROM kv WHERE k = 'pending_ids'`); err != nil {
		t.Fatal(err)
	}
	reloadedBoot, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	srvBoot := &Server{token: "test-tok", home: sp.dir, web: fstest.MapFS{}}
	spBoot := &Super{s: srvBoot, db: db, dir: sp.dir, st: reloadedBoot, subs: map[chan struct{}]bool{}}
	srvBoot.sup = spBoot
	snapBoot := srvBoot.superState(t.Context())
	if len(snapBoot.Pending) != 1 || snapBoot.Pending[0].ID != optBoot.ID {
		t.Fatalf("bootstrap off-window pending = %+v, want [%s]", snapBoot.Pending, optBoot.ID)
	}
}

func TestBriefingFormatAndStaleFollow24hTo7d(t *testing.T) {
	t.Parallel()
	// 1) formatPendingSignalLine reports opt/check pending cards concisely.
	if got := formatPendingSignalLine([]PendingItem{{ID: "e1", Kind: "opt"}}); !strings.Contains(got, "待拍板/待确认卡片（1 项：e1）") {
		t.Fatalf("opt-only signal line = %q", got)
	}
	both := formatPendingSignalLine([]PendingItem{{ID: "e1", Kind: "opt"}, {ID: "e2", Kind: "check"}})
	if !strings.Contains(both, "待拍板/待确认卡片（2 项：e1、e2）") {
		t.Fatalf("opt+check signal line = %q", both)
	}

	// 2) evalStaleFollowGate skips pinned items, while still catching 24h..7d unanswered --opt
	//    cards even though active UI pending (24h TTL) has already faded them out.
	sp, _, _ := newPendingTestEnv(t)
	now := time.Now()
	pinnedOld, _ := sp.Reply(mainThread, "两天前钉住的长报告", "", nil)
	sp.mu.Lock()
	pinnedOld.At = now.Add(-36 * time.Hour)
	sp.mu.Unlock()
	if err := sp.Pin(pinnedOld.ID, true); err != nil {
		t.Fatal(err)
	}
	sig := sp.evalStaleFollowGate(now)
	if sig.Fired {
		t.Fatalf("stale-follow must skip >24h pinned items, got fired=%v summary=%v", sig.Fired, sig.Summary)
	}

	opt36h, _ := sp.Reply(mainThread, "36 小时前的未拍板决定", "", []string{"上线", "推迟"})
	sp.mu.Lock()
	opt36h.At = now.Add(-36 * time.Hour)
	activeNow := sp.pendingForThreadLocked(mainThread, now)
	sp.mu.Unlock()
	if len(activeNow) != 0 {
		t.Fatalf("36h opt must auto-fade out of active 24h pending, got %+v", activeNow)
	}
	sig2 := sp.evalStaleFollowGate(now)
	if !sig2.Fired {
		t.Fatalf("stale-follow gate should still catch 36h unanswered opt, got %+v", sig2)
	}
}

func TestStaleFollowIncludesUnansweredCardsOutsideWorkingSet(t *testing.T) {
	t.Parallel()
	sp, db, _ := newPendingTestEnv(t)
	now := time.Now().Truncate(time.Second)
	add := func(role, thread, text string, age time.Duration, re *Quote, opts []string, check bool) *Entry {
		e := sp.addEntryReplyLocked(role, thread, text, "", "", re, opts, check)
		e.At = now.Add(-age)
		return e
	}
	sp.mu.Lock()
	opt := add("calico", "", "旧选项", 6*24*time.Hour, nil, []string{"执行", "暂缓"}, false)
	check := add("calico", mainThread, "旧确认", 36*time.Hour, nil, nil, true)
	atDay := add("calico", mainThread, "一天边界", 24*time.Hour, nil, nil, true)
	atWeek := add("calico", mainThread, "七天边界", 7*24*time.Hour, nil, nil, true)
	tooOld := add("calico", mainThread, "已超出七天", 7*24*time.Hour+time.Second, nil, nil, true)
	fresh := add("calico", mainThread, "不到一天", 24*time.Hour-time.Second, nil, nil, true)
	other := add("calico", "chat:other", "其他会话", 30*time.Hour, nil, nil, true)
	handled := add("calico", mainThread, "已处理", 49*time.Hour, nil, nil, true)
	answered := add("calico", mainThread, "已文字回复", 48*time.Hour, nil, []string{"继续", "暂停"}, false)
	related := add("calico", mainThread, "引用链中间条目", 47*time.Hour, &Quote{Entry: answered.ID}, nil, false)
	add("user", mainThread, "答复同一条链", 2*time.Hour, &Quote{Entry: related.ID}, nil, false)
	sp.mu.Unlock()
	sp.Dismiss(handled.ID)
	sp.mu.Lock()
	for i := 0; i < 605; i++ {
		add("user", mainThread, "后续消息", time.Hour, nil, nil, false)
	}
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range reloaded.Entries {
		if e.ID == opt.ID || e.ID == check.ID || e.ID == answered.ID {
			t.Fatalf("fixture entry %s did not roll out of memory", e.ID)
		}
	}
	if slices.Contains(reloaded.PendingIDs, opt.ID) || slices.Contains(reloaded.PendingIDs, check.ID) {
		t.Fatalf("reloaded 24h pending IDs included stale cards: %v", reloaded.PendingIDs)
	}
	restarted := &Super{db: db, dir: sp.dir, st: reloaded}
	var ids []string
	for _, item := range restarted.pendingWithin7Days(now) {
		ids = append(ids, item.ID)
	}
	if want := []string{opt.ID, fresh.ID, atDay.ID, check.ID, atWeek.ID}; !slices.Equal(ids, want) {
		t.Fatalf("seven-day pending context = %v, want %v", ids, want)
	}
	sig := restarted.evalStaleFollowGate(now)
	line := strings.Join(sig.Summary, "\n")
	if !sig.Fired || !strings.Contains(line, "超 24h 待拍板/待确认（4 项）") || !strings.Contains(line, fresh.Text) {
		t.Fatalf("stale follow summary = %+v", sig)
	}
	for _, e := range []*Entry{tooOld, other, handled, answered} {
		if strings.Contains(line, e.Text) {
			t.Fatalf("stale follow included %s: %s", e.ID, line)
		}
	}
}

func TestPendingPriorityAndCheck24hFadeout(t *testing.T) {
	t.Parallel()
	// End-to-end HTTP API + SQLite persistence + opt > check priority + 24h check fadeout.
	sp, db, call := newPendingTestEnv(t)
	now := time.Now()

	// Create: 3 opts, 1 fresh check (6h), 1 stale check (25h), 1 pinned (48h).
	rOpt1 := call("POST", "/api/super/reply", map[string]any{
		"text": "正式发版合并上线？", "topic": "正式发版", "options": []string{"上线", "再等等"},
	})
	if rOpt1.Code != 200 {
		t.Fatalf("reply opt1 = %d: %s", rOpt1.Code, rOpt1.Body.String())
	}
	var opt1Resp struct{ Entry string }
	_ = json.Unmarshal(rOpt1.Body.Bytes(), &opt1Resp)

	rOpt2 := call("POST", "/api/super/reply", map[string]any{
		"text": "去重阈值定 0.85 还是 0.9？", "topic": "语料去重", "options": []string{"0.85", "0.9"},
	})
	if rOpt2.Code != 200 {
		t.Fatalf("reply opt2 = %d: %s", rOpt2.Code, rOpt2.Body.String())
	}
	var opt2Resp struct{ Entry string }
	_ = json.Unmarshal(rOpt2.Body.Bytes(), &opt2Resp)

	chkFresh, _ := sp.Reply(mainThread, "6 小时前的待办确认", "", nil, true)
	chkStale, _ := sp.Reply(mainThread, "25 小时前的过期 check 待办", "", nil, true)
	pinnedEnt, _ := sp.Reply(mainThread, "48 小时前钉住的报告", "", nil)
	if err := sp.Pin(pinnedEnt.ID, true); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	for _, e := range sp.st.Entries {
		switch e.ID {
		case chkFresh.ID:
			e.At = now.Add(-6 * time.Hour)
		case chkStale.ID:
			e.At = now.Add(-25 * time.Hour)
		case pinnedEnt.ID:
			e.At = now.Add(-48 * time.Hour)
		}
	}
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	// Verify /api/super pending:
	// - chkStale (>24h) faded out of pending, but remains in entries!
	// - pinnedEnt stays in snap.Pinned and NEVER enters snap.Pending!
	// - Priority: opt (newest first) > check (chkFresh).
	snapRec := call("GET", "/api/super", nil)
	var snap superView
	if err := json.Unmarshal(snapRec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	var sawStaleInEntries bool
	for _, e := range snap.Entries {
		if e.ID == chkStale.ID {
			sawStaleInEntries = true
		}
	}
	if !sawStaleInEntries {
		t.Fatalf("25h check entry %s must remain in chat entries after fading out of pending", chkStale.ID)
	}
	pendByID := map[string]PendingItem{}
	pendOrder := make([]string, 0, len(snap.Pending))
	for _, p := range snap.Pending {
		pendByID[p.ID] = p
		pendOrder = append(pendOrder, p.ID)
	}
	if _, ok := pendByID[chkStale.ID]; ok {
		t.Fatalf("25h --check %s must auto-fade from pending queue", chkStale.ID)
	}
	if _, ok := pendByID[chkFresh.ID]; !ok {
		t.Fatalf("6h --check %s must stay in pending queue", chkFresh.ID)
	}
	if _, ok := pendByID[pinnedEnt.ID]; ok {
		t.Fatalf("pinned %s must NOT appear in pending queue", pinnedEnt.ID)
	}
	if len(snap.Pinned) != 1 || snap.Pinned[0].ID != pinnedEnt.ID {
		t.Fatalf("pinned = %+v, want [%s]", snap.Pinned, pinnedEnt.ID)
	}
	idxOpt1 := slices.Index(pendOrder, opt1Resp.Entry)
	idxOpt2 := slices.Index(pendOrder, opt2Resp.Entry)
	idxChk := slices.Index(pendOrder, chkFresh.ID)
	if !(idxOpt2 >= 0 && idxOpt2 < idxOpt1 && idxOpt1 < idxChk) {
		t.Fatalf("unexpected priority order = %v (opt2=%d opt1=%d chk=%d)",
			pendOrder, idxOpt2, idxOpt1, idxChk)
	}

	// Picking an option persists Pick across SQLite reload and clears pending.
	if rec := call("POST", "/api/super/say", map[string]any{"re": opt2Resp.Entry, "pick": true, "text": "0.85"}); rec.Code != 200 {
		t.Fatalf("pick opt2 status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := pendingIDs(t, call); slices.Contains(got, opt2Resp.Entry) {
		t.Fatalf("picked opt2 should be cleared from pending; remaining=%v", got)
	}
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	var sawOpt2Persisted bool
	for _, e := range reloaded.Entries {
		if e.ID == opt2Resp.Entry && e.Pick != nil && e.Pick.State == "picked" && e.Pick.Text == "0.85" {
			sawOpt2Persisted = true
		}
	}
	if !sawOpt2Persisted {
		t.Fatalf("reloaded entries missing persisted pick for %s", opt2Resp.Entry)
	}
}

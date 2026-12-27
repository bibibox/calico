package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestSmartPendingRule1QuotedReplySettlesOptAndCheck(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)

	// 1) Quoted reply via `re` settles a pending --opt card immediately.
	opt1, _ := sp.Reply(mainThread, "要不要现在合入 PR？", "", []string{"立即合入", "稍后再说"})
	ch, unsub := sp.subscribe()
	defer unsub()

	rec := call("POST", "/api/super/say", map[string]any{
		"text": "等 CI 跑完再合",
		"re":   opt1.ID,
	})
	if rec.Code != 200 {
		t.Fatalf("say with re status = %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case <-ch:
	default:
		t.Fatal("quoted reply did not wake SSE subscriber")
	}
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("pending after quoted reply to --opt = %v, want empty", got)
	}
	sp.mu.Lock()
	eOpt1 := sp.findEntryLocked(opt1.ID)
	opt1Dismissed := sp.st.Dismissed[opt1.ID]
	sp.mu.Unlock()
	if eOpt1 == nil || eOpt1.Pick == nil || eOpt1.Pick.State != "custom" || eOpt1.Pick.Text != "等 CI 跑完再合" {
		t.Fatalf("opt1.Pick = %+v, want state=custom", eOpt1)
	}
	if !opt1Dismissed {
		t.Fatal("expected opt1 to be recorded in Dismissed")
	}

	// 2) Quoted reply via `reply_to` alias settles a pending --check card.
	chk1, _ := sp.Reply(mainThread, "测试环境证书明天到期，请手动续签。", "", nil, true)
	if got := pendingIDs(t, call); !slices.Equal(got, []string{chk1.ID}) {
		t.Fatalf("pending before reply_to --check = %v, want [%s]", got, chk1.ID)
	}
	recChk := call("POST", "/api/super/say", map[string]any{
		"text":     "刚在控制台续好了",
		"reply_to": chk1.ID,
	})
	if recChk.Code != 200 {
		t.Fatalf("say with reply_to status = %d: %s", recChk.Code, recChk.Body.String())
	}
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("pending after reply_to --check = %v, want empty", got)
	}
	sp.mu.Lock()
	eChk1 := sp.findEntryLocked(chk1.ID)
	chk1Dismissed := sp.st.Dismissed[chk1.ID]
	sp.mu.Unlock()
	if eChk1 == nil || eChk1.Pick == nil || eChk1.Pick.State != "custom" || eChk1.Pick.Text != "刚在控制台续好了" {
		t.Fatalf("chk1.Pick = %+v, want state=custom", eChk1)
	}
	if !chk1Dismissed {
		t.Fatal("expected chk1 to be recorded in Dismissed")
	}

	// 3) Quoting an unrelated Calico message leaves other pending cards untouched.
	plain, _ := sp.Reply(mainThread, "顺便说下，日志清理完了。", "", nil)
	optKeep, _ := sp.Reply(mainThread, "旧缓存目录要删吗？", "", []string{"删掉", "保留"})
	if rec := call("POST", "/api/super/say", map[string]any{"text": "日志收到", "re": plain.ID}); rec.Code != 200 {
		t.Fatalf("quote unrelated status = %d", rec.Code)
	}
	if got := pendingIDs(t, call); !slices.Equal(got, []string{optKeep.ID}) {
		t.Fatalf("quoting unrelated entry must keep optKeep pending, got %v", got)
	}

	// 4) Reload from SQLite: both settled cards remain resolved.
	sp.flush()
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	srv2 := &Server{token: "test-tok", home: sp.dir, web: fstest.MapFS{}}
	sp2 := &Super{s: srv2, db: db, dir: sp.dir, st: reloaded, subs: map[chan struct{}]bool{}}
	srv2.sup = sp2
	snap := srv2.superState(t.Context())
	if len(snap.Pending) != 1 || snap.Pending[0].ID != optKeep.ID {
		t.Fatalf("reloaded pending = %+v, want only %s", snap.Pending, optKeep.ID)
	}
}

func TestCardAnsweredInWordsStillTakesAnOption(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)
	say := func(want int, id, text string, pick bool) {
		t.Helper()
		rec := call("POST", "/api/super/say", map[string]any{"text": text, "re": id, "pick": pick, "in_place": !pick})
		if rec.Code != want || (want == http.StatusConflict && !strings.Contains(rec.Body.String(), `"code":"card_already_resolved"`)) {
			t.Fatalf("say %q to %s = %d %s, want %d", text, id, rec.Code, rec.Body.String(), want)
		}
	}

	card, _ := sp.Reply(mainThread, "要不要切到方案 A？", "", []string{"方案 A", "方案 B"})
	say(http.StatusOK, card.ID, "等一下，先问个细节", false)
	again, _ := sp.Reply(mainThread, "那生产环境呢，也用方案 A？", "", []string{"方案 A", "方案 B"})
	sp.mu.Lock()
	triggers := len(sp.st.Triggers)
	sp.mu.Unlock()
	say(http.StatusOK, card.ID, "方案 A", true)
	if got := pendingIDs(t, call); !slices.Equal(got, []string{again.ID}) {
		t.Fatalf("pending = %v, want the question asked since, %s", got, again.ID)
	}
	sp.mu.Lock()
	added := sp.st.Triggers[triggers:]
	sp.mu.Unlock()
	if len(added) != 1 || !strings.Contains(added[0].Text, `picked option "方案 A"`) || added[0].ApprovalToken != "" {
		t.Fatalf("pick queued %+v, want one plain pick", added)
	}
	say(http.StatusConflict, card.ID, "方案 B", true) // picked, it is settled

	dismissed, _ := sp.Reply(mainThread, "忽略这张？", "", []string{"是", "否"})
	if rec := call("POST", "/api/super/dismiss", map[string]any{"id": dismissed.ID}); rec.Code != http.StatusOK {
		t.Fatalf("dismiss = %d %s", rec.Code, rec.Body.String())
	}
	say(http.StatusConflict, dismissed.ID, "是", true)

	superseded, _ := sp.Reply(mainThread, "旧选项", "", []string{"继续", "取消"})
	sp.mu.Lock()
	sp.markSupersededLocked(sp.findEntryLocked(superseded.ID), "e999", time.Now())
	sp.mu.Unlock()
	say(http.StatusConflict, superseded.ID, "继续", true)

	// Words revoke an external approval for good, on its card and on one that asks about it.
	rec := call("POST", "/api/super/reply", map[string]any{
		"text": "确认外发草稿？", "options": []string{"确认发送", "取消"},
		"approval_action": approvalActionFeishuReply, "approval_target": "chat:demo",
	})
	var approval struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &approval); err != nil || approval.Entry == "" {
		t.Fatalf("approval card = %d %s", rec.Code, rec.Body.String())
	}
	child, _ := sp.Reply(mainThread, "这份草稿现在就发吗？", approval.Entry, []string{"现在发", "晚点发"})
	for id, option := range map[string]string{child.ID: "现在发", approval.Entry: "确认发送"} {
		say(http.StatusOK, id, "先改一句话", false)
		say(http.StatusConflict, id, option, true)
	}
	sp.mu.Lock()
	sp.findEntryLocked(approval.Entry).ApprovalAction = "" // the scope known from its token alone
	sp.mu.Unlock()
	say(http.StatusConflict, approval.Entry, "确认发送", true)
	sp.mu.Lock()
	tok := sp.findApprovalByEntryLocked(approval.Entry)
	sp.mu.Unlock()
	if tok == nil || tok.Status != approvalStatusRevoked {
		t.Fatalf("approval after a refused pick = %+v, want revoked", tok)
	}

	// What a restart reads back.
	st, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range st.Entries {
		if e.ID == card.ID && (e.Pick == nil || e.Pick.State != "picked" || e.Pick.Text != "方案 A" || st.Dismissed[e.ID]) {
			t.Fatalf("reloaded pick = %+v, dismissed = %v", e.Pick, st.Dismissed[e.ID])
		}
	}
}

func TestSmartPendingQuoteUpstreamDoesNotClearDescendantPending(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)

	sayRe := func(text, reID string) string {
		t.Helper()
		payload := map[string]any{"text": text}
		if reID != "" {
			payload["re"] = reID
		}
		rec := call("POST", "/api/super/say", payload)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/super/say(%q, re=%q) = %d: %s", text, reID, rec.Code, rec.Body.String())
		}
		var out struct {
			Entry string `json:"entry"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Entry
	}

	// Build a multi-hop reply chain under a named topic:
	//   ancRoot (plain, topic "数据回填")
	//     <- ancUser (user, re=ancRoot)
	//       <- descOpt (calico --opt, re=ancUser, topic "数据回填")
	//         <- descNote (calico plain, re=descOpt, topic "数据回填")
	//           <- descCheck (calico --check, re=descNote, topic "数据回填")
	ancRoot, _ := sp.ReplyWithTopic(mainThread, "前置分析：已定位到缓存命中缺口。", "", nil, false, nil, SourceMeta{}, false, "数据回填")
	ancUser := sayRe("那接下来怎么推进？", ancRoot.ID)
	descOpt, _ := sp.ReplyWithTopic(mainThread, "第一步先做全量只读摸底，现在开跑吗？", ancUser, []string{"立刻开跑", "先小样本", "暂缓"}, false, nil, SourceMeta{}, false, "数据回填")
	descNote, _ := sp.ReplyWithTopic(mainThread, "补充：只读摸底预计耗时 10 分钟。", descOpt.ID, nil, false, nil, SourceMeta{}, false, "数据回填")
	descCheck, _ := sp.ReplyWithTopic(mainThread, "请线下确认归档开关已打开。", descNote.ID, nil, true, nil, SourceMeta{}, false, "数据回填")

	if got := pendingIDs(t, call); !slices.Equal(got, []string{descOpt.ID, descCheck.ID}) {
		t.Fatalf("initial pending = %v, want [%s %s]", got, descOpt.ID, descCheck.ID)
	}

	// 1) User quotes UPSTREAM grandparent ancRoot to ask a clarifying side-question:
	//    must NOT dismiss or hide later descendants descOpt or descCheck!
	sideQ := sayRe("刚才说的缓存缺口是按全局维度算的吗？", ancRoot.ID)
	if got := pendingIDs(t, call); !slices.Equal(got, []string{descOpt.ID, descCheck.ID}) {
		t.Fatalf("quoting upstream ancRoot must keep descendants pending, got %v", got)
	}
	sp.mu.Lock()
	if sp.st.Dismissed[descOpt.ID] || sp.st.Dismissed[descCheck.ID] {
		sp.mu.Unlock()
		t.Fatalf("quoting upstream ancRoot must NOT mark descendants dismissed: opt=%v check=%v",
			sp.st.Dismissed[descOpt.ID], sp.st.Dismissed[descCheck.ID])
	}
	if sp.findEntryLocked(descOpt.ID).Pick != nil {
		sp.mu.Unlock()
		t.Fatalf("descOpt.Pick must stay nil after quoting upstream ancRoot")
	}
	sp.mu.Unlock()

	// Even when Calico answers that upstream side-question under the SAME topic,
	// descOpt and descCheck must remain pending (neither dismissed nor receded)!
	sp.ReplyWithTopic(mainThread, "是的，按全局维度统计。", sideQ, nil, false, nil, SourceMeta{}, false, "数据回填")
	if got := pendingIDs(t, call); !slices.Equal(got, []string{descOpt.ID, descCheck.ID}) {
		t.Fatalf("Calico reply to upstream side-question must keep descendants pending, got %v", got)
	}

	// 2) User quotes direct parent ancUser of descOpt: STILL upstream of descOpt & descCheck,
	//    so neither descendant may be cleared!
	sayRe("顺便补充下，我们只要最近一周的数据。", ancUser)
	if got := pendingIDs(t, call); !slices.Equal(got, []string{descOpt.ID, descCheck.ID}) {
		t.Fatalf("quoting parent ancUser must keep descendants pending, got %v", got)
	}

	// 3) Reload from SQLite (loadState): descendants must STILL stay active and unpruned!
	sp.flush()
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	srv2 := &Server{token: "test-tok", home: sp.dir, web: fstest.MapFS{}}
	sp2 := &Super{s: srv2, db: db, dir: sp.dir, st: reloaded, subs: map[chan struct{}]bool{}}
	srv2.sup = sp2
	snap2 := srv2.superState(t.Context())
	var reloadedIDs []string
	for _, p := range snap2.Pending {
		reloadedIDs = append(reloadedIDs, p.ID)
	}
	if !slices.Equal(reloadedIDs, []string{descOpt.ID, descCheck.ID}) {
		t.Fatalf("reloaded pending after upstream quotes = %v, want [%s %s]", reloadedIDs, descOpt.ID, descCheck.ID)
	}

	// 4) Quoting descNote (a child of descOpt, parent of descCheck) MUST resolve its
	//    ancestor descOpt while STILL leaving its later descendant descCheck pending!
	sayRe("10 分钟可以接受，按方案开跑吧。", descNote.ID)
	if got := pendingIDs(t, call); !slices.Equal(got, []string{descCheck.ID}) {
		t.Fatalf("quoting mid-chain descNote must close ancestor descOpt and keep descendant descCheck, got %v", got)
	}
	sp.mu.Lock()
	if !sp.st.Dismissed[descOpt.ID] || sp.st.Dismissed[descCheck.ID] {
		sp.mu.Unlock()
		t.Fatalf("after quoting descNote: want descOpt dismissed=true, descCheck dismissed=false; got %v/%v",
			sp.st.Dismissed[descOpt.ID], sp.st.Dismissed[descCheck.ID])
	}
	sp.mu.Unlock()

	// 5) Quoting descCheck directly (or a child of descCheck) resolves descCheck cleanly.
	chkFollow, _ := sp.ReplyWithTopic(mainThread, "开关在后台配置页第二行。", descCheck.ID, nil, false, nil, SourceMeta{}, false, "数据回填")
	sayRe("已经在后台打开了。", chkFollow.ID)
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("quoting descendant follow-up of descCheck should resolve descCheck, got %v", got)
	}

	// 6) Verify multi-ancestor resolution: quoting a leaf closes BOTH quoted pending
	//    card and its ancestor pending card, while keeping an unrelated later descendant
	//    of an ancestor untouched if quoted higher up.
	grandOpt, _ := sp.Reply(mainThread, "祖先问题：要开启压缩吗？", "", []string{"开启", "关闭"})
	midOpt, _ := sp.Reply(mainThread, "子问题：压缩级别选几？", grandOpt.ID, []string{"快速", "高压缩"})
	leafOpt, _ := sp.Reply(mainThread, "孙问题：顺手清理旧缓存吗？", midOpt.ID, []string{"清理", "保留"})

	// Quoting grandOpt directly resolves ONLY grandOpt; midOpt and leafOpt stay pending!
	sayRe("先开启压缩", grandOpt.ID)
	if got := pendingIDs(t, call); !slices.Equal(got, []string{leafOpt.ID, midOpt.ID}) {
		t.Fatalf("quoting grandOpt must leave descendants midOpt and leafOpt pending, got %v", got)
	}

	// Quoting leafOpt directly resolves BOTH leafOpt itself AND its ancestor midOpt!
	sayRe("高压缩并清理旧缓存", leafOpt.ID)
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("quoting leafOpt should close leafOpt and ancestor midOpt, got %v", got)
	}
}

func TestSmartPendingRule2AdjacentDirectReplyRecedesOnlyImmediateRecentOpt(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)

	// Case A: Two async pending --opt cards -> unquoted direct reply recedes ONLY
	// the immediately preceding one (within 5m); the earlier async card stays pending!
	earlierAsync, _ := sp.Reply(mainThread, "异步待拍板 A：要升级依赖吗？", "", []string{"升级", "暂缓"})
	recentAdj, _ := sp.Reply(mainThread, "紧邻提问 B：要直接跑全量单测吗？", "", []string{"跑全量", "先跑核心"})
	// Invisible/background worker event in between must not block immediate detection.
	sp.mu.Lock()
	sp.addEntryLocked("event", mainThread, "worker-a 完成了一轮", "worker-a", "done")
	sp.mu.Unlock()

	if got := pendingIDs(t, call); !slices.Equal(got, []string{recentAdj.ID, earlierAsync.ID}) {
		t.Fatalf("initial pending = %v, want [%s %s]", got, recentAdj.ID, earlierAsync.ID)
	}

	if rec := call("POST", "/api/super/say", map[string]any{"text": "先跑核心就行，顺便加上 -race"}); rec.Code != 200 {
		t.Fatalf("unquoted say status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := pendingIDs(t, call); !slices.Equal(got, []string{earlierAsync.ID}) {
		t.Fatalf("pending after unquoted reply = %v, want ONLY earlierAsync [%s]", got, earlierAsync.ID)
	}

	sp.mu.Lock()
	eAsync := sp.findEntryLocked(earlierAsync.ID)
	eAdj := sp.findEntryLocked(recentAdj.ID)
	adjDismissed := sp.st.Dismissed[recentAdj.ID]
	sp.mu.Unlock()
	if eAsync.Pick != nil {
		t.Fatalf("earlierAsync must NOT be touched, got Pick=%+v", eAsync.Pick)
	}
	if eAdj.Pick == nil || eAdj.Pick.State != PickStateReceded {
		t.Fatalf("recentAdj.Pick = %+v, want state=%q", eAdj.Pick, PickStateReceded)
	}
	if adjDismissed {
		t.Fatal("receded card must NOT be marked hard-dismissed so it stays clickable")
	}

	// Second consecutive unquoted reply must NOT cascade into earlierAsync!
	if rec := call("POST", "/api/super/say", map[string]any{"text": "对了，顺便看看日志"}); rec.Code != 200 {
		t.Fatalf("second unquoted say status = %d", rec.Code)
	}
	if got := pendingIDs(t, call); !slices.Equal(got, []string{earlierAsync.ID}) {
		t.Fatalf("second unquoted reply must NEVER touch earlierAsync, got %v", got)
	}

	// A receded --opt card STILL allows late button click (upgrades receded -> picked).
	if rec := call("POST", "/api/super/say", map[string]any{
		"text": "跑全量",
		"re":   recentAdj.ID,
		"pick": true,
	}); rec.Code != 200 {
		t.Fatalf("late pick on receded card status = %d: %s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	eAdjAfterPick := sp.findEntryLocked(recentAdj.ID)
	sp.mu.Unlock()
	if eAdjAfterPick.Pick == nil || eAdjAfterPick.Pick.State != "picked" || eAdjAfterPick.Pick.Text != "跑全量" {
		t.Fatalf("late pick on receded card got %+v, want state=picked", eAdjAfterPick.Pick)
	}

	// Also verify a receded card accepts a later quoted text reply (receded -> custom).
	recTarget, _ := sp.Reply(mainThread, "要切新镜像吗？", "", []string{"切换", "暂不"})
	call("POST", "/api/super/say", map[string]any{"text": "先看下监控"})
	sp.mu.Lock()
	if sp.findEntryLocked(recTarget.ID).Pick == nil || sp.findEntryLocked(recTarget.ID).Pick.State != PickStateReceded {
		sp.mu.Unlock()
		t.Fatalf("expected recTarget to be receded")
	}
	sp.mu.Unlock()
	call("POST", "/api/super/say", map[string]any{"text": "还是先切灰度吧", "re": recTarget.ID})
	sp.mu.Lock()
	if p := sp.findEntryLocked(recTarget.ID).Pick; p == nil || p.State != "custom" || p.Text != "还是先切灰度吧" {
		sp.mu.Unlock()
		t.Fatalf("quoting receded card got %+v, want state=custom", p)
	}
	sp.mu.Unlock()

	// Case B: Immediately preceding --opt OLDER than 5 minutes -> must NOT recede!
	sp.mu.Lock()
	oldOpt := &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
		Text:    "6 分钟前的待拍板：要开启归档吗？",
		At:      time.Now().Add(-6 * time.Minute),
		Options: []string{"开启", "关闭"},
	}
	sp.st.Entries = append(sp.st.Entries, oldOpt)
	sp.changedLocked()
	sp.mu.Unlock()

	call("POST", "/api/super/say", map[string]any{"text": "帮我查个新问题"})
	if got := pendingIDs(t, call); !slices.Equal(got, []string{earlierAsync.ID, oldOpt.ID}) {
		t.Fatalf(">5m --opt must NOT recede on unquoted reply, got pending %v", got)
	}
	sp.mu.Lock()
	if p := sp.findEntryLocked(oldOpt.ID).Pick; p != nil {
		sp.mu.Unlock()
		t.Fatalf(">5m --opt Pick = %+v, want nil", p)
	}
	sp.mu.Unlock()

	// Case C: Immediately preceding pure --check (even 1s old) -> must NOT recede!
	chkRecent, _ := sp.Reply(mainThread, "请手动批一下审批单。", "", nil, true)
	call("POST", "/api/super/say", map[string]any{"text": "顺便帮我看看另一个任务"})
	if got := pendingIDs(t, call); !slices.Equal(got, []string{earlierAsync.ID, oldOpt.ID, chkRecent.ID}) {
		t.Fatalf("pure --check must NOT recede on unquoted reply, got %v", got)
	}

	// Case D: Intervening plain Calico message blocks receding an earlier <5m --opt.
	optBeforePlain, _ := sp.Reply(mainThread, "要重跑索引吗？", "", []string{"重跑", "跳过"})
	sp.Reply(mainThread, "另外顺便汇报：备份完成了。", "", nil)
	call("POST", "/api/super/say", map[string]any{"text": "备份收到"})
	if got := pendingIDs(t, call); !slices.Equal(got, []string{optBeforePlain.ID, earlierAsync.ID, oldOpt.ID, chkRecent.ID}) {
		t.Fatalf("intervening plain Calico reply must protect optBeforePlain, got %v", got)
	}

	// Case E: Non-main thread isolation — another thread's recent --opt is untouched.
	otherThreadOpt, _ := sp.Reply("github:org/repo#42", "要合入这个 PR 吗？", "", []string{"合入", "等等"})
	call("POST", "/api/super/say", map[string]any{"text": "主会话随便聊一句"})
	sp.mu.Lock()
	otherPick := sp.findEntryLocked(otherThreadOpt.ID).Pick
	sp.mu.Unlock()
	if otherPick != nil {
		t.Fatalf("other-thread --opt must never be touched by chat:main say, got %+v", otherPick)
	}

	// Persistence: receded state survives SQLite reload.
	recPersist, _ := sp.Reply(mainThread, "持久化测试：选哪一个？", "", []string{"A", "B"})
	call("POST", "/api/super/say", map[string]any{"text": "先按默认走"})
	sp.flush()
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	srv2 := &Server{token: "test-tok", home: sp.dir, web: fstest.MapFS{}}
	sp2 := &Super{s: srv2, db: db, dir: sp.dir, st: reloaded, subs: map[chan struct{}]bool{}}
	srv2.sup = sp2
	snap := srv2.superState(t.Context())
	for _, p := range snap.Pending {
		if p.ID == recPersist.ID {
			t.Fatalf("receded entry %s resurfaced in pending after reload", recPersist.ID)
		}
	}
	var foundReceded bool
	for _, e := range snap.Entries {
		if e.ID == recPersist.ID && e.Pick != nil && e.Pick.State == PickStateReceded {
			foundReceded = true
		}
	}
	if !foundReceded {
		t.Fatalf("receded state did not persist across SQLite reload for %s", recPersist.ID)
	}
}

func TestSmartPendingSameTopicProgressedOralReplyRecedesOldOpt(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)

	// 1) Topic A has an --opt older than 5m (30m ago); Topic B has an open --opt too.
	optA, _ := sp.ReplyWithTopic(mainThread, "灰度比例选 10% 还是 20%？", "", []string{"10%", "20%"}, false, nil, SourceMeta{}, false, "灰度发布")
	optB, _ := sp.ReplyWithTopic(mainThread, "发版窗口定今晚 22:00 吗？", "", []string{"22:00", "改明早"}, false, nil, SourceMeta{}, false, "发版审批")
	sp.mu.Lock()
	optA.At = time.Now().Add(-30 * time.Minute)
	optB.At = time.Now().Add(-25 * time.Minute)
	sp.mu.Unlock()

	// Interleave other topics + untagged casual exchange in between.
	recOther := call("POST", "/api/super/say", map[string]any{"text": "帮我查下日志告警"})
	var otherOut struct {
		Entry string `json:"entry"`
	}
	_ = json.Unmarshal(recOther.Body.Bytes(), &otherOut)
	sp.ReplyWithTopic(mainThread, "日志告警已查完，一切正常。", otherOut.Entry, nil, false, nil, SourceMeta{}, false, "日志排查")
	call("POST", "/api/super/say", map[string]any{"text": "辛苦啦"})
	sp.Reply(mainThread, "不客气！", "", nil)

	// Both Topic A and Topic B remain open before Topic A progresses (newest opt first: optB > optA).
	if got := pendingIDs(t, call); !slices.Equal(got, []string{optB.ID, optA.ID}) {
		t.Fatalf("pending before Topic A oral reply = %v, want [%s %s]", got, optB.ID, optA.ID)
	}

	// User sends unquoted oral follow-up for Topic A (>5m after optA, across interleaved topics).
	recOral := call("POST", "/api/super/say", map[string]any{"text": "灰度那个就按 10% 推进吧"})
	if recOral.Code != http.StatusOK {
		t.Fatalf("oral say status = %d", recOral.Code)
	}
	var oralOut struct {
		Entry string `json:"entry"`
	}
	_ = json.Unmarshal(recOral.Body.Bytes(), &oralOut)

	// Before Calico classifies and progresses Topic A, neither optA nor optB is touched prematurely.
	if got := pendingIDs(t, call); !slices.Equal(got, []string{optB.ID, optA.ID}) {
		t.Fatalf("untagged oral say before classification must keep [%s %s], got %v", optB.ID, optA.ID, got)
	}

	// Calico replies substantively in Topic A -> optA (>5m, interleaved) automatically recedes,
	// while Topic B's optB remains untouched!
	sp.ReplyWithTopic(mainThread, "收到，已按 10% 切灰度并开启观察。", oralOut.Entry, nil, false, nil, SourceMeta{}, false, "灰度发布")

	if got := pendingIDs(t, call); !slices.Equal(got, []string{optB.ID}) {
		t.Fatalf("pending after Topic A substantive progression = %v, want ONLY optB [%s]", got, optB.ID)
	}
	sp.mu.Lock()
	pickA := sp.findEntryLocked(optA.ID).Pick
	pickB := sp.findEntryLocked(optB.ID).Pick
	sp.mu.Unlock()
	if pickA == nil || pickA.State != PickStateReceded {
		t.Fatalf("optA.Pick = %+v, want state=%q", pickA, PickStateReceded)
	}
	if pickB != nil {
		t.Fatalf("different-topic optB must NOT be touched, got Pick=%+v", pickB)
	}

	// Verify immediate SQLite persistence across reload without an extra manual flush.
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	srv2 := &Server{token: "test-tok", home: sp.dir, web: fstest.MapFS{}}
	sp2 := &Super{s: srv2, db: db, dir: sp.dir, st: reloaded, subs: map[chan struct{}]bool{}}
	srv2.sup = sp2
	snap := srv2.superState(t.Context())
	if len(snap.Pending) != 1 || snap.Pending[0].ID != optB.ID {
		t.Fatalf("reloaded pending = %+v, want only optB %s", snap.Pending, optB.ID)
	}

	// 2) Calico follow-up in same topic WITHOUT any user message in between must NOT recede.
	optNoUser, _ := sp.ReplyWithTopic(mainThread, "容量扩容选 2 节点还是 4 节点？", "", []string{"2 节点", "4 节点"}, false, nil, SourceMeta{}, false, "容量评估")
	sp.ReplyWithTopic(mainThread, "补充：2 节点成本省一半。", "", nil, false, nil, SourceMeta{}, false, "容量评估")
	if got := pendingIDs(t, call); !slices.Equal(got, []string{optNoUser.ID, optB.ID}) {
		t.Fatalf("Calico-only follow-up without user message must keep optNoUser pending, got %v", got)
	}

	// 3) Pure --check item in same topic NEVER auto-recedes even after user oral reply + Calico progression.
	chkSame, _ := sp.ReplyWithTopic(mainThread, "测试证书明天到期，空了在控制台点一下续签。", "", nil, true, nil, SourceMeta{}, false, "证书续签")
	sp.mu.Lock()
	chkSame.At = time.Now().Add(-40 * time.Minute)
	sp.mu.Unlock()
	recChkOral := call("POST", "/api/super/say", map[string]any{"text": "知道了，下午抽空处理证书"})
	var chkOralOut struct {
		Entry string `json:"entry"`
	}
	_ = json.Unmarshal(recChkOral.Body.Bytes(), &chkOralOut)
	sp.ReplyWithTopic(mainThread, "好，待办留着提醒你。", chkOralOut.Entry, nil, false, nil, SourceMeta{}, false, "证书续签")
	if got := pendingIDs(t, call); !slices.Equal(got, []string{optNoUser.ID, optB.ID, chkSame.ID}) {
		t.Fatalf("pure --check must NEVER auto-recede on same-topic progression, got %v", got)
	}

	// 4) Sibling --opt cards in the same topic: user clicking/quoting sibA + Calico replying must NOT recede sibB.
	sibA, _ := sp.ReplyWithTopic(mainThread, "第一件事：先合 PR 吗？", "", []string{"合 PR", "暂缓"}, false, nil, SourceMeta{}, false, "双项核对")
	sibB, _ := sp.ReplyWithTopic(mainThread, "第二件事：顺手清理旧分支吗？", "", []string{"清理", "保留"}, false, nil, SourceMeta{}, false, "双项核对")
	recSib := call("POST", "/api/super/say", map[string]any{"text": "合 PR", "re": sibA.ID, "pick": true})
	if recSib.Code != http.StatusOK {
		t.Fatalf("sibA pick status = %d", recSib.Code)
	}
	var sibOut struct {
		Entry string `json:"entry"`
	}
	_ = json.Unmarshal(recSib.Body.Bytes(), &sibOut)
	sp.ReplyWithTopic(mainThread, "好，正在合入 PR。", sibOut.Entry, nil, false, nil, SourceMeta{}, false, "双项核对")
	if got := pendingIDs(t, call); !slices.Equal(got, []string{sibB.ID, optNoUser.ID, optB.ID, chkSame.ID}) {
		t.Fatalf("targeted pick on sibA must NOT recede sibling sibB, got %v", got)
	}

	// 5) Untagged >5m --opt + untagged user say + untagged Calico reply must NOT recede.
	untaggedOld, _ := sp.Reply(mainThread, "无话题旧选项：选 X 还是 Y？", "", []string{"X", "Y"})
	sp.mu.Lock()
	untaggedOld.At = time.Now().Add(-15 * time.Minute)
	sp.mu.Unlock()
	call("POST", "/api/super/say", map[string]any{"text": "随便聊一句别的"})
	sp.Reply(mainThread, "好的，了解。", "", nil)
	if got := pendingIDs(t, call); !slices.Equal(got, []string{sibB.ID, optNoUser.ID, untaggedOld.ID, optB.ID, chkSame.ID}) {
		t.Fatalf("untagged exchange must NEVER auto-recede untagged >5m --opt, got %v", got)
	}
}

type fakeSyncResolvedCall struct {
	receipt OutboundReceipt
	summary string
}

type fakeSyncResolvedAdapter struct {
	kind string
	ch   chan fakeSyncResolvedCall
}

func (f *fakeSyncResolvedAdapter) Kind() string { return f.kind }
func (f *fakeSyncResolvedAdapter) Run(context.Context, IntegrationConfig, EventSink) error {
	return nil
}
func (f *fakeSyncResolvedAdapter) Health() IntegrationHealth { return IntegrationHealth{} }
func (f *fakeSyncResolvedAdapter) Test(context.Context, IntegrationConfig) TestResult {
	return TestResult{OK: true}
}
func (f *fakeSyncResolvedAdapter) SendReply(context.Context, *Entry, string) (OutboundReceipt, error) {
	return OutboundReceipt{}, nil
}
func (f *fakeSyncResolvedAdapter) SyncResolved(_ context.Context, receipt OutboundReceipt, summary string) error {
	f.ch <- fakeSyncResolvedCall{receipt: receipt, summary: summary}
	return nil
}

func TestSmartPendingSameTopicOptionIterationSupersedesOldOpt(t *testing.T) {
	t.Parallel()

	sayPost := func(t *testing.T, call func(string, string, any) *httptest.ResponseRecorder, payload map[string]any) string {
		t.Helper()
		rec := call(http.MethodPost, "/api/super/say", payload)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/super/say(%+v) = %d: %s", payload, rec.Code, rec.Body.String())
		}
		var out struct {
			Entry string `json:"entry"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Entry
	}

	t.Run("overlapping_iteration_upgrades_and_compresses_chain", func(t *testing.T) {
		t.Parallel()
		sp, db, call := newPendingTestEnv(t)

		// Wire a fake outbound adapter to verify SyncResolved fires on topic supersession.
		sec, err := openSecretStore(sp.dir)
		if err != nil {
			t.Fatal(err)
		}
		mgr := newIntegrationManager(sp, db, sec)
		adapter := &fakeSyncResolvedAdapter{kind: feishuKind, ch: make(chan fakeSyncResolvedCall, 8)}
		mgr.Register(adapter)
		sp.mu.Lock()
		sp.integrations = mgr
		sp.mu.Unlock()

		// v1 option card in a named topic.
		v1, _ := sp.ReplyWithTopic(mainThread, "配色方案第一版：选浅色还是深色？", "", []string{"浅色方案", "深色方案"}, false, nil, SourceMeta{}, false, "配色方案")
		if err := saveIntegrationMessage(db, IntegrationMessage{
			EntryID:    v1.ID,
			Kind:       feishuKind,
			ChatID:     "oc_test",
			ExternalID: "om_v1",
			CreatedAt:  time.Now().Unix(),
		}); err != nil {
			t.Fatal(err)
		}

		// Human sends an unquoted follow-up asking to expand the existing options (2 -> 3).
		// Substantial option overlap (2/2 subset) + same-topic progression supersedes v1 -> v2.
		u1 := sayPost(t, call, map[string]any{"text": "再加个跟随系统选项"})
		v2, _ := sp.ReplyWithTopic(mainThread, "配色方案第二版：按你的建议改成三选一。", u1, []string{"浅色方案", "深色方案", "跟随系统"}, false, nil, SourceMeta{}, false, "配色方案")
		if err := saveIntegrationMessage(db, IntegrationMessage{
			EntryID:    v2.ID,
			Kind:       feishuKind,
			ChatID:     "oc_test",
			ExternalID: "om_v2",
			CreatedAt:  time.Now().Unix(),
		}); err != nil {
			t.Fatal(err)
		}

		if got := pendingIDs(t, call); !slices.Equal(got, []string{v2.ID}) {
			t.Fatalf("pending after v2 = %v, want [%s]", got, v2.ID)
		}
		sp.mu.Lock()
		eV1 := sp.findEntryLocked(v1.ID)
		v1Dismissed := sp.st.Dismissed[v1.ID]
		sp.mu.Unlock()
		if eV1.Pick == nil || eV1.Pick.State != PickStateSuperseded || eV1.Pick.By != v2.ID {
			t.Fatalf("v1.Pick = %+v, want superseded by %s", eV1.Pick, v2.ID)
		}
		if !v1Dismissed {
			t.Fatal("v1 must be durably marked Dismissed after supersession")
		}
		select {
		case gotSync := <-adapter.ch:
			if gotSync.receipt.ExternalID != "om_v1" {
				t.Fatalf("SyncResolved external ID = %q, want om_v1", gotSync.receipt.ExternalID)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for SyncResolved on v1")
		}

		// Interleave another topic + backdate v2 past 35m (outside dup_opts 30m window),
		// then iterate to v3 with narrowed overlapping options (3 -> 2):
		// Signal (a) still supersedes v2 AND chain-compresses v1.Pick.By -> v3.ID!
		sp.mu.Lock()
		v2.At = time.Now().Add(-35 * time.Minute)
		sp.mu.Unlock()
		otherOpt, _ := sp.ReplyWithTopic(mainThread, "日志归档要保留 7 天吗？", "", []string{"保留 7 天", "保留 30 天"}, false, nil, SourceMeta{}, false, "日志归档")
		u2 := sayPost(t, call, map[string]any{"text": "配色方案最后收成两套吧"})
		v3, _ := sp.ReplyWithTopic(mainThread, "配色方案终版：收拢成浅色和深色两套。", u2, []string{"浅色方案", "深色方案"}, false, nil, SourceMeta{}, false, "配色方案")

		if got := pendingIDs(t, call); !slices.Equal(got, []string{v3.ID, otherOpt.ID}) {
			t.Fatalf("pending after v3 = %v, want [%s %s]", got, v3.ID, otherOpt.ID)
		}
		sp.mu.Lock()
		eV1After := sp.findEntryLocked(v1.ID)
		eV2After := sp.findEntryLocked(v2.ID)
		eOther := sp.findEntryLocked(otherOpt.ID)
		sp.mu.Unlock()
		if eV1After.Pick == nil || eV1After.Pick.State != PickStateSuperseded || eV1After.Pick.By != v3.ID {
			t.Fatalf("v1 chain compression failed: Pick = %+v, want By=%s", eV1After.Pick, v3.ID)
		}
		if eV2After.Pick == nil || eV2After.Pick.State != PickStateSuperseded || eV2After.Pick.By != v3.ID {
			t.Fatalf("v2.Pick = %+v, want superseded by %s", eV2After.Pick, v3.ID)
		}
		if eOther.Pick != nil {
			t.Fatalf("cross-topic otherOpt must remain untouched, got Pick=%+v", eOther.Pick)
		}
		select {
		case gotSync := <-adapter.ch:
			if gotSync.receipt.ExternalID != "om_v2" {
				t.Fatalf("SyncResolved external ID = %q, want om_v2", gotSync.receipt.ExternalID)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for SyncResolved on v2")
		}

		// Immediate SQLite persistence across reload without an extra manual flush.
		reloaded, err := loadState(db, sp.dir)
		if err != nil {
			t.Fatal(err)
		}
		srv2 := &Server{token: "test-tok", home: sp.dir, web: fstest.MapFS{}}
		sp2 := &Super{s: srv2, db: db, dir: sp.dir, st: reloaded, subs: map[chan struct{}]bool{}}
		srv2.sup = sp2
		snap := srv2.superState(t.Context())
		var relIDs []string
		for _, p := range snap.Pending {
			relIDs = append(relIDs, p.ID)
		}
		if !slices.Equal(relIDs, []string{v3.ID, otherOpt.ID}) {
			t.Fatalf("reloaded pending = %v, want [%s %s]", relIDs, v3.ID, otherOpt.ID)
		}
		for _, e := range snap.Entries {
			if e.ID == v1.ID || e.ID == v2.ID {
				if e.Pick == nil || e.Pick.State != PickStateSuperseded || e.Pick.By != v3.ID {
					t.Fatalf("reloaded %s Pick = %+v, want superseded by %s", e.ID, e.Pick, v3.ID)
				}
			}
		}
	})

	t.Run("plain_reply_keeps_receded_then_newer_opt_upgrades_to_superseded", func(t *testing.T) {
		t.Parallel()
		sp, _, call := newPendingTestEnv(t)

		oldOpt, _ := sp.ReplyWithTopic(mainThread, "部署节奏选 10% 还是全量？", "", []string{"灰度 10%", "直接全量"}, false, nil, SourceMeta{}, false, "部署节奏")
		u1 := sayPost(t, call, map[string]any{"text": "先等下，我想看看更保守的方案"})
		// Plain text reply (no --opt): must preserve soft receded semantics.
		sp.ReplyWithTopic(mainThread, "好的，我先整理一版更保守的灰度梯度。", u1, nil, false, nil, SourceMeta{}, false, "部署节奏")

		sp.mu.Lock()
		pMid := sp.findEntryLocked(oldOpt.ID).Pick
		dMid := sp.st.Dismissed[oldOpt.ID]
		sp.mu.Unlock()
		if pMid == nil || pMid.State != PickStateReceded || dMid {
			t.Fatalf("after plain reply: Pick=%+v Dismissed=%v, want receded & not dismissed", pMid, dMid)
		}

		// Subsequent human turn + overlapping new --opt card (2 -> 3) upgrades the receded card to superseded.
		u2 := sayPost(t, call, map[string]any{"text": "加上 1% 金丝雀选项给我选吧"})
		newOpt, _ := sp.ReplyWithTopic(mainThread, "新版部署选项：", u2, []string{"1% 金丝雀", "灰度 10%", "直接全量"}, false, nil, SourceMeta{}, false, "部署节奏")

		sp.mu.Lock()
		pAfter := sp.findEntryLocked(oldOpt.ID).Pick
		dAfter := sp.st.Dismissed[oldOpt.ID]
		sp.mu.Unlock()
		if pAfter == nil || pAfter.State != PickStateSuperseded || pAfter.By != newOpt.ID || !dAfter {
			t.Fatalf("after newer --opt: Pick=%+v Dismissed=%v, want superseded by %s & dismissed", pAfter, dAfter, newOpt.ID)
		}
		if got := pendingIDs(t, call); !slices.Equal(got, []string{newOpt.ID}) {
			t.Fatalf("pending = %v, want [%s]", got, newOpt.ID)
		}
	})

	t.Run("e36076_burst_inversion_with_overlapping_iteration", func(t *testing.T) {
		t.Parallel()
		sp, db, call := newPendingTestEnv(t)

		sec, err := openSecretStore(sp.dir)
		if err != nil {
			t.Fatal(err)
		}
		mgr := newIntegrationManager(sp, db, sec)
		adapter := &fakeSyncResolvedAdapter{kind: feishuKind, ch: make(chan fakeSyncResolvedCall, 4)}
		mgr.Register(adapter)
		sp.mu.Lock()
		sp.integrations = mgr
		sp.mu.Unlock()

		// Reproduces e36076 burst inversion:
		//   1. Human sends u1 (T0)
		//   2. Human bursts unquoted u2 (T0 + 30s) before Calico finishes replying to u1
		//   3. Calico finishes u1 -> posts cand (--opt, re=u1, topic="卡片治理", T0 + 60s)
		//      Order in timeline: idx(u1) < idx(u2) < idx(cand)!
		//   4. Calico finishes u2 -> posts newE (--opt, re=u2, topic="卡片治理", expanded opts, T0 + 90s)
		//      Zero user messages exist in (idx(cand), idx(newE)).
		base := time.Now().Add(-2 * time.Minute)
		u1 := sayPost(t, call, map[string]any{"text": "旧决策卡片没自动划掉，给个修复方案"})
		u2 := sayPost(t, call, map[string]any{"text": "顺便加上连带重构前端状态的选项"})
		cand, _ := sp.ReplyWithTopic(mainThread, "第一版方案：按方案一或方案二推进？", u1, []string{"只做淡化", "仅保留最新"}, false, nil, SourceMeta{}, false, "卡片治理")
		if err := saveIntegrationMessage(db, IntegrationMessage{
			EntryID:    cand.ID,
			Kind:       feishuKind,
			ChatID:     "oc_burst",
			ExternalID: "om_e36076",
			CreatedAt:  base.Add(60 * time.Second).Unix(),
		}); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		sp.findEntryLocked(u1).At = base
		sp.findEntryLocked(u2).At = base.Add(30 * time.Second)
		cand.At = base.Add(60 * time.Second)
		sp.mu.Unlock()

		// Also keep an unrelated-topic card and a same-topic pure --check card open.
		otherTopicOpt, _ := sp.ReplyWithTopic(mainThread, "其他话题：要升级 Go 版本吗？", "", []string{"升级", "暂缓"}, false, nil, SourceMeta{}, false, "工具链升级")
		sameTopicCheck, _ := sp.ReplyWithTopic(mainThread, "上线后请手工复核一次线上卡片折叠效果。", u1, nil, true, nil, SourceMeta{}, false, "卡片治理")

		// Now Calico posts the revised --opt replying to burst message u2 (2 -> 3 expansion).
		newE, _ := sp.ReplyWithTopic(mainThread, "综合连发时序倒挂后的修订方案：", u2, []string{"只做淡化", "仅保留最新", "连带重构前端状态"}, false, nil, SourceMeta{}, false, "卡片治理")

		if got := pendingIDs(t, call); !slices.Equal(got, []string{newE.ID, otherTopicOpt.ID, sameTopicCheck.ID}) {
			t.Fatalf("pending after burst inversion = %v, want [%s %s %s]", got, newE.ID, otherTopicOpt.ID, sameTopicCheck.ID)
		}
		sp.mu.Lock()
		eCand := sp.findEntryLocked(cand.ID)
		candDismissed := sp.st.Dismissed[cand.ID]
		eOther := sp.findEntryLocked(otherTopicOpt.ID)
		eCheck := sp.findEntryLocked(sameTopicCheck.ID)
		sp.mu.Unlock()

		if eCand.Pick == nil || eCand.Pick.State != PickStateSuperseded || eCand.Pick.By != newE.ID || !candDismissed {
			t.Fatalf("burst-inverted cand Pick=%+v Dismissed=%v, want superseded by %s & dismissed", eCand.Pick, candDismissed, newE.ID)
		}
		if eOther.Pick != nil {
			t.Fatalf("other-topic opt must stay untouched, got Pick=%+v", eOther.Pick)
		}
		if eCheck.Pick != nil {
			t.Fatalf("same-topic pure --check must NEVER be auto-closed, got Pick=%+v", eCheck.Pick)
		}
		select {
		case gotSync := <-adapter.ch:
			if gotSync.receipt.ExternalID != "om_e36076" {
				t.Fatalf("SyncResolved external ID = %q, want om_e36076", gotSync.receipt.ExternalID)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for SyncResolved on burst-inverted cand")
		}

		// Idempotency: running supersedeTopicProgressedOptionsLocked again closes 0 entries.
		sp.mu.Lock()
		if again := sp.supersedeTopicProgressedOptionsLocked(newE, time.Now()); len(again) != 0 {
			sp.mu.Unlock()
			t.Fatalf("supersedeTopicProgressedOptionsLocked not idempotent, closed %v on 2nd pass", again)
		}
		sp.mu.Unlock()

		// Persistence across SQLite reload.
		reloaded, err := loadState(db, sp.dir)
		if err != nil {
			t.Fatal(err)
		}
		srv2 := &Server{token: "test-tok", home: sp.dir, web: fstest.MapFS{}}
		sp2 := &Super{s: srv2, db: db, dir: sp.dir, st: reloaded, subs: map[chan struct{}]bool{}}
		srv2.sup = sp2
		snap := srv2.superState(t.Context())
		var relIDs []string
		for _, p := range snap.Pending {
			relIDs = append(relIDs, p.ID)
		}
		if !slices.Equal(relIDs, []string{newE.ID, otherTopicOpt.ID, sameTopicCheck.ID}) {
			t.Fatalf("reloaded pending = %v, want [%s %s %s]", relIDs, newE.ID, otherTopicOpt.ID, sameTopicCheck.ID)
		}
	})

	t.Run("burst_inversion_over_5m_and_quoted_uNew_do_not_trigger", func(t *testing.T) {
		t.Parallel()

		// Case 1: user burst gap u2 - u1 > 5m (6m) -> must NOT supersede even with overlapping options.
		sp1, _, call1 := newPendingTestEnv(t)
		now := time.Now()
		u1a := sayPost(t, call1, map[string]any{"text": "先看下任务一"})
		u2a := sayPost(t, call1, map[string]any{"text": "六分钟后补充另一个子任务"})
		candA, _ := sp1.ReplyWithTopic(mainThread, "任务一方案：", u1a, []string{"方案一", "方案二"}, false, nil, SourceMeta{}, false, "长链路话题")
		sp1.mu.Lock()
		sp1.findEntryLocked(u1a).At = now.Add(-7 * time.Minute)
		sp1.findEntryLocked(u2a).At = now.Add(-1 * time.Minute) // 6m after u1a (>5m)
		candA.At = now.Add(-30 * time.Second)
		sp1.mu.Unlock()
		newA, _ := sp1.ReplyWithTopic(mainThread, "子任务方案：", u2a, []string{"方案一", "方案二", "排后"}, false, nil, SourceMeta{}, false, "长链路话题")
		if got := pendingIDs(t, call1); !slices.Equal(got, []string{newA.ID, candA.ID}) {
			t.Fatalf(">5m user gap must keep both pending, got %v", got)
		}

		// Case 2: inversion gap cand - u2 > 5m (6m) -> must NOT supersede even with overlapping options.
		sp2, _, call2 := newPendingTestEnv(t)
		u1b := sayPost(t, call2, map[string]any{"text": "任务二开始"})
		u2b := sayPost(t, call2, map[string]any{"text": "三十秒后补一句"})
		candB, _ := sp2.ReplyWithTopic(mainThread, "任务二慢速返回方案：", u1b, []string{"接受", "驳回"}, false, nil, SourceMeta{}, false, "慢速任务")
		sp2.mu.Lock()
		sp2.findEntryLocked(u1b).At = now.Add(-7*time.Minute - 30*time.Second)
		sp2.findEntryLocked(u2b).At = now.Add(-7 * time.Minute)
		candB.At = now.Add(-1 * time.Minute) // 6m after u2b (>5m)
		sp2.mu.Unlock()
		newB, _ := sp2.ReplyWithTopic(mainThread, "补一句的方案：", u2b, []string{"接受", "驳回", "保持原样"}, false, nil, SourceMeta{}, false, "慢速任务")
		if got := pendingIDs(t, call2); !slices.Equal(got, []string{newB.ID, candB.ID}) {
			t.Fatalf(">5m inversion gap must keep both pending, got %v", got)
		}

		// Case 3: u2 is a QUOTED user message (u2.Re != nil) -> must NOT trigger Signal (b) even with overlapping options.
		sp3, _, call3 := newPendingTestEnv(t)
		sideNote, _ := sp3.ReplyWithTopic(mainThread, "前置背景说明。", "", nil, false, nil, SourceMeta{}, false, "引用隔离")
		u1c := sayPost(t, call3, map[string]any{"text": "主线决策怎么走？"})
		u2c := sayPost(t, call3, map[string]any{"text": "顺便针对背景说明追问一句", "re": sideNote.ID})
		candC, _ := sp3.ReplyWithTopic(mainThread, "主线决策方案：", u1c, []string{"上线", "回滚"}, false, nil, SourceMeta{}, false, "引用隔离")
		newC, _ := sp3.ReplyWithTopic(mainThread, "背景追问对应方案：", u2c, []string{"上线", "回滚", "先灰度"}, false, nil, SourceMeta{}, false, "引用隔离")
		if got := pendingIDs(t, call3); !slices.Equal(got, []string{newC.ID, candC.ID}) {
			t.Fatalf("quoted uNew must NOT trigger burst-inversion supersede, got %v", got)
		}
	})

	t.Run("iron_rules_protect_untagged_cross_thread_upstream_siblings_and_special_cards", func(t *testing.T) {
		t.Parallel()
		sp, _, call := newPendingTestEnv(t)

		// 1) Parallel sibling --opt cards in same topic with NO intervening user message stay open.
		sibA, _ := sp.ReplyWithTopic(mainThread, "并行问题一：先合 PR 吗？", "", []string{"合 PR", "暂缓"}, false, nil, SourceMeta{}, false, "并行双卡")
		sibB, _ := sp.ReplyWithTopic(mainThread, "并行问题二：顺手清分支吗？", "", []string{"清理", "保留"}, false, nil, SourceMeta{}, false, "并行双卡")
		if got := pendingIDs(t, call); !slices.Equal(got, []string{sibB.ID, sibA.ID}) {
			t.Fatalf("no-gap sibling cards must both stay pending, got %v", got)
		}

		// Two parallel --opt cards replying to the SAME user message (originIdx == uNewIdx) must both stay open.
		uSame := sayPost(t, call, map[string]any{"text": "帮我同时确认两件事"})
		sameA, _ := sp.ReplyWithTopic(mainThread, "事项 A：", uSame, []string{"执行 A", "跳过 A"}, false, nil, SourceMeta{}, false, "同轮双卡")
		sameB, _ := sp.ReplyWithTopic(mainThread, "事项 B：", uSame, []string{"执行 B", "跳过 B"}, false, nil, SourceMeta{}, false, "同轮双卡")
		sp.mu.Lock()
		pSameA, pSameB := sp.findEntryLocked(sameA.ID).Pick, sp.findEntryLocked(sameB.ID).Pick
		sp.mu.Unlock()
		if pSameA != nil || pSameB != nil {
			t.Fatalf("parallel cards replying to same user turn must both stay open: A=%+v B=%+v", pSameA, pSameB)
		}

		// User picks sibA and Calico replies with a NEW --opt card -> sibling sibB must stay open!
		sibPickRec := call(http.MethodPost, "/api/super/say", map[string]any{"text": "合 PR", "re": sibA.ID, "pick": true})
		if sibPickRec.Code != http.StatusOK {
			t.Fatalf("pick sibA status = %d", sibPickRec.Code)
		}
		sibFollowOpt, _ := sp.ReplyWithTopic(mainThread, "PR 合完后要顺手打 tag 吗？", sibA.ID, []string{"清理", "保留", "打 tag"}, false, nil, SourceMeta{}, false, "并行双卡")
		sp.mu.Lock()
		pSibB := sp.findEntryLocked(sibB.ID).Pick
		sp.mu.Unlock()
		if pSibB != nil {
			t.Fatalf("targeted pick on sibA + new --opt must NOT supersede sibling sibB, got Pick=%+v", pSibB)
		}
		_ = sibFollowOpt

		// 2) #t26614 no downward cascade: quoting upstream ancestor + Calico replying with new --opt
		//    must NOT supersede later descendant descOpt (even when options overlap)!
		ancRoot, _ := sp.ReplyWithTopic(mainThread, "前置背景分析。", "", nil, false, nil, SourceMeta{}, false, "上下游链路")
		ancUser := sayPost(t, call, map[string]any{"text": "那下一步怎么走？", "re": ancRoot.ID})
		descOpt, _ := sp.ReplyWithTopic(mainThread, "下游决策：开启全量回填吗？", ancUser, []string{"全量回填", "先抽样"}, false, nil, SourceMeta{}, false, "上下游链路")
		sideQ := sayPost(t, call, map[string]any{"text": "刚才背景里的口径要调整吗？", "re": ancRoot.ID})
		_, _ = sp.ReplyWithTopic(mainThread, "口径调整选哪种？", sideQ, []string{"全量回填", "先抽样", "按天汇总"}, false, nil, SourceMeta{}, false, "上下游链路")
		sp.mu.Lock()
		pDesc := sp.findEntryLocked(descOpt.ID).Pick
		sp.mu.Unlock()
		if pDesc != nil {
			t.Fatalf("#t26614: replying to upstream side-question with --opt must NOT supersede descOpt, got Pick=%+v", pDesc)
		}

		// 3) Untagged isolation: burst inversion without any topic never triggers topic supersession.
		uUntag1 := sayPost(t, call, map[string]any{"text": "无话题消息一"})
		uUntag2 := sayPost(t, call, map[string]any{"text": "无话题消息二"})
		untagCand, _ := sp.Reply(mainThread, "无话题选项一：", uUntag1, []string{"选项甲", "选项乙"})
		_, _ = sp.Reply(mainThread, "无话题选项二：", uUntag2, []string{"选项甲", "选项乙", "选项丙"})
		sp.mu.Lock()
		pUntag := sp.findEntryLocked(untagCand.ID).Pick
		sp.mu.Unlock()
		if pUntag != nil {
			t.Fatalf("untagged burst must NOT supersede untagCand, got Pick=%+v", pUntag)
		}

		// 4) Cross-thread isolation: identical topic name in another thread stays untouched.
		otherThOpt, _ := sp.ReplyWithTopic("github:org/repo#99", "外部线程决策：", "", []string{"合并", "关闭"}, false, nil, SourceMeta{}, false, "跨线程同名")
		uMainTh := sayPost(t, call, map[string]any{"text": "主线程推进同名话题"})
		_, _ = sp.ReplyWithTopic(mainThread, "主线程新版决策：", uMainTh, []string{"合并", "关闭", "等待"}, false, nil, SourceMeta{}, false, "跨线程同名")
		sp.mu.Lock()
		pOtherTh := sp.findEntryLocked(otherThOpt.ID).Pick
		sp.mu.Unlock()
		if pOtherTh != nil {
			t.Fatalf("other-thread same-topic card must stay untouched, got Pick=%+v", pOtherTh)
		}

		// 5) SwitchOptions and peer-note entries must never trigger topic supersession.
		guardOpt, _ := sp.ReplyWithTopic(mainThread, "待保护选项：", "", []string{"继续", "停止"}, false, nil, SourceMeta{}, false, "特殊卡片保护")
		uGuard := sayPost(t, call, map[string]any{"text": "继续聊特殊卡片保护"})
		sp.mu.Lock()
		sp.bindEntryTopicLocked(uGuard, "特殊卡片保护")
		// Reset guardOpt.Pick to nil so we isolate SwitchOptions/peer-note checks directly.
		guardOpt.Pick = nil
		switchE := sp.addEntryReplyLocked("calico", mainThread, "额度耗尽，切模型吗？", routerName, "quota-switch", nil, []string{"继续", "停止", "切模型"}, false)
		switchE.Topic = "特殊卡片保护"
		switchE.SwitchOptions = []RouterSwitchOption{{Label: "切模型", Kind: "claude", Model: "sonnet"}}
		if got := sp.supersedeTopicProgressedOptionsLocked(switchE, time.Now()); len(got) != 0 {
			sp.mu.Unlock()
			t.Fatalf("SwitchOptions card must never supersede topic options, got %v", got)
		}
		peerNoteE := sp.addEntryReplyLocked("calico", mainThread, "转述一条外部消息", "", "peer-note", nil, []string{"继续", "停止", "转发"}, false)
		peerNoteE.Topic = "特殊卡片保护"
		if got := sp.supersedeTopicProgressedOptionsLocked(peerNoteE, time.Now()); len(got) != 0 {
			sp.mu.Unlock()
			t.Fatalf("peer-note card must never supersede topic options, got %v", got)
		}
		if guardOpt.Pick != nil {
			sp.mu.Unlock()
			t.Fatalf("guardOpt must remain untouched, got Pick=%+v", guardOpt.Pick)
		}
		sp.mu.Unlock()
	})

	t.Run("external_forwarded_message_never_recedes_or_supersedes_same_topic_opt", func(t *testing.T) {
		t.Parallel()
		sp, db, call := newPendingTestEnv(t)
		sec, err := openSecretStore(sp.dir)
		if err != nil {
			t.Fatal(err)
		}
		mgr := newIntegrationManager(sp, db, sec)
		sink := &managerSink{mgr: mgr, kind: feishuKind}

		// Reproduces e58963 badcase:
		//   1. Card A is emitted in topic "产品设计".
		//   2. 23s later, an unrelated Feishu group message arrives (unquoted) and is
		//      backbound into the same topic "产品设计" by Calico's plain reply.
		//   3. 10m later, an unrelated Card B (0% option overlap, no ref to Card A)
		//      is emitted in "产品设计".
		// Card A must stay completely open (neither receded nor superseded).
		base := time.Now().Add(-12 * time.Minute)
		cardA, _ := sp.ReplyWithTopic(mainThread, "未读回执实验要合入 main 吗？", "", []string{"合入 main", "继续完善"}, false, nil, SourceMeta{}, false, "产品设计")
		sp.mu.Lock()
		cardA.At = base
		sp.mu.Unlock()

		var groupEntryID string
		if err := sink.EmitHuman(context.Background(), HumanEvent{
			Source:   feishuKind,
			DedupKey: "evt_ext_group_unrelated",
			Thread:   mainThread,
			From:     feishuKind,
			Text:     "群里顺便问下另一个架构方案怎么看？",
			ChatID:   "oc_group_design",
			ChatType: "group",
			OnEntry:  func(id string) { groupEntryID = id },
		}); err != nil {
			t.Fatalf("EmitHuman group: %v", err)
		}
		if groupEntryID == "" {
			t.Fatal("group EmitHuman did not record entry ID")
		}
		sp.mu.Lock()
		sp.findEntryLocked(groupEntryID).At = base.Add(23 * time.Second)
		sp.mu.Unlock()

		// Calico replies to the group message under the SAME topic ("产品设计"),
		// triggering bindEntryTopicLocked + recedeTopicProgressedOptionsLocked.
		sp.ReplyWithTopic(mainThread, "收到，我先整理下这个架构方案的背景。", groupEntryID, nil, false, nil, SourceMeta{}, false, "产品设计")

		sp.mu.Lock()
		pickAfterPlain := sp.findEntryLocked(cardA.ID).Pick
		sp.mu.Unlock()
		if pickAfterPlain != nil {
			t.Fatalf("external group message + same-topic plain reply must NOT recede cardA, got Pick=%+v", pickAfterPlain)
		}

		// Also inject a bridged /api/super/say external forward (source_label + external quote)
		// and a Feishu P2P unquoted message in the same topic.
		bridgeID := sayPost(t, call, map[string]any{
			"text":           "外部群转入的一条提问",
			"source_label":   "飞书 · 产品群",
			"source_channel": "feishu",
			"quote": map[string]any{
				"who":          "同事 A",
				"text":         "原群消息",
				"source_label": "飞书 · 产品群",
			},
		})
		sp.ReplyWithTopic(mainThread, "已记录外部群提问。", bridgeID, nil, false, nil, SourceMeta{}, false, "产品设计")

		var p2pEntryID string
		if err := sink.EmitHuman(context.Background(), HumanEvent{
			Source:   feishuKind,
			DedupKey: "evt_ext_p2p_unrelated",
			Thread:   mainThread,
			From:     feishuKind,
			Text:     "私聊问一件同话题别的事",
			ChatID:   "oc_p2p_owner",
			ChatType: "p2p",
			OnEntry:  func(id string) { p2pEntryID = id },
		}); err != nil {
			t.Fatalf("EmitHuman p2p: %v", err)
		}
		sp.ReplyWithTopic(mainThread, "好，私聊这边先回复你。", p2pEntryID, nil, false, nil, SourceMeta{}, false, "产品设计")

		// Now emit an unrelated Card B in the same topic (even with overlapping options via
		// external-only progression, or 0% overlap): cardA must remain completely open!
		cardB, _ := sp.ReplyWithTopic(mainThread, "外部新方案要立项调研吗？", groupEntryID, []string{"启动调研", "暂不跟进"}, false, nil, SourceMeta{}, false, "产品设计")

		sp.mu.Lock()
		eCardA := sp.findEntryLocked(cardA.ID)
		aDismissed := sp.st.Dismissed[cardA.ID]
		sp.mu.Unlock()
		if eCardA.Pick != nil || aDismissed {
			t.Fatalf("cardA must stay open after external forwards + unrelated cardB, got Pick=%+v dismissed=%v", eCardA.Pick, aDismissed)
		}
		if got := pendingIDs(t, call); !slices.Equal(got, []string{cardB.ID, cardA.ID}) {
			t.Fatalf("pending = %v, want [%s %s]", got, cardB.ID, cardA.ID)
		}

		// Even an overlapping card emitted strictly after external-only messages (>30m gap so
		// dup_opts write window does not apply) must NOT treat external forwards as progression.
		sp.mu.Lock()
		cardA.At = time.Now().Add(-45 * time.Minute)
		sp.mu.Unlock()
		cardOverlapAfterExt, _ := sp.ReplyWithTopic(mainThread, "补充卡（仅外部无引用推进）", bridgeID, []string{"合入 main", "继续完善", "先观察"}, false, nil, SourceMeta{}, false, "产品设计")
		sp.mu.Lock()
		pAfterOverlapExt := sp.findEntryLocked(cardA.ID).Pick
		sp.mu.Unlock()
		if pAfterOverlapExt != nil {
			t.Fatalf("external-only unquoted forward must NOT drive supersedeTopicProgressedOptionsLocked, got Pick=%+v (new=%s)", pAfterOverlapExt, cardOverlapAfterExt.ID)
		}
	})

	t.Run("unreferenced_freeform_say_with_zero_overlap_opt_keeps_old_card_open", func(t *testing.T) {
		t.Parallel()
		sp, _, call := newPendingTestEnv(t)

		// Case 1: Web UI unquoted freeform message within <5m + 0% option overlap new card.
		cardNear, _ := sp.ReplyWithTopic(mainThread, "未读回执实验现在合入 main 吗？", "", []string{"合入 main", "暂缓"}, false, nil, SourceMeta{}, false, "产品设计")
		uNear := sayPost(t, call, map[string]any{"text": "帮我看下另一个架构设计怎么落地"})
		newNear, _ := sp.ReplyWithTopic(mainThread, "新架构调研要现在开跑吗？", uNear, []string{"立刻调研", "放进待办"}, false, nil, SourceMeta{}, false, "产品设计")

		sp.mu.Lock()
		pNear := sp.findEntryLocked(cardNear.ID).Pick
		dNear := sp.st.Dismissed[cardNear.ID]
		sp.mu.Unlock()
		if pNear != nil || dNear {
			t.Fatalf("<5m unquoted freeform + 0%% overlap must keep cardNear open, got Pick=%+v dismissed=%v", pNear, dNear)
		}
		if got := pendingIDs(t, call); !slices.Equal(got, []string{newNear.ID, cardNear.ID}) {
			t.Fatalf("pending = %v, want [%s %s]", got, newNear.ID, cardNear.ID)
		}

		// Case 2: >5m unquoted freeform message + new card sharing ONLY 1 generic label ("暂缓").
		sp.mu.Lock()
		cardNear.At = time.Now().Add(-15 * time.Minute)
		sp.mu.Unlock()
		uFar := sayPost(t, call, map[string]any{"text": "顺便再评估一下性能监控方案"})
		newOneShared, _ := sp.ReplyWithTopic(mainThread, "性能监控要加采样吗？", uFar, []string{"开启采样", "暂缓"}, false, nil, SourceMeta{}, false, "产品设计")

		sp.mu.Lock()
		pNearAfter := sp.findEntryLocked(cardNear.ID).Pick
		pNewNearAfter := sp.findEntryLocked(newNear.ID).Pick
		sp.mu.Unlock()
		if pNearAfter != nil || pNewNearAfter != nil {
			t.Fatalf("single generic shared label must NOT supersede independent cards: near=%+v newNear=%+v", pNearAfter, pNewNearAfter)
		}
		if got := pendingIDs(t, call); !slices.Equal(got, []string{newOneShared.ID, newNear.ID, cardNear.ID}) {
			t.Fatalf("pending = %v, want all three independent cards", got)
		}
	})

	t.Run("explicit_reference_iteration_supersedes_even_with_zero_overlap", func(t *testing.T) {
		t.Parallel()
		sp, db, call := newPendingTestEnv(t)

		sec, err := openSecretStore(sp.dir)
		if err != nil {
			t.Fatal(err)
		}
		mgr := newIntegrationManager(sp, db, sec)
		adapter := &fakeSyncResolvedAdapter{kind: feishuKind, ch: make(chan fakeSyncResolvedCall, 4)}
		mgr.Register(adapter)
		sp.mu.Lock()
		sp.integrations = mgr
		sp.mu.Unlock()

		// Independent sibling card in the same topic that must NEVER be touched.
		sibling, _ := sp.ReplyWithTopic(mainThread, "独立事项：文档要同步翻译英文版吗？", "", []string{"同步翻译", "先只写中文"}, false, nil, SourceMeta{}, false, "产品设计")
		oldV1, _ := sp.ReplyWithTopic(mainThread, "旧版拍板：交互样式选卡片还是列表？", "", []string{"大卡片", "紧凑列表"}, false, nil, SourceMeta{}, false, "产品设计")
		if err := saveIntegrationMessage(db, IntegrationMessage{
			EntryID:    oldV1.ID,
			Kind:       feishuKind,
			ChatID:     "oc_explicit",
			ExternalID: "om_old_v1",
			CreatedAt:  time.Now().Unix(),
		}); err != nil {
			t.Fatal(err)
		}

		// 1) Calico directly quotes oldV1 (--re oldV1.ID) with completely reworded 0%-overlap options:
		//    must supersede oldV1 while leaving unrelated sibling open.
		newV2, _ := sp.ReplyWithTopic(mainThread, "改版拍板：换成更清晰的三种形态。", oldV1.ID, []string{"1px 竖线", "柔和胶囊", "极简纯文字"}, false, nil, SourceMeta{}, false, "产品设计")

		sp.mu.Lock()
		pOldV1 := sp.findEntryLocked(oldV1.ID).Pick
		pSib := sp.findEntryLocked(sibling.ID).Pick
		sp.mu.Unlock()
		if pOldV1 == nil || pOldV1.State != PickStateSuperseded || pOldV1.By != newV2.ID {
			t.Fatalf("direct --re iteration must supersede oldV1, got Pick=%+v", pOldV1)
		}
		if pSib != nil {
			t.Fatalf("unrelated sibling must remain open, got Pick=%+v", pSib)
		}
		select {
		case gotSync := <-adapter.ch:
			if gotSync.receipt.ExternalID != "om_old_v1" {
				t.Fatalf("SyncResolved external ID = %q, want om_old_v1", gotSync.receipt.ExternalID)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for SyncResolved on oldV1")
		}

		// 2) External user message explicitly quoting newV2 (u.Re.Entry == newV2.ID) closes ONLY
		//    newV2, and a reworded follow-up card newV3 replying to u leaves sibling untouched.
		uExtQuote := sayPost(t, call, map[string]any{
			"text":           "把按钮再精简成两个",
			"re":             newV2.ID,
			"source_label":   "飞书 · 产品群",
			"source_channel": "feishu",
		})
		newV3, _ := sp.ReplyWithTopic(mainThread, "终版拍板：精简成两个方向。", uExtQuote, []string{"方案甲", "方案乙"}, false, nil, SourceMeta{}, false, "产品设计")

		sp.mu.Lock()
		pV2After := sp.findEntryLocked(newV2.ID).Pick
		pSibAfter := sp.findEntryLocked(sibling.ID).Pick
		sp.mu.Unlock()
		if pV2After == nil || pV2After.State != "custom" {
			t.Fatalf("quoted newV2 should be settled as custom, got Pick=%+v", pV2After)
		}
		if pSibAfter != nil {
			t.Fatalf("sibling must remain open after external quoted reply to newV2, got Pick=%+v", pSibAfter)
		}
		if got := pendingIDs(t, call); !slices.Equal(got, []string{newV3.ID, sibling.ID}) {
			t.Fatalf("pending = %v, want [%s %s]", got, newV3.ID, sibling.ID)
		}

		// 3) Direct unit check: an open card referenced via user.Re.Entry == cand.ID (even
		//    external) or via descendant chain cand -> note -> u -> newE supersedes cand cleanly
		//    with 0% overlap and compresses chain without touching sibling.
		sp.mu.Lock()
		openCand := sp.addEntryReplyLocked("calico", mainThread, "链路旧卡", "", "", nil, []string{"旧一", "旧二"}, false)
		openCand.Topic = "产品设计"
		note := sp.addEntryReplyLocked("calico", mainThread, "补充说明", "", "", &Quote{Entry: openCand.ID, Who: "Calico", Text: openCand.Text}, nil, false)
		note.Topic = "产品设计"
		uChain := sp.addEntryReLocked("user", mainThread, "按补充说明重出选项", "", "", &Quote{Entry: note.ID, Who: "Calico", Text: note.Text})
		uChain.Topic = "产品设计"
		newChain := sp.addEntryReplyLocked("calico", mainThread, "链路新卡", "", "", &Quote{Entry: uChain.ID, Who: "你", Text: uChain.Text}, []string{"新一", "新二"}, false)
		newChain.Topic = "产品设计"
		closed := sp.supersedeTopicProgressedOptionsLocked(newChain, time.Now())
		pOpenCand := openCand.Pick
		pSibFinal := sp.findEntryLocked(sibling.ID).Pick
		sp.mu.Unlock()
		if !slices.Equal(closed, []string{openCand.ID}) {
			t.Fatalf("descendant-chain explicit iteration closed = %v, want [%s]", closed, openCand.ID)
		}
		if pOpenCand == nil || pOpenCand.State != PickStateSuperseded || pOpenCand.By != newChain.ID {
			t.Fatalf("openCand.Pick = %+v, want superseded by %s", pOpenCand, newChain.ID)
		}
		if pSibFinal != nil {
			t.Fatalf("sibling must still stay open, got Pick=%+v", pSibFinal)
		}
	})
}

func TestOptionSetsSubstantiallyOverlap(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		a, b []string
		want bool
	}{
		{"identical", []string{"合入 main", "继续完善"}, []string{"继续完善", "合入 main"}, true},
		{"expand_2_to_3", []string{"浅色方案", "深色方案"}, []string{"浅色方案", "深色方案", "跟随系统"}, true},
		{"narrow_3_to_2", []string{"1% 金丝雀", "灰度 10%", "直接全量"}, []string{"灰度 10%", "直接全量"}, true},
		{"fuzzy_3_of_4", []string{"A", "B", "C"}, []string{"A", "B", "C", "D"}, true},
		{"zero_overlap", []string{"合入 main", "继续完善"}, []string{"启动调研", "暂不跟进"}, false},
		{"single_generic_shared", []string{"合入 main", "暂缓"}, []string{"启动调研", "暂缓"}, false},
		{"single_option_subset_not_enough", []string{"暂缓"}, []string{"启动调研", "暂缓"}, false},
		{"two_shared_but_non_subset_below_jaccard", []string{"A", "B", "C"}, []string{"A", "B", "D"}, false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := optionSetsSubstantiallyOverlap(tc.a, tc.b); got != tc.want {
				t.Fatalf("optionSetsSubstantiallyOverlap(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
			if got := optionSetsSubstantiallyOverlap(tc.b, tc.a); got != tc.want {
				t.Fatalf("reverse optionSetsSubstantiallyOverlap(%v, %v) = %v, want %v", tc.b, tc.a, got, tc.want)
			}
		})
	}
}

func TestSmartPendingRule3DismissAllBatchIdempotentAndPersisted(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)

	// Seed mixed pending items in chat:main (--opt + --check), a pinned bookmark,
	// a receded --opt item, and an item in another thread.
	eOpt1, _ := sp.Reply(mainThread, "问题 1：发布灰度吗？", "", []string{"发灰度", "暂缓"})
	eChk1, _ := sp.Reply(mainThread, "线下待办：续签测试证书。", "", nil, true)
	eOpt2, _ := sp.Reply(mainThread, "问题 2：清理临时表吗？", "", []string{"清理", "保留"})
	ePinned, _ := sp.Reply(mainThread, "架构长文：钉住留档。", "", nil)
	eOther, _ := sp.Reply("github:org/repo#77", "外部线程选项", "", []string{"同意", "拒绝"})

	// Also seed a receded --opt card (by sending unquoted message right after eRec).
	eRec, _ := sp.Reply(mainThread, "已退居二线的卡片", "", []string{"继续", "算了"})
	call("POST", "/api/super/say", map[string]any{"text": "先看别的"})
	// Pin ePinned so we confirm pinned stays separate from pending and untouched by DismissAll.
	if err := sp.Pin(ePinned.ID, true); err != nil {
		t.Fatalf("pin: %v", err)
	}

	if got := pendingIDs(t, call); !slices.Equal(got, []string{eOpt2.ID, eOpt1.ID, eChk1.ID}) {
		t.Fatalf("pending before dismiss-all = %v, want [%s %s %s]", got, eOpt2.ID, eOpt1.ID, eChk1.ID)
	}

	ch, unsub := sp.subscribe()
	defer unsub()

	// Empty body works and dismisses all currently pending items in chat:main (opt + check).
	req := httptest.NewRequest(http.MethodPost, "/api/super/dismiss-all", nil)
	req.Header.Set("Authorization", "Bearer test-tok")
	rec := call("POST", "/api/super/dismiss-all", nil)
	if rec.Code != 200 {
		t.Fatalf("POST /api/super/dismiss-all status = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK        bool     `json:"ok"`
		Dismissed []string `json:"dismissed"`
		Count     int      `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Count != 3 || !slices.Equal(out.Dismissed, []string{eOpt2.ID, eOpt1.ID, eChk1.ID}) {
		t.Fatalf("dismiss-all response = %+v, want count=3 ids=[%s %s %s]", out, eOpt2.ID, eOpt1.ID, eChk1.ID)
	}
	select {
	case <-ch:
	default:
		t.Fatal("DismissAll did not wake SSE subscriber")
	}

	// Pending is now 0; pinned stays intact; receded card remains receded (still clickable);
	// other-thread card remains open!
	if got := pendingIDs(t, call); len(got) != 0 {
		t.Fatalf("pending after dismiss-all = %v, want empty", got)
	}
	sp.mu.Lock()
	if p := sp.findEntryLocked(eOpt1.ID).Pick; p == nil || p.State != "dismissed" {
		sp.mu.Unlock()
		t.Fatalf("eOpt1.Pick = %+v, want dismissed", p)
	}
	if p := sp.findEntryLocked(eOpt2.ID).Pick; p == nil || p.State != "dismissed" {
		sp.mu.Unlock()
		t.Fatalf("eOpt2.Pick = %+v, want dismissed", p)
	}
	if !sp.st.Dismissed[eChk1.ID] {
		sp.mu.Unlock()
		t.Fatal("eChk1 not marked dismissed")
	}
	if p := sp.findEntryLocked(eRec.ID).Pick; p == nil || p.State != PickStateReceded {
		sp.mu.Unlock()
		t.Fatalf("already-receded card should keep state=receded, got %+v", p)
	}
	if p := sp.findEntryLocked(eOther.ID).Pick; p != nil || sp.st.Dismissed[eOther.ID] {
		sp.mu.Unlock()
		t.Fatalf("other-thread item must not be touched by chat:main dismiss-all")
	}
	sp.mu.Unlock()

	// Idempotent second call returns count=0 with empty JSON array.
	rec2 := call("POST", "/api/super/dismiss-all", map[string]any{"thread": mainThread})
	if rec2.Code != 200 {
		t.Fatalf("second dismiss-all status = %d", rec2.Code)
	}
	var out2 struct {
		OK        bool     `json:"ok"`
		Dismissed []string `json:"dismissed"`
		Count     int      `json:"count"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &out2); err != nil {
		t.Fatal(err)
	}
	if !out2.OK || out2.Count != 0 || out2.Dismissed == nil || len(out2.Dismissed) != 0 {
		t.Fatalf("idempotent dismiss-all = %+v, want ok=true count=0 dismissed=[]", out2)
	}

	// Malformed JSON returns 400.
	badReq := httptest.NewRequest(http.MethodPost, "/api/super/dismiss-all", strings.NewReader("{bad"))
	badReq.Header.Set("Authorization", "Bearer test-tok")
	mux := http.NewServeMux()
	sp.s.superRoutes(mux)
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != 400 {
		t.Fatalf("malformed dismiss-all status = %d, want 400", badRec.Code)
	}
	_ = req

	// Persists immediately across SQLite reload without needing extra flush.
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	srv2 := &Server{token: "test-tok", home: sp.dir, web: fstest.MapFS{}}
	sp2 := &Super{s: srv2, db: db, dir: sp.dir, st: reloaded, subs: map[chan struct{}]bool{}}
	srv2.sup = sp2
	snap := srv2.superState(t.Context())
	if len(snap.Pending) != 0 {
		t.Fatalf("reloaded pending after dismiss-all = %+v, want empty", snap.Pending)
	}
	if len(reloaded.Pinned) != 1 || reloaded.Pinned[0] != ePinned.ID {
		t.Fatalf("reloaded pinned after dismiss-all = %v, want [%s]", reloaded.Pinned, ePinned.ID)
	}
}

func TestSmartPendingWebUIContractsAndBehaviorJS(t *testing.T) {
	t.Parallel()
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();

// 1) CSS contracts
assert.ok(cssSrc.includes(".decision-wrap.is-receded > .reply-opts"), "receded options CSS present");
assert.ok(cssSrc.includes(".pending-more-menu {"), "overflow menu CSS present");

// 2) Load real i18n.js + app.js in lightweight VM
function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}
function makeEl(id = "") {
  const attrs = new Map();
  const listeners = new Map();
  const el = {
    id, tagName: "DIV", hidden: false, disabled: false, checked: false, open: false,
    value: "", textContent: "", _innerHTML: "", className: "", title: "",
    style: { setProperty() {}, removeProperty() {} }, dataset: {},
    classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollLeft: 0, scrollHeight: 400, clientHeight: 400,
    offsetWidth: 400, offsetParent: {}, isConnected: true, firstElementChild: null,
    _qs: {}, _qsa: {},
    get innerHTML() { return el._innerHTML; },
    set innerHTML(v) { el._innerHTML = String(v || ""); },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = listeners.get(t); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    closest() { return null; },
    contains() { return false; },
    append() {}, prepend() {}, remove() {}, after() {}, before() {}, insertBefore() {},
    focus() {}, click() {}, scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
    parentElement: null,
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
const els = new Map();
function getEl(sel) {
  const key = sel.startsWith("#") ? sel : "#" + sel;
  if (!els.has(key)) {
    const el = makeEl(key);
    el.parentElement = makeEl(key + ":parent");
    els.set(key, el);
  }
  return els.get(key);
}
for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = formSel === "#td-composer" ? getEl("#td-send") : makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");

const fetchCalls = [];
const storage = new Map();
const sandbox = {
  console, setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0, clearInterval() {}, queueMicrotask, Promise, URL, URLSearchParams,
  Math, Date, JSON, Map, Set, WeakMap, RegExp, Error, Number, String, Boolean, Array, Object, Symbol,
  Blob, Uint8Array, TextEncoder, atob, AbortController,
  HTMLDialogElement: { prototype: {} },
  crypto: { randomUUID: () => "smart-pending-uuid" },
  navigator: { userAgent: "Mozilla/5.0", platform: "MacIntel", language: "zh-CN", clipboard: { writeText: async () => {} } },
  location: { hash: "#/calico", search: "", pathname: "/", href: "http://127.0.0.1:7788/#/calico", origin: "http://127.0.0.1:7788" },
  history: { state: {}, replaceState() {}, pushState() {}, back() {} },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  requestAnimationFrame: (fn) => { fn(0); return 1; },
  cancelAnimationFrame() {},
  performance: { now: () => Date.now() },
  CSS: { escape: (s) => String(s), supports: () => true },
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  isSecureContext: true,
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  EventSource: class { addEventListener() {} close() {} },
  fetch: async (url, init = {}) => {
    const body = init.body ? JSON.parse(init.body) : null;
    fetchCalls.push({ url, method: init.method || "GET", body });
    const mkResp = (obj) => ({ ok: true, status: 200, json: async () => obj, text: async () => JSON.stringify(obj) });
    if (url === "/api/super/say") return mkResp({ entry: "e999", trigger: "t999", ...(body?.pick ? { picked: true } : {}) });
    if (url === "/api/super/dismiss-all") return mkResp({ ok: true, dismissed: ["e1", "e2"], count: 2 });
    return mkResp({ ok: true });
  },
  document: {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false,
    title: "Calico",
    activeElement: null,
    head: makeEl("head"),
    hasFocus: () => true,
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => { const e = makeEl(); e.tagName = tag.toUpperCase(); return e; },
    addEventListener() {},
    removeEventListener() {},
  },
  addEventListener() {},
  removeEventListener() {},
  dispatchEvent() {},
  innerWidth: 1440,
  innerHeight: 900,
};
sandbox.window = sandbox;
sandbox.globalThis = sandbox;

const exposed = appSrc.replace(
  "  boot();\n})();",
  "  globalThis.__test = { setSup: (s) => { sup = normSup(s); }, setState: (st) => { localState = st; state = mergedState(); }, setView: (v) => { view = v; }, setPendingOpen: (v) => { pendingOpen = !!v; renderPendingBar(); }, replyOptsMarkup, renderPendingBar, dismissAllPending, activePending, sendSuper, syncNavPendingBadge, clearLocal: () => { dismissedLocal.clear(); pickedReplyOpts.clear(); pendingSays.length = 0; } };\n})();"
);
vm.runInNewContext(i18nSrc, sandbox);
vm.runInNewContext(exposed, sandbox);
const T = sandbox.__test;

(async () => {
  T.setView("calico");
  const now = Date.now();
  const iso = (deltaMs) => new Date(now + deltaMs).toISOString();

  // A) Rule 1: quoted text reply receipts for --opt and --check (zh + en)
  const optEntry = { id: "e10", role: "calico", text: "要发布吗？", at: iso(-60000), options: ["发布", "暂缓"], pick: { state: "custom", text: "明天再发", at: iso(-10000) } };
  const chkReplied = { id: "e11", role: "calico", text: "请手动续签证书", at: iso(-60000), check: true, pick: { state: "custom", text: "已续签", at: iso(-5000) } };
  const chkDismissed = { id: "e12", role: "calico", text: "请审批工单", at: iso(-60000), check: true };
  T.setSup({ router: { alive: true, status: "idle" }, entries: [optEntry, chkReplied, chkDismissed], pending: [], pinned: [], workers: [] });

  const optZh = T.replyOptsMarkup(optEntry, 0, [optEntry], new Set());
  assert.ok(optZh.includes("is-replied") && optZh.includes("已文字回复"), "zh --opt custom receipt shows 已文字回复: " + optZh);
  // Its options still take a click; not once it is settled another way, nor where an external approval is involved.
  const repickable = (e, all = [e]) => T.replyOptsMarkup(e, all.length - 1, all, new Set()).includes('<button type="button" class="rr-orig-opt" data-opt="发布">');
  const settled = (id, pick, more) => ({ ...optEntry, id, pick: { at: iso(-5000), ...pick }, ...more });
  const approval = settled("e17", { state: "custom", text: "先改一下" }, { approval_action: "external" });
  assert.ok(repickable(optEntry), "answered in words: " + optZh);
  assert.ok(!repickable(settled("e13", { state: "picked", text: "发布" })));
  assert.ok(!repickable(settled("e14", { state: "dismissed" })));
  assert.ok(!repickable(settled("e15", { state: "superseded", by: "e16" })));
  assert.ok(!repickable(approval));
  assert.ok(!repickable(settled("e18", { state: "custom", text: "等等" }, { re: { entry: "e17" } }), [approval, settled("e18", { state: "custom", text: "等等" }, { re: { entry: "e17" } })]));

  // An answer in place shows what came attached to it, which its message shows nowhere else.
  const img = "/tmp/up/shot.png", doc = "/tmp/up/report.pdf";
  const inPlace = (text) => T.replyOptsMarkup(settled("e19", { state: "custom", in_place: true, text }), 0, [settled("e19", { state: "custom", in_place: true, text })], new Set());
  const withBoth = inPlace("按截图改\n附件：\n" + img + "\n" + doc);
  assert.ok(/<div class="rr-custom-note">按截图改<\/div><div class="rr-media">.*data-img="\/tmp\/up\/shot\.png".*data-open-file="\/tmp\/up\/report\.pdf".*rr-body-cap/.test(withBoth), withBoth);
  const onlyImg = inPlace("附件：\n" + img);
  assert.ok(onlyImg.includes('<span class="rr-val">附件消息</span>') && !onlyImg.includes("rr-custom-note") && onlyImg.includes('data-img="' + img + '"'), onlyImg);
  assert.ok(!inPlace("按 C 处理").includes("rr-media"));
  const chkRepliedZh = T.replyOptsMarkup(chkReplied, 0, [chkReplied], new Set());
  assert.ok(chkRepliedZh.includes("reply-ack-done") && chkRepliedZh.includes("is-replied") && chkRepliedZh.includes("已文字回复"), "zh --check quoted receipt shows 已文字回复: " + chkRepliedZh);
  const chkDismissedZh = T.replyOptsMarkup(chkDismissed, 0, [chkDismissed], new Set());
  assert.ok(chkDismissedZh.includes("reply-ack-done") && chkDismissedZh.includes("已处理") && !chkDismissedZh.includes("已文字回复"), "zh --check dismissed keeps 已处理: " + chkDismissedZh);

  sandbox.CalicoI18n.setLang("en");
  assert.ok(T.replyOptsMarkup(optEntry, 0, [optEntry], new Set()).includes("Replied"), "en --opt custom receipt shows Replied");
  assert.ok(T.replyOptsMarkup(chkReplied, 0, [chkReplied], new Set()).includes("Replied"), "en --check quoted receipt shows Replied");
  assert.ok(T.replyOptsMarkup(chkDismissed, 0, [chkDismissed], new Set()).includes("Done"), "en --check dismissed keeps Done");
  sandbox.CalicoI18n.setLang("zh");

  // B) Rule 2: receded --opt renders dimmed clickable buttons + optimistic recede only hits immediate <5m --opt
  const recededEntry = { id: "e20", role: "calico", text: "选哪个方案？", at: iso(-30000), options: ["方案 A", "方案 B"], pick: { state: "receded", at: iso(-5000) } };
  const recHtml = T.replyOptsMarkup(recededEntry, 0, [recededEntry], new Set());
  assert.ok(recHtml.includes('class="decision-wrap is-receded"'), "receded card wears .is-receded wrapper");
  assert.ok(recHtml.includes('class="reply-opts is-receded"'), "receded options row wears .is-receded");
  assert.ok(recHtml.includes('<button type="button" class="reply-opt" data-opt="方案 A">'), "receded option buttons stay enabled and clickable");

  // Optimistic Rule 2: two pending cards [e30 (2m ago), e31 (30s ago)] -> unquoted sendSuper recedes ONLY e31
  T.clearLocal();
  const e30 = { id: "e30", role: "calico", text: "旧异步待办", at: iso(-120000), options: ["A", "B"] };
  const e31 = { id: "e31", role: "calico", text: "刚刚的提问", at: iso(-30000), options: ["C", "D"] };
  T.setSup({
    router: { alive: true, status: "idle" },
    entries: [e30, e31],
    pending: [
      { id: "e30", at: e30.at, summary: "旧异步待办", options: ["A", "B"] },
      { id: "e31", at: e31.at, summary: "刚刚的提问", options: ["C", "D"] },
    ],
    pinned: [],
    workers: [],
  });
  await T.sendSuper("按 C 处理吧", null, false);
  assert.deepEqual(T.activePending().map((p) => p.id), ["e30"], "optimistic unquoted send recedes ONLY immediate e31 and preserves earlier e30");

  // Optimistic Rule 2 boundary: >5m old immediately-preceding --opt stays pending!
  T.clearLocal();
  const eOld = { id: "e32", role: "calico", text: "6 分钟前的问题", at: iso(-6 * 60000), options: ["好", "不"] };
  T.setSup({
    router: { alive: true, status: "idle" },
    entries: [eOld],
    pending: [{ id: "e32", at: eOld.at, summary: "6 分钟前的问题", options: ["好", "不"] }],
    pinned: [],
    workers: [],
  });
  await T.sendSuper("顺便查个事", null, false);
  assert.deepEqual(T.activePending().map((p) => p.id), ["e32"], ">5m --opt must stay pending on optimistic unquoted send");

  // C) Rule 3: Pending bar「全部略过 / Dismiss all」appears when total >= 2 (unified queue incl. later) and clears all in one click
  T.clearLocal();
  fetchCalls.length = 0;
  // Single item -> shows one-click done, NO dismiss-all button!
  T.setSup({
    router: { alive: true, status: "idle" },
    entries: [
      { id: "e2", role: "calico", text: "唯一待处理", at: iso(-60000), options: ["是", "否"] },
    ],
    pending: [{ id: "e2", at: iso(-60000), summary: "唯一待处理", options: ["是", "否"], kind: "opt" }],
    workers: [],
  });
  T.renderPendingBar();
  assert.ok(!getEl("#pending-bar").innerHTML.includes("data-dismiss-all"), "must NOT show dismiss-all when total === 1");

  // 1 opt + 1 later (total === 2 in unified queue) -> collapsed bar stays quiet, expanded overflow menu exposes 全部不处理!
  T.setSup({
    router: { alive: true, status: "idle" },
    entries: [
      { id: "e1", role: "calico", text: "普通稍后看消息", at: iso(-30000) },
      { id: "e2", role: "calico", text: "待拍板问题", at: iso(-60000), options: ["是", "否"] },
    ],
    pending: [
      { id: "e2", at: iso(-60000), summary: "待拍板问题", options: ["是", "否"], kind: "opt" },
      { id: "e1", at: iso(-30000), summary: "普通稍后看消息", kind: "later" },
    ],
    workers: [],
  });
  T.renderPendingBar();
  assert.ok(getEl("#pending-bar").innerHTML.includes('data-goto-pending="e2"'), "opt outranks newer later in unified bar");
  assert.ok(!getEl("#pending-bar").innerHTML.includes("data-dismiss-all"), "A3: collapsed bar must keep dismiss-all tucked into overflow menu");

  // P === 2 -> expanded list renders ⋯ popover menu with「全部不处理」in zh and「Dismiss all」in en!
  T.setSup({
    router: { alive: true, status: "idle" },
    entries: [
      { id: "e1", role: "calico", text: "待处理一", at: iso(-90000), options: ["好", "否"] },
      { id: "e2", role: "calico", text: "待处理二", at: iso(-60000), check: true },
    ],
    pending: [
      { id: "e1", at: iso(-90000), summary: "待处理一", options: ["好", "否"] },
      { id: "e2", at: iso(-60000), summary: "待处理二", check: true },
    ],
    pinned: [],
    workers: [],
  });
  T.setPendingOpen(true);
  const listZh = getEl("#pending-list").innerHTML;
  assert.ok(listZh.includes('id="pending-more-btn"') && listZh.includes('id="pending-more-menu" popover="auto"'), "zh expanded list renders native popover overflow menu");
  assert.ok(listZh.includes('class="pending-menu-item" data-dismiss-all') && listZh.includes(">全部不处理<"), "zh overflow menu shows 全部不处理: " + listZh);
  assert.ok(listZh.includes('aria-label="全部不处理（2 条）"'), "zh aria-label preserves visible label");

  sandbox.CalicoI18n.setLang("en");
  T.renderPendingBar();
  const listEn = getEl("#pending-list").innerHTML;
  assert.ok(listEn.includes('class="pending-menu-item" data-dismiss-all') && listEn.includes(">Dismiss all<"), "en overflow menu shows Dismiss all: " + listEn);
  assert.ok(listEn.includes('aria-label="Dismiss all (2 items)"'), "en aria-label preserves visible label");
  sandbox.CalicoI18n.setLang("zh");

  await T.dismissAllPending();
  const batchCall = fetchCalls.find((c) => c.url === "/api/super/dismiss-all");
  assert.ok(batchCall && batchCall.method === "POST", "dismissAllPending POSTs /api/super/dismiss-all");
  assert.equal(T.activePending().length, 0, "activePending drops to 0 immediately");
  assert.equal(getEl("#pending-wrap").hidden, true, "pending bar hides immediately at 0");
  assert.equal(getEl("#nav-pending").hidden, true, "sidebar pending badge hides immediately at 0");

  console.log("ALL SMART PENDING WEB UI TESTS PASSED");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("smart pending web UI test failed: %v\n%s", err, out)
	}
}

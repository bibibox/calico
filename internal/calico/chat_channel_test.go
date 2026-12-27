package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

// fakeILink is WeChat with the messages of one user; a poll position is how
// many of them the hub has had.
type fakeILink struct {
	mu     sync.Mutex
	texts  []string
	polls  int
	fail   int
	again  bool
	refuse bool
	sent   []string
}

func (f *fakeILink) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path != "/ilink/bot/getupdates" {
		if f.refuse && r.URL.Path == "/ilink/bot/sendmessage" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/ilink/bot/sendmessage" {
			var req ilinkSendMessageReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.sent = append(f.sent, req.Msg.ItemList[0].TextItem.Text)
		}
		_, _ = w.Write([]byte(`{"ret":0,"typing_ticket":"t"}`))
		return
	}
	f.polls++
	if f.fail > 0 {
		f.fail--
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	var req ilinkGetUpdatesReq
	_ = json.NewDecoder(r.Body).Decode(&req)
	from, _ := strconv.Atoi(req.GetUpdatesBuf)
	if f.again {
		f.again, from = false, 0
	}
	msgs := []map[string]any{}
	for i := from; i < len(f.texts); i++ {
		msgs = append(msgs, map[string]any{"message_id": 100 + i, "from_user_id": "owner@im.wechat", "context_token": "ctx", "message_type": 1,
			"item_list": []any{map[string]any{"type": 1, "text_item": map[string]any{"text": f.texts[i]}}}})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ret": 0, "get_updates_buf": strconv.Itoa(len(f.texts)), "msgs": msgs})
}

// chatEnv is a hub connected to a fake chat service by the manager's own loop.
type chatEnv struct {
	t      *testing.T
	kind   string
	sp     *Super
	mgr    *IntegrationManager
	mu     *sync.Mutex // of the fields below
	polls  *int
	fail   *int
	again  *bool
	refuse *bool
	shown  func() int      // messages sent, and those whose buttons were removed
	texts  func() []string // messages sent
	say    func(text string)
}

func forEachChatChannel(t *testing.T, test func(t *testing.T, c *chatEnv)) {
	shortSleep := func(ctx context.Context, _ time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Millisecond):
			return nil
		}
	}
	start := func(t *testing.T, c *chatEnv) {
		c.t = t
		c.sp.s = &Server{token: "test-tok", home: c.sp.dir, web: fstest.MapFS{}, sup: c.sp}
		c.sp.subs = map[chan struct{}]bool{}
		c.sp.st.Settings.RouterKind = "claude"
		c.mgr.backoffSchedule = []time.Duration{5 * time.Millisecond}
		t.Cleanup(func() { c.sp.waitMemorySnapshots(nil) })
		ctx, cancel := context.WithCancel(context.Background())
		c.mgr.Start(ctx)
		t.Cleanup(func() { cancel(); c.mgr.Stop(3 * time.Second) })
		test(t, c)
	}
	t.Run(telegramKind, func(t *testing.T) {
		bot := &fakeBotAPI{id: 1}
		sp, mgr, tg, _ := setupTelegramTestEnv(t, bot.ServeHTTP)
		tg.sleepFn = shortSleep
		enableTelegram(t, mgr, "1:TOKEN", 777)
		var updates int64
		start(t, &chatEnv{kind: telegramKind, sp: sp, mgr: mgr, mu: &bot.mu, polls: &bot.polls, fail: &bot.fail, again: &bot.again, refuse: &bot.refuse,
			shown: func() int { return int(bot.sent) + len(slices.Compact(slices.Sorted(slices.Values(bot.cleared)))) },
			texts: func() []string { return slices.Clone(bot.texts) },
			say:   func(text string) { updates++; bot.say(updates, 777, text) }})
	})
	t.Run(wechatKind, func(t *testing.T) {
		wx := &fakeILink{}
		sp, mgr, a, _, _ := setupWeChatTestEnv(t, wx.ServeHTTP)
		a.sleepFn = shortSleep
		enabled := true
		if _, err := mgr.Save(wechatKind, SaveRequest{Enabled: &enabled, Config: json.RawMessage(`{"ilink_bot_id":"bot@im.bot","ilink_user_id":"owner@im.wechat"}`),
			Secrets: map[string]string{"bot_token": "tok", "context_token": "ctx"}}); err != nil {
			t.Fatal(err)
		}
		start(t, &chatEnv{kind: wechatKind, sp: sp, mgr: mgr, mu: &wx.mu, polls: &wx.polls, fail: &wx.fail, again: &wx.again, refuse: &wx.refuse,
			shown: func() int { return len(wx.sent) },
			texts: func() []string { return slices.Clone(wx.sent) },
			say:   func(text string) { wx.mu.Lock(); wx.texts = append(wx.texts, text); wx.mu.Unlock() }})
	})
}

// send has Calico write to the chat: a card if it has options.
func (c *chatEnv) send(text string, opts ...string) *Entry {
	c.t.Helper()
	c.sp.mu.Lock()
	e := c.sp.addEntryReplyLocked("calico", mainThread, text, "", "", nil, opts, false)
	if strings.HasPrefix(text, "额度") {
		e.Tone = "quota-switch"
		for _, o := range opts {
			e.SwitchOptions = append(e.SwitchOptions, RouterSwitchOption{Label: o, Kind: "codex", Model: "gpt-5.4"})
		}
	}
	sent := *e
	c.sp.mu.Unlock()
	sent.replyChannel = c.kind
	c.mgr.SendReply(context.Background(), &sent, "")
	return e
}

func (c *chatEnv) picked(e *Entry) string {
	c.sp.mu.Lock()
	defer c.sp.mu.Unlock()
	if p := c.sp.findEntryLocked(e.ID).Pick; p != nil && p.State == "picked" {
		return p.Text
	}
	return ""
}

// sayPlain says text and returns the message it became.
func (c *chatEnv) sayPlain(text string) (user *Entry) {
	c.t.Helper()
	c.sp.mu.Lock()
	before := len(c.sp.st.Entries)
	c.sp.mu.Unlock()
	c.say(text)
	waitUntil(c.t, 5*time.Second, "the message "+text, func() bool {
		c.sp.mu.Lock()
		defer c.sp.mu.Unlock()
		for _, e := range c.sp.st.Entries[before:] {
			if e.Role == "user" && e.Text == text {
				user = e
			}
		}
		return user != nil
	})
	return user
}

// repeat fails a poll, for the manager to reconnect, and has the next one bring
// all messages again.
func (c *chatEnv) repeat() {
	c.t.Helper()
	c.settle() // what the last message did to its card is done
	c.mu.Lock()
	*c.fail, *c.again = 1, true
	before := c.shown()
	c.mu.Unlock()
	c.settle()
	c.mu.Lock()
	defer c.mu.Unlock()
	if n := c.shown() - before; n != 0 {
		c.t.Errorf("a repeated message sent or changed %d messages in the chat", n)
	}
}

func (c *chatEnv) settle() {
	c.t.Helper()
	c.mu.Lock()
	n := *c.polls
	c.mu.Unlock()
	waitUntil(c.t, 5*time.Second, "more polls", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return *c.fail == 0 && !*c.again && *c.polls > n+3
	})
}

func TestChatChannelRepeatedMessageAnswersNothing(t *testing.T) {
	forEachChatChannel(t, func(t *testing.T, c *chatEnv) {
		a := c.send("发布吗？", "发", "不发")
		c.say("1")
		waitUntil(t, 5*time.Second, "the pick", func() bool { return c.picked(a) == "发" })

		quota := c.send("额度已满", "切到 Codex")
		c.repeat()
		if got := c.picked(quota); got != "" {
			t.Fatalf("the old number switched the engine: %s", got)
		}
		c.say("1")
		waitUntil(t, 5*time.Second, "the engine", func() bool { return c.picked(quota) == "切到 Codex" })

		next := c.send("发给客户吗？", "发", "不发")
		c.repeat()
		if got := c.picked(next); got != "" {
			t.Fatalf("the number for the engine answered the next card: %s", got)
		}
	})
}

func TestChatChannelNumberAnswersOnlyTheLastMessage(t *testing.T) {
	forEachChatChannel(t, func(t *testing.T, c *chatEnv) {
		older := c.send("发给客户吗？", "发", "不发")
		newer := c.send("发布吗？", "好", "不好")
		c.sp.mu.Lock()
		newer.Re = &Quote{Entry: older.ID, Who: "Calico", Text: older.Text}
		newer.Pick = &DecisionPick{State: "picked", Text: "好", At: time.Now()} // on the page
		c.sp.mu.Unlock()
		c.sayPlain("1")
		c.sp.mu.Lock()
		if said := c.sp.st.Triggers[len(c.sp.st.Triggers)-1].Text; !strings.Contains(said, newer.Text) {
			t.Errorf("the assistant gets %q, want the card it was for with it", said)
		}
		if !slices.ContainsFunc(c.sp.pendingLocked(time.Now()), func(p PendingItem) bool { return p.ID == older.ID }) {
			t.Errorf("a number for a closed card settled the one that card replied to: %+v", older.Pick)
		}
		c.sp.mu.Unlock()

		card := c.send("部署吗？", "部署", "不部署")
		c.send("顺便一提：1. 日志已清 2. 磁盘还剩一半")
		if m := c.sayPlain("1"); m.Re != nil {
			t.Errorf("quote = %+v, want none", m.Re)
		}

		last := c.send("回滚吗？", "回滚", "不回滚")
		c.mu.Lock()
		*c.refuse = true
		c.mu.Unlock()
		lost := c.send("重启吗？", "重启", "不重启") // may have arrived all the same
		c.sayPlain("1")
		for _, e := range []*Entry{older, card, last, lost} {
			if got := c.picked(e); got != "" {
				t.Errorf("%q was answered: %s", e.Text, got)
			}
		}
	})
}

func TestChatChannelCardSentAgainIsTheLast(t *testing.T) {
	forEachChatChannel(t, func(t *testing.T, c *chatEnv) {
		c.mu.Lock()
		*c.refuse = true
		c.mu.Unlock()
		again := c.send("发布吗？", "发", "不发")
		c.mu.Lock()
		*c.refuse = false
		c.mu.Unlock()
		other := c.send("发给客户吗？", "发送", "不发送")
		c.mgr.SendNotices(context.Background(), []notice{{entryID: again.ID, text: again.Text, options: again.Options, targetChannel: c.kind}}, "")
		c.say("1")
		waitUntil(t, 5*time.Second, "an answer", func() bool { return c.picked(again) != "" || c.picked(other) != "" })
		if got := c.picked(other); got != "" {
			t.Fatalf("the card above the last one was answered: %s", got)
		}
	})
}

func TestChatChannelSendsOneAtATime(t *testing.T) {
	forEachChatChannel(t, func(t *testing.T, c *chatEnv) {
		sent := func() []string { c.mu.Lock(); defer c.mu.Unlock(); return c.texts() }
		long := make(chan struct{})
		go func() { defer close(long); c.send(strings.Repeat("字", 40000), "好", "不好") }()
		waitUntil(t, 5*time.Second, "the first part", func() bool { return len(sent()) > 0 })
		aside := c.send("插一句")
		<-long
		texts := sent()
		if n := len(texts); n < 10 || !strings.Contains(texts[n-2], "回复序号") || !strings.Contains(texts[n-1], "插一句") {
			t.Fatalf("%d messages, the last two %.40q and %.40q; want the long one whole, then the other", n, texts[max(0, n-2)], texts[n-1])
		}
		if last := c.mgr.lastSent(c.kind); last == nil || last.EntryID != aside.ID {
			t.Fatalf("last sent = %+v, want the last message in the chat", last)
		}
	})
}

// An answer that fails at once and with the next batch arrives once the service
// is back, and only there; one that never gets through is given up.
func TestChatChannelPinnedAnswerIsTriedAgain(t *testing.T) {
	forEachChatChannel(t, func(t *testing.T, c *chatEnv) {
		asked := c.sayPlain("看一下")
		refuse := func(v bool) { c.mu.Lock(); *c.refuse = v; c.mu.Unlock() }
		queued := func() int { c.sp.mu.Lock(); defer c.sp.mu.Unlock(); return len(c.sp.notifyBuf) }
		answer := func(text string) {
			refuse(true)
			c.sp.Reply(mainThread, text, asked.ID, nil)
			waitUntil(t, 5*time.Second, "the direct send to fail", func() bool {
				c.sp.mu.Lock()
				defer c.sp.mu.Unlock()
				return len(c.sp.notifyBuf) == 1 && c.sp.notifyBuf[0].instant == instantNoticeFailed
			})
		}
		batch := func() {
			c.sp.mu.Lock()
			c.sp.notifyAt = time.Time{}
			c.sp.mu.Unlock()
			c.sp.sendNotifications()
		}
		answer("结论在这里")
		batch()
		refuse(false)
		batch()
		batch()
		c.mu.Lock()
		got := strings.Count(strings.Join(c.texts(), "|"), "结论在这里")
		c.mu.Unlock()
		if got != 1 || queued() != 0 {
			t.Fatalf("the answer arrived %d times, %d still queued; want once", got, queued())
		}
		answer("送不出去")
		for range pinnedNoticeTries {
			if queued() != 1 {
				t.Fatal("given up too early")
			}
			batch()
		}
		if n := queued(); n != 0 {
			t.Fatalf("%d still queued after %d batches", n, pinnedNoticeTries)
		}

		// Nor is one sent that was answered meanwhile, or whose channel went off.
		var hooked atomic.Int32
		hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hooked.Add(1) }))
		defer hook.Close()
		c.sp.mu.Lock()
		c.sp.st.Settings.NotifyWebhook = hook.URL
		c.sp.mu.Unlock()
		refuse(true)
		card, _ := c.sp.Reply(mainThread, "发布吗？", asked.ID, []string{"发", "不发"})
		waitUntil(t, 5*time.Second, "the card to fail", func() bool {
			c.sp.mu.Lock()
			defer c.sp.mu.Unlock()
			return len(c.sp.notifyBuf) == 1 && c.sp.notifyBuf[0].instant == instantNoticeFailed
		})
		batch()
		c.sp.mu.Lock()
		card.Pick = &DecisionPick{State: "picked", Text: "发", At: time.Now()} // on the page
		c.sp.mu.Unlock()
		refuse(false)
		batch()
		answer("私聊里的结论")
		off := false
		if _, err := c.mgr.Save(c.kind, SaveRequest{Enabled: &off}); err != nil {
			t.Fatal(err)
		}
		refuse(false)
		batch()
		c.mu.Lock()
		sent := strings.Join(c.texts(), "|")
		c.mu.Unlock()
		if strings.Contains(sent, "发布吗") || strings.Contains(sent, "私聊里的结论") || hooked.Load() != 0 || queued() != 0 {
			t.Fatalf("sent %q, to the webhook %d, queued %d; want nothing of the two", sent, hooked.Load(), queued())
		}
	})
}

// One message the service always refuses keeps back neither those before it nor
// those behind it.
func TestPinnedNoticeRefusedHoldsUpNoOther(t *testing.T) {
	bot := &fakeBotAPI{id: 1}
	sp, mgr, _, _ := setupTelegramTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "坏的") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		bot.ServeHTTP(w, r)
	})
	enableTelegram(t, mgr, "1:TOKEN", 777)
	sp.mu.Lock()
	for _, text := range []string{"前面的", "坏的", "后面的"} {
		sp.publishEntryLocked(&Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Text: text, Options: []string{"好", "不好"}, At: time.Now().Add(time.Second), replyChannel: telegramKind}, false)
	}
	sp.mu.Unlock()
	for range pinnedNoticeTries + 1 {
		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()
	}
	// The first batch stops at the bad one, so what went before it comes twice.
	all := strings.Join(bot.texts, "|")
	if before, behind := strings.Count(all, "前面的"), strings.Count(all, "后面的"); before > 2 || before == 0 || behind != 1 || len(sp.notifyBuf) != 0 {
		t.Fatalf("before it %d times, behind it %d, %d queued; want at most 2, 1 and none", before, behind, len(sp.notifyBuf))
	}
}

func TestTelegramQuotesAndRepeatedTaps(t *testing.T) {
	bot := &fakeBotAPI{id: 1}
	sp, mgr, tg, _ := setupTelegramTestEnv(t, bot.ServeHTTP)
	enableTelegram(t, mgr, "1:TOKEN", 777)
	c := &chatEnv{t: t, kind: telegramKind, sp: sp, mgr: mgr}
	client, _ := tg.getHTTPClient("", false)
	cfg := parseTelegramConfig(mgr.ConfigSnapshot(telegramKind).Config)
	sink := &managerSink{mgr: mgr, kind: telegramKind}
	chat, owner := telegramChat{ID: 777, Type: "private"}, &telegramUser{ID: 777}
	quote := func(id int64, text string, quoted telegramMessage) {
		t.Helper()
		if _, err := tg.handleMessage(context.Background(), client, "1:TOKEN", cfg, 1, &telegramMessage{MessageID: id, Chat: chat, From: owner, Text: text, ReplyToMessage: &quoted}, sink); err != nil {
			t.Fatal(err)
		}
	}

	c.send("发布吗？", "发", "不发") // 901
	quote(1001, "先等等", telegramMessage{MessageID: 901})
	if len(bot.cleared) != 1 || bot.cleared[0] != 901 {
		t.Errorf("buttons removed from %v, want those of the card answered in words", bot.cleared)
	}

	c.send(strings.Repeat("字", 9000)) // in parts, from 902
	quote(1002, "这句什么意思", telegramMessage{MessageID: 902, From: &telegramUser{ID: 1, IsBot: true}, Text: "第一段"})
	if last := sp.st.Triggers[len(sp.st.Triggers)-1]; !strings.Contains(last.Text, "第一段") || !strings.Contains(last.Text, "这句什么意思") {
		t.Errorf("the assistant gets %q, want the quoted part with it", last.Text)
	}

	card := c.send("部署吗？", "部署", "不部署")
	tap := &telegramCallbackQuery{ID: "x", From: owner, Data: "opt:" + card.ID + ":1", Message: &telegramMessage{MessageID: 900 + bot.sent, Chat: chat}}
	first := tg.handleCallbackQuery(context.Background(), client, "1:TOKEN", cfg, 1, tap, sink)
	if again := tg.handleCallbackQuery(context.Background(), client, "1:TOKEN", cfg, 1, tap, sink); !first || again {
		t.Errorf("tap = %v, the same again = %v; want only the first to count", first, again)
	}
}

func TestChatChannelWaitingReplyStopsWithTheChannel(t *testing.T) {
	forEachChatChannel(t, func(t *testing.T, c *chatEnv) {
		turn := sendTurn(nil)
		if c.kind == telegramKind {
			turn = c.sp.telegram.sending
		} else {
			turn = c.sp.wechat.sending
		}
		_, done, err := turn.take(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		sent := make(chan struct{})
		go func() { defer close(sent); c.send("在排队") }()
		time.Sleep(50 * time.Millisecond) // it waits by now
		off := false
		if _, err := c.mgr.Save(c.kind, SaveRequest{Enabled: &off, ClearSecret: true}); err != nil {
			t.Fatal(err)
		}
		done()
		<-sent
		c.mu.Lock()
		defer c.mu.Unlock()
		if got := c.texts(); len(got) != 0 {
			t.Fatalf("sent %q after the channel was cleared", got)
		}
	})
}

func TestSendTurnTimesTheSendingNotTheWait(t *testing.T) {
	turn := make(sendTurn, 1)
	short, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	ctx, done, err := turn.take(short)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := turn.take(short); err == nil {
		t.Fatal("two at a time")
	}
	if until, _ := ctx.Deadline(); ctx.Err() != nil || time.Until(until) < channelSendTimeout/2 {
		t.Fatalf("the sending ends with the wait: %v, until %v", ctx.Err(), until)
	}
	done()
	if _, _, err := turn.take(context.Background()); err != nil || ctx.Err() == nil {
		t.Fatalf("after done: turn %v, sending %v; want it free and the sending over", err, ctx.Err())
	}
}

func TestLastSentGoesByDelivery(t *testing.T) {
	_, mgr, _, _ := setupTelegramTestEnv(t, func(http.ResponseWriter, *http.Request) {})
	base := time.Now().Truncate(time.Second)
	want := func(at int, entryID string) {
		t.Helper()
		if last := mgr.lastSent("x"); last == nil || last.EntryID != entryID || last.CreatedAt != base.Add(time.Duration(at)*time.Second).Unix() {
			t.Fatalf("last sent = %+v, want %s at %d", last, entryID, at)
		}
	}
	remember := func(at int, entryID, messageID string) {
		mgr.nowFn = func() time.Time { return base.Add(time.Duration(at) * time.Second) }
		mgr.rememberSent("x", entryID, "chat", messageID)
	}
	remember(0, "a", unsentMessage)
	remember(10, "b", "m1")
	want(10, "b")
	remember(20, "a", "m2") // delivered only now: what was typed until then is not for it
	want(20, "a")
	remember(-30, "c", "m3") // the clock was set back
	want(-30, "c")
	// SendReply saves its receipt once more, maybe after the next message went out.
	if err := saveIntegrationMessage(mgr.db, IntegrationMessage{EntryID: "a", Kind: "x", ChatID: "chat", ExternalID: "m2"}); err != nil {
		t.Fatal(err)
	}
	want(-30, "c")
}

// The batch being handled as another account is bound must not leave it the old
// one's context token or poll position.
func TestWeChatOldLoopStoresNothingForTheNewAccount(t *testing.T) {
	wx := &fakeILink{texts: []string{"看一下", "再看一下"}}
	_, mgr, a, _, _ := setupWeChatTestEnv(t, wx.ServeHTTP)
	enabled := true
	bind := func(user string) error {
		_, err := mgr.Save(wechatKind, SaveRequest{Enabled: &enabled, ClearSecret: true, Secrets: map[string]string{"bot_token": "tok-" + user},
			Config: json.RawMessage(`{"ilink_bot_id":"bot-` + user + `","ilink_user_id":"` + user + `@im.wechat"}`)})
		return err
	}
	if err := bind("owner"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	taken := 0
	if err := a.Run(ctx, mgr.ConfigSnapshot(wechatKind), &funcSink{onHuman: func(HumanEvent) error {
		if taken++; taken == 1 {
			return bind("other")
		}
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	snap := mgr.ConfigSnapshot(wechatKind)
	if taken != 1 || snap.Secrets["context_token"] != "" || string(snap.Cursor) != "{}" {
		t.Fatalf("%d messages taken; the new account has context token %q and cursor %s of the old one", taken, snap.Secrets["context_token"], snap.Cursor)
	}
}

func TestTelegramWhichCardAMessageAnswers(t *testing.T) {
	const owner, group = int64(777), int64(-100777)
	for _, tc := range []struct {
		name string
		chat telegramChat
		msg  telegramMessage // the older card is message 901, the newer one 902
		want string
	}{
		{"typed", telegramChat{ID: owner, Type: "private"}, telegramMessage{MessageID: 903}, "newer"},
		{"typed before it was sent", telegramChat{ID: owner, Type: "private"}, telegramMessage{MessageID: 900}, ""},
		{"quoting the older one", telegramChat{ID: owner, Type: "private"}, telegramMessage{MessageID: 903, ReplyToMessage: &telegramMessage{MessageID: 901}}, "older"},
		{"quoting something else", telegramChat{ID: owner, Type: "private"}, telegramMessage{MessageID: 903, ReplyToMessage: &telegramMessage{MessageID: 5}}, ""},
		{"forwarded", telegramChat{ID: owner, Type: "private"}, telegramMessage{MessageID: 903, ForwardOrigin: &struct{}{}}, ""},
		{"typed in a group", telegramChat{ID: group, Type: "supergroup"}, telegramMessage{MessageID: 903}, ""},
		{"quoting in a group", telegramChat{ID: group, Type: "supergroup"}, telegramMessage{MessageID: 903, ReplyToMessage: &telegramMessage{MessageID: 902}}, "newer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bot := &fakeBotAPI{id: 1}
			sp, mgr, tg, _ := setupTelegramTestEnv(t, bot.ServeHTTP)
			cfg := TelegramConfig{ChatID: strconv.FormatInt(tc.chat.ID, 10), AllowedUserIDs: []int64{owner}, Bidirectional: true}
			raw, _ := json.Marshal(cfg)
			enabled := true
			if _, err := mgr.Save(telegramKind, SaveRequest{Enabled: &enabled, Config: raw, Secrets: map[string]string{"bot_token": "1:TOKEN"}}); err != nil {
				t.Fatal(err)
			}
			c := &chatEnv{t: t, kind: telegramKind, sp: sp, mgr: mgr}
			older, newer := c.send("older", "发", "不发"), c.send("newer", "发", "不发")
			client, _ := tg.getHTTPClient("", false)
			tc.msg.Chat, tc.msg.From, tc.msg.Text = tc.chat, &telegramUser{ID: owner}, "1"
			if _, err := tg.handleMessage(context.Background(), client, "1:TOKEN", cfg, 1, &tc.msg, &managerSink{mgr: mgr, kind: telegramKind}); err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, e := range []*Entry{older, newer} {
				if c.picked(e) != "" {
					got += e.Text
				}
			}
			if got != tc.want {
				t.Fatalf("answered %q, want %q", got, tc.want)
			}
			if last := sp.st.Entries[len(sp.st.Entries)-1]; tc.msg.ForwardOrigin != nil && !strings.Contains(last.Text, "转发") {
				t.Fatalf("forwarded text = %q, want it marked", last.Text)
			}
		})
	}
}

// After the channel is pointed at someone else, they get neither the answers
// nor the cards of whoever was there before.
func TestChatChannelNewAddresseeStartsAfresh(t *testing.T) {
	forEachChatChannel(t, func(t *testing.T, c *chatEnv) {
		asked := c.sayPlain("看一下")
		if r, _ := c.sp.Reply(mainThread, "看过了", asked.ID, nil); r.replyChannel != c.kind {
			t.Fatalf("channel = %q, want %s", r.replyChannel, c.kind)
		}
		asked.At = asked.At.Add(-time.Minute)
		config := `{"ilink_user_id":"other@im.wechat"}`
		if c.kind == telegramKind {
			config = `{"chat_id":"-100888","allowed_user_ids":[777]}`
		}
		if _, err := c.mgr.Save(c.kind, SaveRequest{Config: json.RawMessage(config)}); err != nil {
			t.Fatal(err)
		}
		if r, _ := c.sp.Reply(mainThread, "补充一句", asked.ID, nil); r.replyChannel != "" {
			t.Fatalf("channel = %q for what the last one asked, want none", r.replyChannel)
		}
		if _, err := c.mgr.Save(c.kind, SaveRequest{Config: json.RawMessage(strings.Replace(config, `}`, `,"sync_hub_messages":true}`, 1))}); err != nil {
			t.Fatal(err)
		}
		fresh := &Entry{ID: "e_fresh", Role: "user", Thread: mainThread, Channel: c.kind, Text: "新的", At: time.Now()}
		c.sp.mu.Lock()
		c.sp.st.Entries = append(c.sp.st.Entries, fresh)
		c.sp.mu.Unlock()
		if r, _ := c.sp.Reply(mainThread, "好", fresh.ID, nil); r.replyChannel != c.kind {
			t.Fatalf("channel = %q for what the new one asks, want %s", r.replyChannel, c.kind)
		}
	})
}

func TestTelegramCardOfAnotherChatIsLeftAlone(t *testing.T) {
	bot := &fakeBotAPI{id: 1}
	_, mgr, tg, _ := setupTelegramTestEnv(t, bot.ServeHTTP)
	enableTelegram(t, mgr, "1:TOKEN", 777)
	for _, id := range []string{"1:888:901", "2:777:901", unsentMessage, "901", "1:777:905"} {
		if err := tg.SyncResolved(context.Background(), OutboundReceipt{ExternalID: id}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if len(bot.cleared) != 1 || bot.cleared[0] != 905 {
		t.Fatalf("buttons removed from %v, want only 905, of this bot and chat", bot.cleared)
	}
}

func TestTypedOption(t *testing.T) {
	for _, tc := range []struct {
		text string
		opts []string
		want int
	}{
		{"3", []string{"2", "3", "4"}, 2}, // the card says to reply with the number
		{"4", []string{"2", "3", "4"}, 2},
		{"选2", []string{"发", "不发"}, 1},
		{" ok ", []string{"不", "OK"}, 1},
		{"5", []string{"发", "不发"}, -1},
		{"1 吧", []string{"发", "不发"}, -1},
	} {
		if got := typedOption(tc.opts, tc.text); got != tc.want {
			t.Errorf("typedOption(%q, %q) = %d, want %d", tc.opts, tc.text, got, tc.want)
		}
	}
}

// The webhook is often a group's: what was asked in a private chat stays there.
func TestWebhookSkipsWhatWasAskedInAChat(t *testing.T) {
	var got atomic.Value
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got.Store(body["text"])
	}))
	defer hook.Close()
	sp, _, _, _ := setupAffinityTestSuper(t, false, false)
	sp.mu.Lock()
	sp.st.Settings.NotifyWebhook = hook.URL
	for _, ch := range []string{"alpha", ""} {
		e := &Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Text: "给" + orStr(ch, "大家"), At: time.Now(), replyChannel: ch}
		sp.publishEntryLocked(e, false)
	}
	sp.mu.Unlock()
	sp.sendNotifications()
	if text, _ := got.Load().(string); !strings.Contains(text, "给大家") || strings.Contains(text, "alpha") {
		t.Fatalf("webhook got %q", text)
	}
}

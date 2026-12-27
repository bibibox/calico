package calico

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type mockAffinityAdapter struct {
	kind           string
	syncHub        atomic.Bool
	canInstant     atomic.Bool
	canNotice      atomic.Bool
	stopTypingHits atomic.Int32

	mu          sync.Mutex
	replies     []string
	notices     []string
	replyCh     chan string
	noticeCh    chan string
	onSendReply func(ctx context.Context, e *Entry) error
}

func newMockAffinityAdapter(kind string, syncHub bool) *mockAffinityAdapter {
	a := &mockAffinityAdapter{
		kind:     kind,
		replyCh:  make(chan string, 16),
		noticeCh: make(chan string, 16),
	}
	a.syncHub.Store(syncHub)
	a.canInstant.Store(true)
	a.canNotice.Store(true)
	return a
}

func (a *mockAffinityAdapter) Kind() string { return a.kind }
func (a *mockAffinityAdapter) Run(ctx context.Context, _ IntegrationConfig, _ EventSink) error {
	<-ctx.Done()
	return nil
}
func (a *mockAffinityAdapter) Health() IntegrationHealth {
	return IntegrationHealth{State: HealthConnected}
}
func (a *mockAffinityAdapter) Test(_ context.Context, _ IntegrationConfig) TestResult {
	return TestResult{OK: true}
}
func (a *mockAffinityAdapter) CanInstantSend() bool  { return a.canInstant.Load() }
func (a *mockAffinityAdapter) SyncHubMessages() bool { return a.syncHub.Load() }
func (a *mockAffinityAdapter) CanSendNotices() bool  { return a.canNotice.Load() }
func (a *mockAffinityAdapter) StopTyping()           { a.stopTypingHits.Add(1) }

func (a *mockAffinityAdapter) ShouldInstantSync(e *Entry, fromChannel bool) bool {
	if e == nil || !a.canInstant.Load() {
		return false
	}
	if e.replyChannel != "" && e.replyChannel != a.kind {
		return false
	}
	if fromChannel || e.replyChannel == a.kind {
		return true
	}
	return e.replyChannel == "" && e.instantBroadcast && a.syncHub.Load()
}

func (a *mockAffinityAdapter) SendReply(ctx context.Context, e *Entry, _ string) (OutboundReceipt, error) {
	if !a.ShouldInstantSync(e, e.replyChannel == a.kind) {
		return OutboundReceipt{}, nil
	}
	a.mu.Lock()
	hook := a.onSendReply
	a.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, e); err != nil {
			return OutboundReceipt{}, err
		}
	}
	a.mu.Lock()
	a.replies = append(a.replies, e.Text)
	a.mu.Unlock()
	select {
	case a.replyCh <- e.Text:
	default:
	}
	return OutboundReceipt{Kind: a.kind, ChatID: "chat-" + a.kind, ExternalID: "ext-" + e.ID}, nil
}

func (a *mockAffinityAdapter) SyncResolved(_ context.Context, _ OutboundReceipt, _ string) error {
	return nil
}

func (a *mockAffinityAdapter) SendNotices(_ context.Context, ns []notice, _ string) error {
	filtered := filterNoticesForChannel(ns, a.kind, a.syncHub.Load())
	if len(filtered) == 0 {
		return nil
	}
	var parts []string
	for _, n := range filtered {
		parts = append(parts, n.text)
	}
	joined := strings.Join(parts, "\n")
	a.mu.Lock()
	a.notices = append(a.notices, joined)
	a.mu.Unlock()
	select {
	case a.noticeCh <- joined:
	default:
	}
	return nil
}

func (a *mockAffinityAdapter) replyTexts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.replies...)
}

func (a *mockAffinityAdapter) noticeTexts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.notices...)
}

func setupAffinityTestSuper(t *testing.T, alphaSyncHub, betaSyncHub bool) (*Super, *mockAffinityAdapter, *mockAffinityAdapter, *atomic.Int32) {
	t.Helper()
	// Feishu is on with a recent private chat, so that any leak to it would show.
	sp, feishuHits := setupFeishuTestSuper(t)
	mgr, enabled := sp.integrations, true
	alpha := newMockAffinityAdapter("alpha", alphaSyncHub)
	beta := newMockAffinityAdapter("beta", betaSyncHub)
	mgr.Register(alpha)
	mgr.Register(beta)
	for _, kind := range []string{"alpha", "beta"} {
		if _, err := mgr.Save(kind, SaveRequest{Enabled: &enabled}); err != nil {
			t.Fatalf("enable %s: %v", kind, err)
		}
	}

	return sp, alpha, beta, feishuHits
}

func waitChanText(t *testing.T, ch <-chan string, label string) string {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s delivery", label)
		return ""
	}
}

func TestChannelAffinityFeishuAndCrossChannelIsolation(t *testing.T) {
	t.Run("reply to alpha never leaks to feishu or beta", func(t *testing.T) {
		sp, alpha, beta, feishuHits := setupAffinityTestSuper(t, false, true)

		// Inbound user message from alpha.
		sink := &managerSink{mgr: sp.integrations, kind: "alpha"}
		if err := sink.EmitHuman(context.Background(), HumanEvent{
			Source:   "alpha",
			DedupKey: "a-1",
			Thread:   mainThread,
			From:     "alpha",
			Text:     "please check alpha status",
			ChatID:   "chat-alpha",
			ChatType: "p2p",
		}); err != nil {
			t.Fatalf("EmitHuman: %v", err)
		}

		sp.mu.Lock()
		var userEntryID string
		for i := len(sp.st.Entries) - 1; i >= 0; i-- {
			if sp.st.Entries[i].Role == "user" {
				userEntryID = sp.st.Entries[i].ID
				break
			}
		}
		sp.mu.Unlock()
		if userEntryID == "" {
			t.Fatal("expected user entry from alpha")
		}

		e, _ := sp.Reply(mainThread, "alpha-only reply payload", userEntryID, nil)
		if e == nil {
			t.Fatal("Reply returned nil entry")
		}
		if e.replyChannel != "alpha" {
			t.Fatalf("replyChannel = %q, want alpha", e.replyChannel)
		}

		got := waitChanText(t, alpha.replyCh, "alpha instant reply")
		if got != "alpha-only reply payload" {
			t.Fatalf("alpha reply = %q", got)
		}
		waitUntil(t, 3*time.Second, "alpha instant notice marked sent", func() bool {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			for _, n := range sp.notifyBuf {
				if n.entryID == e.ID && n.instant == instantNoticeSent {
					return true
				}
			}
			return false
		})

		// Flush batched notifications too; neither alpha (already sent instantly),
		// Feishu, nor beta (even with syncHub=true) may receive it.
		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		if got := alpha.noticeTexts(); len(got) != 0 {
			t.Fatalf("alpha received duplicate batched notices %v, want none", got)
		}
		if n := feishuHits.Load(); n != 0 {
			t.Fatalf("Feishu leaked %d messages for alpha-pinned reply, want 0", n)
		}
		if got := beta.replyTexts(); len(got) != 0 {
			t.Fatalf("beta leaked instant replies %v, want none", got)
		}
		if got := beta.noticeTexts(); len(got) != 0 {
			t.Fatalf("beta leaked batched notices %v, want none", got)
		}
	})

	t.Run("FeishuAdapter.ShouldInstantSync and SendReply reject foreign replyChannel", func(t *testing.T) {
		sp, _, _, feishuHits := setupAffinityTestSuper(t, false, false)

		foreignEntry := &Entry{
			ID:           "e999",
			Role:         "calico",
			Thread:       mainThread,
			Text:         "strictly for alpha",
			replyChannel: "alpha",
		}
		if sp.feishu.ShouldInstantSync(foreignEntry, false) {
			t.Fatal("FeishuAdapter.ShouldInstantSync returned true for replyChannel=alpha")
		}
		if sp.feishu.ShouldInstantSync(foreignEntry, true) {
			t.Fatal("FeishuAdapter.ShouldInstantSync returned true even with reFromFeishu=true when replyChannel=alpha")
		}
		rcpt, err := sp.feishu.SendReply(context.Background(), foreignEntry, "")
		if err != nil || rcpt.ExternalID != "" {
			t.Fatalf("FeishuAdapter.SendReply = (%+v, %v), want empty skip", rcpt, err)
		}
		receipts := sp.integrations.SendReply(context.Background(), foreignEntry, "")
		if len(receipts) != 1 || receipts[0].Kind != "alpha" {
			t.Fatalf("IntegrationManager.SendReply receipts = %+v, want single alpha receipt", receipts)
		}
		if n := feishuHits.Load(); n != 0 {
			t.Fatalf("Feishu HTTP calls = %d, want 0", n)
		}
	})

	t.Run("reply to feishu does not leak to alpha or beta", func(t *testing.T) {
		sp, alpha, beta, feishuHits := setupAffinityTestSuper(t, true, true)

		sink := &managerSink{mgr: sp.integrations, kind: feishuKind}
		if err := sink.EmitHuman(context.Background(), HumanEvent{
			Source:   feishuKind,
			DedupKey: "fs-1",
			Thread:   mainThread,
			From:     feishuKind,
			Text:     "hello from feishu",
			ChatID:   "oc_p2p_recent",
			ChatType: "p2p",
		}); err != nil {
			t.Fatalf("EmitHuman feishu: %v", err)
		}

		sp.mu.Lock()
		var fsEntryID string
		for i := len(sp.st.Entries) - 1; i >= 0; i-- {
			if sp.st.Entries[i].Role == "user" {
				fsEntryID = sp.st.Entries[i].ID
				break
			}
		}
		sp.mu.Unlock()

		e, _ := sp.Reply(mainThread, "feishu-only reply payload", fsEntryID, nil)
		if e == nil {
			t.Fatal("Reply returned nil entry")
		}
		if e.replyChannel != feishuKind {
			t.Fatalf("replyChannel = %q, want %q", e.replyChannel, feishuKind)
		}

		deadline := time.Now().Add(3 * time.Second)
		for feishuHits.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if feishuHits.Load() == 0 {
			t.Fatal("expected Feishu to receive its own reply")
		}

		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		if len(alpha.replyTexts()) != 0 || len(alpha.noticeTexts()) != 0 {
			t.Fatalf("alpha leaked feishu reply: replies=%v notices=%v", alpha.replyTexts(), alpha.noticeTexts())
		}
		if len(beta.replyTexts()) != 0 || len(beta.noticeTexts()) != 0 {
			t.Fatalf("beta leaked feishu reply: replies=%v notices=%v", beta.replyTexts(), beta.noticeTexts())
		}
	})

	t.Run("unpinned Web UI reply respects SyncHubMessages per channel", func(t *testing.T) {
		sp, alpha, beta, feishuHits := setupAffinityTestSuper(t, false, true)

		// Pure Web UI message (Channel == "").
		sp.mu.Lock()
		webEntry := &Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Text: "web question", At: time.Now()}
		sp.st.Entries = append(sp.st.Entries, webEntry)
		sp.mu.Unlock()

		e, _ := sp.Reply(mainThread, "web-origin answer", webEntry.ID, nil)
		if e == nil {
			t.Fatal("Reply returned nil entry")
		}
		if e.replyChannel != "" {
			t.Fatalf("replyChannel = %q, want empty for Web UI turn", e.replyChannel)
		}

		// Wait for in-flight Feishu instant-sync goroutine to settle so notifyBuf
		// transitions from instantNoticeSending to instantNoticeSent.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			sp.mu.Lock()
			inFlight := false
			for _, n := range sp.notifyBuf {
				if n.entryID == e.ID && n.instant == instantNoticeSending {
					inFlight = true
					break
				}
			}
			sp.mu.Unlock()
			if !inFlight && feishuHits.Load() > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		if got := alpha.noticeTexts(); len(got) != 0 {
			t.Fatalf("alpha (syncHub=false) unexpectedly received Web notice: %v", got)
		}
		gotBeta := waitChanText(t, beta.noticeCh, "beta (syncHub=true) notice")
		if !strings.Contains(gotBeta, "web-origin answer") {
			t.Fatalf("beta notice = %q, want web-origin answer", gotBeta)
		}
		if feishuHits.Load() != 1 {
			t.Fatalf("feishuHits = %d, want 1 (no duplicate after batch)", feishuHits.Load())
		}
	})

	t.Run("worker spawned from alpha pins worker reports and error events to alpha", func(t *testing.T) {
		sp, alpha, beta, feishuHits := setupAffinityTestSuper(t, false, true)

		sp.mu.Lock()
		u := &Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Channel: "alpha", Text: "run job", At: time.Now()}
		sp.st.Entries = append(sp.st.Entries, u)
		sp.st.Workers["job-alpha"] = &Worker{ID: "w1", Name: "job-alpha", OriginEntry: u.ID}
		errEv := sp.addEntryLocked("event", mainThread, "worker job-alpha failed", "job-alpha", "error")
		sp.mu.Unlock()

		if errEv.replyChannel != "alpha" {
			t.Fatalf("worker error event replyChannel = %q, want alpha", errEv.replyChannel)
		}

		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		gotAlpha := waitChanText(t, alpha.noticeCh, "alpha worker error notice")
		if !strings.Contains(gotAlpha, "worker job-alpha failed") {
			t.Fatalf("alpha notice = %q", gotAlpha)
		}
		if len(beta.noticeTexts()) != 0 {
			t.Fatalf("beta leaked alpha worker error: %v", beta.noticeTexts())
		}
		if feishuHits.Load() != 0 {
			t.Fatalf("feishu leaked alpha worker error: %d calls", feishuHits.Load())
		}
	})

	t.Run("quota switch recovery card for alpha-only trigger does not leak to feishu or beta", func(t *testing.T) {
		sp, alpha, beta, feishuHits := setupAffinityTestSuper(t, false, true)

		sp.mu.Lock()
		u := &Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Channel: "alpha", Text: "do work", At: time.Now()}
		sp.st.Entries = append(sp.st.Entries, u)
		trig := &Trigger{
			ID:      sp.st.nextID("t"),
			Source:  "chat",
			Thread:  mainThread,
			From:    "alpha",
			Channel: "alpha",
			Ref:     u.ID,
			Text:    u.Text,
			At:      time.Now(),
		}
		sp.st.Triggers = append(sp.st.Triggers, trig)
		sp.mu.Unlock()

		sp.postQuotaSwitchRecoveryCard(
			context.Background(),
			"codex", "gpt-5", "codex:gpt-5",
			"codex", "gpt-5",
			false,
			"quota exceeded",
			quotaResetHint{},
			nil,
			map[string]bool{"codex:gpt-5": true},
			[]string{trig.ID},
			time.Now(),
		)

		gotAlpha := waitChanText(t, alpha.replyCh, "alpha quota recovery card")
		if !strings.Contains(gotAlpha, "额度已满") {
			t.Fatalf("alpha recovery card = %q", gotAlpha)
		}
		// Wait briefly for any stray goroutine.
		time.Sleep(50 * time.Millisecond)
		if feishuHits.Load() != 0 {
			t.Fatalf("Feishu leaked quota recovery card for alpha trigger (%d calls)", feishuHits.Load())
		}
		if len(beta.replyTexts()) != 0 {
			t.Fatalf("beta leaked quota recovery card: %v", beta.replyTexts())
		}
	})

	t.Run("mixed triggers do not pin to a single channel and StopTyping fans out", func(t *testing.T) {
		sp, alpha, beta, _ := setupAffinityTestSuper(t, false, false)

		sp.mu.Lock()
		tAlpha := &Trigger{ID: sp.st.nextID("t"), Source: "chat", Thread: mainThread, Channel: "alpha", From: "alpha", At: time.Now()}
		tBeta := &Trigger{ID: sp.st.nextID("t"), Source: "chat", Thread: mainThread, Channel: "beta", From: "beta", At: time.Now()}
		tWeb := &Trigger{ID: sp.st.nextID("t"), Source: "chat", Thread: mainThread, From: "you", At: time.Now()}
		sp.st.Triggers = append(sp.st.Triggers, tAlpha, tBeta, tWeb)

		if got := sp.resolveTriggersIMChannelLocked([]string{tAlpha.ID}); got != "alpha" {
			sp.mu.Unlock()
			t.Fatalf("single alpha trigger = %q, want alpha", got)
		}
		if got := sp.resolveTriggersIMChannelLocked([]string{tAlpha.ID, tBeta.ID}); got != "" {
			sp.mu.Unlock()
			t.Fatalf("mixed alpha+beta triggers = %q, want empty", got)
		}
		if got := sp.resolveTriggersIMChannelLocked([]string{tAlpha.ID, tWeb.ID}); got != "" {
			sp.mu.Unlock()
			t.Fatalf("mixed alpha+web triggers = %q, want empty", got)
		}
		sp.clearRouterActiveTurnLocked()
		sp.mu.Unlock()

		if alpha.stopTypingHits.Load() != 1 || beta.stopTypingHits.Load() != 1 {
			t.Fatalf("StopTyping hits = (alpha=%d, beta=%d), want (1, 1)", alpha.stopTypingHits.Load(), beta.stopTypingHits.Load())
		}
	})
}

// A reply follows the work it is about to whoever asked for it, also when it
// quotes their message in place of the worker's report, and after a restart.
func TestChannelAffinityFollowsTheRequest(t *testing.T) {
	sp, _, _, _ := setupAffinityTestSuper(t, false, false)
	ask := func(channel string) *Entry {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		e := &Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Channel: channel, Text: "修一下", At: time.Now()}
		sp.st.Entries = append(sp.st.Entries, e)
		return e
	}
	report := func(name string, origin *Entry) (trigger string) {
		sp.mu.Lock()
		sp.st.Workers[name] = &Worker{ID: "id-" + name, Name: name, Thread: mainThread, OriginEntry: origin.ID, Status: "working", CreatedAt: time.Now()}
		sp.mu.Unlock()
		if err := sp.Report(name, "修好了"); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return sp.st.Triggers[len(sp.st.Triggers)-1].ID
	}

	asked := ask("alpha")
	ask("beta") // a newer message elsewhere
	r, _ := sp.Reply(mainThread, "修好了", report("fix-alpha", asked), nil)
	if r.Re == nil || r.Re.Entry != asked.ID || r.Re.Report == "" || r.replyChannel != "alpha" {
		t.Fatalf("reply to the report: quote %+v, channel %q, want the request and alpha", r.Re, r.replyChannel)
	}
	r.replyChannel = "" // not stored
	if again, _ := sp.Reply(mainThread, "补充一句", r.ID, nil); again.replyChannel != "alpha" {
		t.Fatalf("after a restart: channel %q, want alpha", again.replyChannel)
	}

	// A card that went to alpha, answered elsewhere: the work is for whoever answered.
	card, _ := sp.Reply(mainThread, "发布吗？", asked.ID, []string{"发", "不发"})
	for picker, want := range map[string]string{"": "", "beta": "beta"} {
		sp.mu.Lock()
		card.Pick = &DecisionPick{State: "picked", Text: "发", At: time.Now()}
		sp.st.Triggers = append(sp.st.Triggers, &Trigger{ID: sp.st.nextID("t"), Source: "chat", Thread: mainThread, From: orStr(picker, "you"), Channel: picker, Ref: card.ID, At: time.Now()})
		sp.mu.Unlock()
		if r, _ := sp.Reply(mainThread, "发好了", report("ship-"+orStr(picker, "web"), card), nil); r.replyChannel != want {
			t.Fatalf("picked from %q: channel %q, want %q", picker, r.replyChannel, want)
		}
	}

	off := false
	if _, err := sp.integrations.Save("alpha", SaveRequest{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if r, _ := sp.Reply(mainThread, "再说一句", asked.ID, nil); r.replyChannel != "" {
		t.Fatalf("alpha is off: channel %q, want none", r.replyChannel)
	}
}

// An urgent event about work from alpha goes to alpha at once, though alpha
// does not take events in general.
func TestChannelAffinityUrgentEvent(t *testing.T) {
	sp, alpha, _, feishuHits := setupAffinityTestSuper(t, false, false)
	sp.mu.Lock()
	u := &Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Channel: "alpha", Text: "run job", At: time.Now()}
	sp.st.Entries = append(sp.st.Entries, u)
	sp.st.Workers["job"] = &Worker{ID: "w1", Name: "job", OriginEntry: u.ID}
	sp.mu.Unlock()
	sp.notifyEventImmediate(mainThread, "job failed", "job", "error", "")
	if got := waitChanText(t, alpha.replyCh, "alpha urgent event"); got != "job failed" {
		t.Fatalf("alpha got %q", got)
	}
	if n := feishuHits.Load(); n != 0 {
		t.Fatalf("Feishu got %d messages, want 0", n)
	}
}

func TestFilterNoticesForChannel(t *testing.T) {
	ns := []notice{
		{text: "alpha-pinned", targetChannel: "alpha"},
		{text: "beta-pinned", targetChannel: "beta"},
		{text: "feishu-pinned", targetChannel: feishuKind},
		{text: "hub-unpinned", targetChannel: ""},
	}

	gotAlphaNoHub := filterNoticesForChannel(ns, "alpha", false)
	if len(gotAlphaNoHub) != 1 || gotAlphaNoHub[0].text != "alpha-pinned" {
		t.Fatalf("alpha syncHub=false got %+v", gotAlphaNoHub)
	}
	gotAlphaWithHub := filterNoticesForChannel(ns, "alpha", true)
	if len(gotAlphaWithHub) != 2 || gotAlphaWithHub[0].text != "alpha-pinned" || gotAlphaWithHub[1].text != "hub-unpinned" {
		t.Fatalf("alpha syncHub=true got %+v", gotAlphaWithHub)
	}
	gotFeishu := filterNoticesForChannel(ns, feishuKind, false)
	if len(gotFeishu) != 1 || gotFeishu[0].text != "feishu-pinned" {
		t.Fatalf("feishu syncHub=false got %+v", gotFeishu)
	}

	// Notices already delivered instantly to a channel must be skipped by batch
	// SendNotices for that channel while still reaching other channels on unpinned
	// broadcasts.
	instantNs := []notice{
		{
			text:             "alpha-instant-done",
			targetChannel:    "alpha",
			instant:          instantNoticeSent,
			instantSentKinds: map[string]bool{"alpha": true},
		},
		{
			text:             "hub-feishu-only-instant",
			targetChannel:    "",
			instant:          instantNoticeSent,
			instantSentKinds: map[string]bool{feishuKind: true},
		},
		{
			text:             "hub-broadcast-beta-sent",
			targetChannel:    "",
			instant:          instantNoticeSent,
			instantSentKinds: map[string]bool{feishuKind: true, "beta": true},
		},
	}
	if got := filterNoticesForChannel(instantNs, "alpha", false); len(got) != 0 {
		t.Fatalf("alpha already-sent notice leaked: %+v", got)
	}
	if got := filterNoticesForChannel(instantNs, "beta", true); len(got) != 1 || got[0].text != "hub-feishu-only-instant" {
		t.Fatalf("beta syncHub=true got %+v, want only hub-feishu-only-instant", got)
	}
	if got := filterNoticesForChannel(instantNs, "gamma", true); len(got) != 2 {
		t.Fatalf("gamma syncHub=true got %+v, want 2 unsent unpinned notices", got)
	}
}

func TestNonFeishuInstantNoticeReservationAndDedup(t *testing.T) {
	t.Run("targeted instant reply defers concurrent SendNotices and skips post-send batch", func(t *testing.T) {
		sp, alpha, beta, feishuHits := setupAffinityTestSuper(t, false, true)

		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		t.Cleanup(func() { once.Do(func() { close(release) }) })
		alpha.mu.Lock()
		alpha.onSendReply = func(ctx context.Context, _ *Entry) error {
			close(started)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		alpha.mu.Unlock()

		sink := &managerSink{mgr: sp.integrations, kind: "alpha"}
		if err := sink.EmitHuman(context.Background(), HumanEvent{
			Source:   "alpha",
			DedupKey: "race-ok-1",
			Thread:   mainThread,
			From:     "alpha",
			Text:     "ping from alpha",
			ChatID:   "chat-alpha",
			ChatType: "p2p",
		}); err != nil {
			t.Fatalf("EmitHuman: %v", err)
		}
		sp.mu.Lock()
		userEntryID := sp.st.Entries[len(sp.st.Entries)-1].ID
		sp.mu.Unlock()

		e, _ := sp.Reply(mainThread, "alpha-concurrent-reply", userEntryID, nil)
		if e == nil {
			t.Fatal("Reply returned nil")
		}

		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("alpha instant SendReply did not start")
		}

		// Trigger batch flush while instant send is still in flight.
		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		sp.mu.Lock()
		inFlightCount := len(sp.notifyBuf)
		inFlightOK := inFlightCount == 1 && sp.notifyBuf[0].entryID == e.ID && sp.notifyBuf[0].instant == instantNoticeSending
		sp.mu.Unlock()
		if !inFlightOK {
			t.Fatalf("expected 1 deferred instantNoticeSending entry during flight, count=%d", inFlightCount)
		}
		if got := alpha.noticeTexts(); len(got) != 0 {
			t.Fatalf("SendNotices raced with in-flight instant reply: %v", got)
		}

		// Let instant send finish and mark the notice sent.
		once.Do(func() { close(release) })
		waitUntil(t, 3*time.Second, "alpha instant reply marked sent", func() bool {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			return len(sp.notifyBuf) == 1 &&
				sp.notifyBuf[0].entryID == e.ID &&
				sp.notifyBuf[0].instant == instantNoticeSent &&
				sp.notifyBuf[0].instantSentKinds["alpha"]
		})

		// Subsequent batch flush must drain notifyBuf without re-delivering to alpha.
		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		sp.mu.Lock()
		remaining := len(sp.notifyBuf)
		sp.mu.Unlock()
		if remaining != 0 {
			t.Fatalf("expected notifyBuf drained after batch flush, got %d", remaining)
		}
		if got := alpha.replyTexts(); len(got) != 1 || got[0] != "alpha-concurrent-reply" {
			t.Fatalf("alpha instant replies = %v, want 1 delivery", got)
		}
		if got := alpha.noticeTexts(); len(got) != 0 {
			t.Fatalf("alpha received duplicate batched notice after instant send: %v", got)
		}
		if got := beta.noticeTexts(); len(got) != 0 {
			t.Fatalf("beta leaked alpha notice: %v", got)
		}
		if n := feishuHits.Load(); n != 0 {
			t.Fatalf("feishu leaked alpha notice: %d calls", n)
		}
	})

	t.Run("failed targeted instant reply does not double-enqueue and retries once via SendNotices", func(t *testing.T) {
		sp, alpha, beta, feishuHits := setupAffinityTestSuper(t, false, true)
		// Keep Web UI active so we also confirm failed instant replies bypass 75s silence.
		sp.mu.Lock()
		sp.st.Settings.AlwaysNotify = false
		sp.mu.Unlock()
		sp.Seen("")

		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		t.Cleanup(func() { once.Do(func() { close(release) }) })
		alpha.mu.Lock()
		alpha.onSendReply = func(ctx context.Context, _ *Entry) error {
			close(started)
			select {
			case <-release:
				return errors.New("simulated channel failure")
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		alpha.mu.Unlock()

		sink := &managerSink{mgr: sp.integrations, kind: "alpha"}
		if err := sink.EmitHuman(context.Background(), HumanEvent{
			Source:   "alpha",
			DedupKey: "race-fail-1",
			Thread:   mainThread,
			From:     "alpha",
			Text:     "please reply even if instant fails",
			ChatID:   "chat-alpha",
			ChatType: "p2p",
		}); err != nil {
			t.Fatalf("EmitHuman: %v", err)
		}
		sp.mu.Lock()
		userEntryID := sp.st.Entries[len(sp.st.Entries)-1].ID
		sp.mu.Unlock()

		e, _ := sp.Reply(mainThread, "alpha-retry-once-payload", userEntryID, nil)
		if e == nil {
			t.Fatal("Reply returned nil")
		}

		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("alpha instant SendReply did not start")
		}

		// Concurrent flush during in-flight send must defer.
		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()
		if got := alpha.noticeTexts(); len(got) != 0 {
			t.Fatalf("SendNotices fired while instant send was in flight: %v", got)
		}

		// Fail the instant send and verify notifyBuf has exactly ONE failed entry (no double-enqueue).
		once.Do(func() { close(release) })
		waitUntil(t, 3*time.Second, "alpha instant reply marked failed", func() bool {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			return len(sp.notifyBuf) == 1 &&
				sp.notifyBuf[0].entryID == e.ID &&
				sp.notifyBuf[0].instant == instantNoticeFailed
		})

		sp.mu.Lock()
		bufCount := len(sp.notifyBuf)
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		if bufCount != 1 {
			t.Fatalf("notifyBuf len = %d after instant failure, want 1 (no double-enqueue)", bufCount)
		}

		sp.sendNotifications()
		gotNotice := waitChanText(t, alpha.noticeCh, "alpha fallback retry notice")
		if !strings.Contains(gotNotice, "alpha-retry-once-payload") {
			t.Fatalf("alpha retry notice = %q", gotNotice)
		}
		if got := alpha.noticeTexts(); len(got) != 1 {
			t.Fatalf("alpha retry notices count = %d (%v), want exactly 1", len(got), got)
		}
		if got := alpha.replyTexts(); len(got) != 0 {
			t.Fatalf("alpha instant replies = %v, want 0 after simulated failure", got)
		}
		if got := beta.noticeTexts(); len(got) != 0 {
			t.Fatalf("beta leaked failed alpha notice: %v", got)
		}
		if n := feishuHits.Load(); n != 0 {
			t.Fatalf("feishu leaked failed alpha notice: %d calls", n)
		}
	})

	t.Run("targeted quota recovery card reserves instant notice and avoids SendNotices duplicate", func(t *testing.T) {
		sp, alpha, beta, feishuHits := setupAffinityTestSuper(t, false, true)

		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		t.Cleanup(func() { once.Do(func() { close(release) }) })
		alpha.mu.Lock()
		alpha.onSendReply = func(ctx context.Context, _ *Entry) error {
			close(started)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		alpha.mu.Unlock()

		sp.mu.Lock()
		u := &Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Channel: "alpha", Text: "run task", At: time.Now()}
		sp.st.Entries = append(sp.st.Entries, u)
		trig := &Trigger{
			ID:      sp.st.nextID("t"),
			Source:  "chat",
			Thread:  mainThread,
			From:    "alpha",
			Channel: "alpha",
			Ref:     u.ID,
			Text:    u.Text,
			At:      time.Now(),
		}
		sp.st.Triggers = append(sp.st.Triggers, trig)
		sp.mu.Unlock()

		sp.postQuotaSwitchRecoveryCard(
			context.Background(),
			"codex", "gpt-5", "codex:gpt-5",
			"codex", "gpt-5",
			false,
			"quota exceeded",
			quotaResetHint{},
			nil,
			map[string]bool{"codex:gpt-5": true},
			[]string{trig.ID},
			time.Now(),
		)

		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("alpha quota recovery instant send did not start")
		}

		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()
		if got := alpha.noticeTexts(); len(got) != 0 {
			t.Fatalf("SendNotices raced with in-flight quota recovery card: %v", got)
		}

		once.Do(func() { close(release) })
		waitUntil(t, 3*time.Second, "quota recovery card marked sent", func() bool {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			return len(sp.notifyBuf) == 1 && sp.notifyBuf[0].instant == instantNoticeSent && sp.notifyBuf[0].instantSentKinds["alpha"]
		})

		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		if got := alpha.replyTexts(); len(got) != 1 {
			t.Fatalf("alpha quota recovery instant count = %d, want 1", len(got))
		}
		if got := alpha.noticeTexts(); len(got) != 0 {
			t.Fatalf("alpha quota recovery duplicated via SendNotices: %v", got)
		}
		if len(beta.replyTexts()) != 0 || len(beta.noticeTexts()) != 0 {
			t.Fatalf("beta leaked alpha quota card: replies=%v notices=%v", beta.replyTexts(), beta.noticeTexts())
		}
		if n := feishuHits.Load(); n != 0 {
			t.Fatalf("feishu leaked alpha quota card: %d calls", n)
		}
	})

	t.Run("unpinned instant broadcast skips delivered channels while reaching non-instant channels", func(t *testing.T) {
		sp, _, beta, feishuHits := setupAffinityTestSuper(t, false, true)
		gamma := newMockAffinityAdapter("gamma", true)
		gamma.canInstant.Store(false)
		sp.integrations.Register(gamma)
		enabled := true
		if _, err := sp.integrations.Save("gamma", SaveRequest{Enabled: &enabled}); err != nil {
			t.Fatalf("enable gamma: %v", err)
		}

		e := sp.notifyEventImmediate(mainThread, "urgent broadcast alert", "peer-req:demo", "blocked", "")
		if e == nil {
			t.Fatal("notifyEventImmediate returned nil")
		}
		gotBeta := waitChanText(t, beta.replyCh, "beta instant broadcast")
		if gotBeta != "urgent broadcast alert" {
			t.Fatalf("beta instant broadcast = %q", gotBeta)
		}
		waitUntil(t, 3*time.Second, "broadcast marked sent for feishu and beta", func() bool {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			return len(sp.notifyBuf) == 1 &&
				sp.notifyBuf[0].entryID == e.ID &&
				sp.notifyBuf[0].instant == instantNoticeSent &&
				sp.notifyBuf[0].instantSentKinds[feishuKind] &&
				sp.notifyBuf[0].instantSentKinds["beta"]
		})

		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		gotGamma := waitChanText(t, gamma.noticeCh, "gamma batched broadcast")
		if !strings.Contains(gotGamma, "urgent broadcast alert") {
			t.Fatalf("gamma batched broadcast = %q", gotGamma)
		}
		if got := beta.noticeTexts(); len(got) != 0 {
			t.Fatalf("beta duplicated broadcast via SendNotices: %v", got)
		}
		if n := feishuHits.Load(); n != 1 {
			t.Fatalf("feishuHits = %d, want 1 (no batch duplicate)", n)
		}
	})
}

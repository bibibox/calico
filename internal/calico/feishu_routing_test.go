package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// setupFeishuTestSuper returns a Super with only Feishu on, against a fake
// Feishu that counts the messages it gets, and the owner's private chat known.
func setupFeishuTestSuper(t *testing.T) (*Super, *atomic.Int32) {
	t.Helper()
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "tenant_access_token"):
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t-test","expire":7200}`))
		case strings.Contains(r.URL.Path, "/im/v1/messages"):
			hits.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"data":{"message_id":"om_feishu_test"}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0}`))
		}
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "calico.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sec, err := openSecretStore(dir)
	if err != nil {
		t.Fatalf("openSecretStore: %v", err)
	}
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	st.Settings.NotifyLevel = "normal"
	st.Settings.AlwaysNotify = true

	sp := &Super{dir: dir, db: db, st: st, secrets: sec}
	mgr := newIntegrationManager(sp, db, sec)
	sp.integrations = mgr
	fa := newFeishuAdapter(sp, mgr)
	fa.baseURLOverride = srv.URL
	sp.feishu = fa
	mgr.Register(fa)
	saveFeishuTestConfig(t, sp, true)
	fa.recordInboundRoute(feishuRoute{at: time.Now(), chatID: "oc_p2p_recent", chatType: "p2p", openID: "ou_owner"})
	return sp, &hits
}

func saveFeishuTestConfig(t *testing.T, sp *Super, instant bool) {
	t.Helper()
	cfg, _ := json.Marshal(FeishuConfig{AppID: "cli_test_app", AllowOpenIDs: []string{"ou_owner"}, InstantChatSync: instant})
	enabled := true
	if _, err := sp.integrations.Save(feishuKind, SaveRequest{Enabled: &enabled, Config: cfg, Secrets: map[string]string{"app_secret": "sec_test"}}); err != nil {
		t.Fatalf("save feishu: %v", err)
	}
}

// Channels added next to Feishu must not change what Feishu alone gets: when at
// once, when with the next batch, and when not at all as the page is open; nor
// what the generic webhook beside it gets.
func TestFeishuAloneRouting(t *testing.T) {
	human := func(channel string) func(sp *Super) *Entry {
		return func(sp *Super) *Entry {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			e := &Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Channel: channel, Text: "看一下发布", At: time.Now()}
			sp.st.Entries = append(sp.st.Entries, e)
			sp.st.Triggers = append(sp.st.Triggers, &Trigger{ID: sp.st.nextID("t"), Source: "chat", Thread: mainThread, From: orStr(channel, "you"), Channel: channel, Ref: e.ID, Text: e.Text, At: e.At, Status: "delivered"})
			return e
		}
	}
	fromFeishu, fromWeb := human(feishuKind), human("")
	reply := func(from func(*Super) *Entry, opts ...string) func(*Super) {
		return func(sp *Super) { sp.Reply(mainThread, "发布好了", from(sp).ID, opts) }
	}
	worker := func(sp *Super, origin *Entry) {
		sp.mu.Lock()
		sp.st.Workers["job"] = &Worker{ID: "w1", Name: "job", Thread: mainThread, OriginEntry: origin.ID, Status: "working", CreatedAt: time.Now()}
		sp.mu.Unlock()
	}
	lastTrigger := func(sp *Super) string {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return sp.st.Triggers[len(sp.st.Triggers)-1].ID
	}

	for _, tc := range []struct {
		name      string
		act       func(sp *Super)
		noInstant bool // instant sync off
		recent    bool // the owner wrote in Feishu within the last 15 minutes
		away      bool // no page open
		quiet     bool
		instant   int32
		batch     int32
		webhook   int32
	}{
		{name: "reply to Feishu", act: reply(fromFeishu), instant: 1, webhook: 1},
		{name: "reply to Feishu, quiet", act: reply(fromFeishu), quiet: true, instant: 1, webhook: 1},
		{name: "reply to Feishu, instant sync off", act: reply(fromFeishu), noInstant: true, batch: 1, webhook: 1},
		{name: "reply to Feishu, instant sync off, quiet", act: reply(fromFeishu), noInstant: true, quiet: true, batch: 1, webhook: 1},
		{name: "reply to the page", act: reply(fromWeb)},
		{name: "reply to the page, away", act: reply(fromWeb), away: true, batch: 1, webhook: 1},
		{name: "reply to the page, away, quiet", act: reply(fromWeb), away: true, quiet: true},
		{name: "options to the page, away, quiet", act: reply(fromWeb, "好", "不好"), away: true, quiet: true, batch: 1, webhook: 1},
		{name: "reply to the page, Feishu used just now", act: reply(fromWeb), recent: true, instant: 1},
		{name: "unquoted reply after a Feishu message", act: func(sp *Super) { fromFeishu(sp); sp.Reply(mainThread, "顺便说一句", "", nil) }},
		{name: "unquoted reply after a Feishu message, away, quiet", act: func(sp *Super) { fromFeishu(sp); sp.Reply(mainThread, "顺便说一句", "", nil) }, away: true, quiet: true},
		{name: "reply to the report of work asked in Feishu", act: func(sp *Super) {
			worker(sp, fromFeishu(sp))
			if err := sp.Report("job", "修好了"); err != nil {
				t.Error(err)
			}
			sp.Reply(mainThread, "修好了", lastTrigger(sp), nil)
		}, instant: 1, webhook: 1},
		{name: "failure of work asked in Feishu", act: func(sp *Super) {
			worker(sp, fromFeishu(sp))
			sp.mu.Lock()
			sp.addEntryLocked("event", mainThread, "job 出错了", "job", "error")
			sp.mu.Unlock()
		}},
		{name: "failure of work asked in Feishu, away", act: func(sp *Super) {
			worker(sp, fromFeishu(sp))
			sp.mu.Lock()
			sp.addEntryLocked("event", mainThread, "job 出错了", "job", "error")
			sp.mu.Unlock()
		}, away: true, batch: 1, webhook: 1},
		{name: "urgent event", act: func(sp *Super) { sp.notifyEventImmediate(mainThread, "电脑离线", "", "error", "") }, instant: 1},
		{name: "assistant signed out on a Feishu turn", act: func(sp *Super) {
			fromFeishu(sp)
			sp.mu.Lock()
			sp.routerTurnTriggers = []string{sp.st.Triggers[len(sp.st.Triggers)-1].ID}
			sp.recordRouterCLIAuthLocked("claude", "请登录")
			sp.mu.Unlock()
		}},
		{name: "assistant signed out on a Feishu turn, away", act: func(sp *Super) {
			fromFeishu(sp)
			sp.mu.Lock()
			sp.routerTurnTriggers = []string{sp.st.Triggers[len(sp.st.Triggers)-1].ID}
			sp.recordRouterCLIAuthLocked("claude", "请登录")
			sp.mu.Unlock()
		}, away: true, batch: 1, webhook: 1},
		{name: "quota card on a Feishu turn", act: func(sp *Super) {
			fromFeishu(sp)
			sp.postQuotaSwitchRecoveryCard(context.Background(), "codex", "gpt-5", "codex:gpt-5", "codex", "gpt-5", false, "quota exceeded", quotaResetHint{}, nil,
				map[string]bool{"codex:gpt-5": true}, []string{lastTrigger(sp)}, time.Now())
		}, instant: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sp, hits := setupFeishuTestSuper(t)
			var hooked atomic.Int32
			hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hooked.Add(1) }))
			defer hook.Close()
			sp.st.Settings.NotifyWebhook = hook.URL
			if tc.noInstant {
				saveFeishuTestConfig(t, sp, false)
			}
			if !tc.recent {
				sp.feishu.mu.Lock()
				sp.feishu.lastInbound.at = time.Now().Add(-2 * feishuInstantSyncWindow)
				sp.feishu.mu.Unlock()
			}
			sp.st.Settings.AlwaysNotify = false
			if tc.quiet {
				sp.st.Settings.NotifyLevel = "quiet"
			}
			if !tc.away {
				sp.Seen("")
			}
			tc.act(sp)
			waitUntil(t, 5*time.Second, "instant send", func() bool {
				sp.mu.Lock()
				defer sp.mu.Unlock()
				for _, n := range sp.notifyBuf {
					if n.instant == instantNoticeSending {
						return false
					}
				}
				return hits.Load() >= tc.instant
			})
			if tc.instant == 0 {
				time.Sleep(50 * time.Millisecond) // for a send that should not be
			}
			if got := hits.Load(); got != tc.instant {
				t.Fatalf("sent at once: %d, want %d", got, tc.instant)
			}
			sp.mu.Lock()
			sp.notifyAt = time.Time{}
			sp.mu.Unlock()
			sp.sendNotifications()
			if got := hits.Load() - tc.instant; got != tc.batch {
				t.Fatalf("sent with the batch: %d, want %d", got, tc.batch)
			}
			if got := hooked.Load(); got != tc.webhook {
				t.Errorf("sent to the webhook: %d, want %d", got, tc.webhook)
			}
		})
	}
}

package calico

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// TestAlwaysNotifyWebSeenSuppression locks the "始终推送" switch
// (settings.always_notify, default false) on the outbox notification path:
//
//   - default false: a fresh Web Seen (page open and visible, <75s) keeps the
//     existing Web-active silence, so the coalesced notice is held back;
//   - true: the Web-active suppression is skipped and the notice is pushed
//     exactly as when the Web UI is away.
func TestAlwaysNotifyWebSeenSuppression(t *testing.T) {
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")

	cases := []struct {
		name     string
		always   bool
		marker   string
		wantSent bool
	}{
		{name: "default false suppresses while Web active", always: false, marker: "always-notify-suppressed-probe", wantSent: false},
		{name: "true pushes while Web active", always: true, marker: "always-notify-pushed-probe", wantSent: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var gotBody string
			capture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				mu.Lock()
				gotBody += string(b)
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
			}))
			defer capture.Close()

			sp := &Super{st: &State{Settings: Settings{
				NotifyWebhook: capture.URL,
				NotifyLevel:   "normal",
				AlwaysNotify:  tc.always,
			}}}
			// The browser heartbeat marks the Web UI visible right now.
			sp.Seen("http://hub:7788")
			sp.queueNotifyLocked("calico", tc.marker, "", nil, false)
			sp.sendNotifications()

			mu.Lock()
			sent := gotBody
			mu.Unlock()
			switch {
			case tc.wantSent && !strings.Contains(sent, tc.marker):
				t.Fatalf("AlwaysNotify=%v: expected push containing %q while Web active, got %q", tc.always, tc.marker, sent)
			case !tc.wantSent && strings.Contains(sent, tc.marker):
				t.Fatalf("AlwaysNotify=false: notice %q must stay suppressed while Web is active", tc.marker)
			}
		})
	}
}

// TestAlwaysNotifyWebhookChannel mirrors the lark case for the generic
// webhook channel: the single Web-active early return in sendNotifications
// gates every channel, so the switch must release the webhook POST too.
func TestAlwaysNotifyWebhookChannel(t *testing.T) {
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")

	var hits atomic.Int32
	var markerHits atomic.Int32
	capture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "webhook-always-marker") {
			markerHits.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer capture.Close()

	// Default (false) + fresh Seen: the webhook must not be called.
	suppressed := &Super{st: &State{Settings: Settings{
		NotifyWebhook: capture.URL,
		NotifyLevel:   "normal",
	}}}
	suppressed.Seen("http://hub:7788")
	suppressed.queueNotifyLocked("event", "webhook-suppressed-marker", "", nil, false)
	suppressed.sendNotifications()
	if got := hits.Load(); got != 0 {
		t.Fatalf("default AlwaysNotify=false: webhook called %d time(s) while Web active, want 0", got)
	}

	// Switch on + fresh Seen: the webhook POST goes out with the notice.
	always := &Super{st: &State{Settings: Settings{
		NotifyWebhook: capture.URL,
		NotifyLevel:   "normal",
		AlwaysNotify:  true,
	}}}
	always.Seen("http://hub:7788")
	always.queueNotifyLocked("event", "webhook-always-marker", "", nil, false)
	always.sendNotifications()
	if got := hits.Load(); got != 1 {
		t.Fatalf("AlwaysNotify=true: webhook called %d time(s), want 1", got)
	}
	if got := markerHits.Load(); got != 1 {
		t.Fatalf("AlwaysNotify=true: capture saw %d marker payload(s), want 1", got)
	}
}

// TestAlwaysNotifySettingsPersistence is the HTTP-layer contract for the new
// field: default false on both GET /api/super/settings and the
// /api/super/integrations notify view, full-struct saves persist true/false,
// and an unrelated Settings-page autosave round trip carries the value through
// (superSaveSettings replaces the whole Settings struct).
func TestAlwaysNotifySettingsPersistence(t *testing.T) {
	t.Parallel()
	_, _, call := newPendingTestEnv(t)

	getSettings := func() Settings {
		t.Helper()
		rec := call(http.MethodGet, "/api/super/settings", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/super/settings = %d: %s", rec.Code, rec.Body.String())
		}
		var env struct {
			Settings Settings `json:"settings"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode settings: %v", err)
		}
		return env.Settings
	}
	saveSettings := func(s Settings) {
		t.Helper()
		rec := call(http.MethodPost, "/api/super/settings", map[string]any{"settings": s})
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/super/settings = %d: %s", rec.Code, rec.Body.String())
		}
	}
	getNotifyAlways := func() bool {
		t.Helper()
		rec := call(http.MethodGet, "/api/super/integrations", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/super/integrations = %d: %s", rec.Code, rec.Body.String())
		}
		var env struct {
			Notify map[string]any `json:"notify"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode integrations: %v", err)
		}
		v, _ := env.Notify["always_notify"].(bool)
		return v
	}

	// 1) Default off in both surfaces.
	if got := getSettings(); got.AlwaysNotify {
		t.Fatalf("AlwaysNotify default = true, want false")
	}
	if getNotifyAlways() {
		t.Fatal("integrations notify.always_notify default = true, want false")
	}

	// 2) Advanced switch ON (full-struct spread, mirroring app.js handler).
	cur := getSettings()
	cur.AlwaysNotify = true
	saveSettings(cur)
	if got := getSettings(); !got.AlwaysNotify {
		t.Fatal("POST always_notify=true did not persist on /api/super/settings")
	}
	if !getNotifyAlways() {
		t.Fatal("/api/super/integrations notify.always_notify must reflect true")
	}

	// 3) Settings-page autosave changes an unrelated field and must pass the
	//    persisted always_notify through (whole-struct replacement).
	base := getSettings()
	base.NotifyLevel = "normal"
	saveSettings(base)
	after := getSettings()
	if after.NotifyLevel != "normal" {
		t.Fatalf("notify_level = %q, want normal", after.NotifyLevel)
	}
	if !after.AlwaysNotify {
		t.Fatal("Settings autosave round trip cleared always_notify — frontend must passthrough the persisted value")
	}
	if !getNotifyAlways() {
		t.Fatal("integrations notify.always_notify after autosave = false, want true")
	}

	// 4) Switch OFF persists on both surfaces.
	off := getSettings()
	off.AlwaysNotify = false
	saveSettings(off)
	if got := getSettings(); got.AlwaysNotify {
		t.Fatal("POST always_notify=false did not persist")
	}
	if getNotifyAlways() {
		t.Fatal("/api/super/integrations notify.always_notify must reflect false")
	}
}

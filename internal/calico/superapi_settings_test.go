package calico

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func settingsRequest(h http.Handler, token, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSuperSettingsPatchReplacesOnlySuppliedFields(t *testing.T) {
	t.Parallel()
	s, sp, h := newMemoryTestServer(t)
	const path = "/api/super/settings"
	call := func(method, path, body string) *httptest.ResponseRecorder {
		return settingsRequest(h, s.token, method, path, body)
	}
	seed := call(http.MethodPatch, path, `{
		"router_args":["--verbose"], "router_model":"sonnet", "worker_cwd":"~/work",
		"paused":true, "stall_minutes":12, "notify_level":"normal", "always_notify":true,
		"notify_webhook":"https://example.com/hook", "coat":" shiba ",
		"phrase_pack":"custom", "phrase_custom":" Ready \r\n \r\n Set ",
		"delegate_decision_enabled":false, "delegate_decision_label":" Go ",
		"composer_dispatch_bar_enabled":true, "engine_overrides":{"claude":{"command":"launcher"}},
		"morning_brief":{"enabled":true,"at":"8:05"}, "weekly_review":{"enabled":true,"day":"FRI","at":"11:00"}
	}`)
	if seed.Code != http.StatusOK {
		t.Fatalf("seed PATCH = %d: %s", seed.Code, seed.Body.String())
	}
	var got struct {
		Settings Settings    `json:"settings"`
		UIPrefs  UIPrefsView `json:"ui_prefs"`
	}
	if err := json.Unmarshal(seed.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.UIPrefs.Coat != "shiba" || got.UIPrefs.PhraseCustom != "Ready\nSet" ||
		got.UIPrefs.DelegateDecisionLabel != "Go" || got.UIPrefs.UpdatedAt == 0 || got.Settings.MorningBrief.At != "08:05" {
		t.Fatalf("seed values were not normalized: %+v", got)
	}
	sp.mu.Lock()
	want := sp.st.Settings
	sp.mu.Unlock()
	for _, tc := range []struct{ body, code string }{
		{`{"always_notify":false,"coat":"invalid"}`, "coat_invalid"},
		{`{"coat":"husky","engine_overrides":{"claude":{"command":"with spaces"}}}`, "invalid_engine_override"},
		{`{"notify_level":null}`, "invalid_field"},
		{`{"delegate_decision_label":null}`, "delegate_decision_label_invalid"},
		{`{"ui_prefs_updated_at":0}`, "unknown_field"},
		{`{"settings":{"paused":false}}`, "unknown_field"},
		{`{"paused":false}{}`, "invalid_json"},
		{`null`, "invalid_json"},
	} {
		rec := call(http.MethodPatch, path, tc.body)
		if rec.Code != http.StatusBadRequest || decodeEngineBody(t, rec)["code"] != tc.code {
			t.Fatalf("PATCH %s = %d: %s, want %s", tc.body, rec.Code, rec.Body.String(), tc.code)
		}
	}
	if rec := call(http.MethodPatch, path, `{}`); rec.Code != http.StatusOK {
		t.Fatalf("empty PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	unchanged := reflect.DeepEqual(sp.st.Settings, want)
	sp.mu.Unlock()
	if !unchanged {
		t.Fatal("invalid or empty PATCH changed stored fields")
	}
	rec := call(http.MethodPatch, path, `{"paused":false,"always_notify":false,"stall_minutes":0,
		"notify_webhook":"","router_args":[],"engine_overrides":{},"morning_brief":{"at":"10:05"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH explicit zero values = %d: %s", rec.Code, rec.Body.String())
	}
	want.Paused, want.AlwaysNotify, want.StallMinutes, want.NotifyWebhook = false, false, 0, ""
	want.RouterArgs, want.EngineOverrides = []string{}, nil
	want.MorningBrief = &RoutineConfig{At: "10:05"}
	sp.mu.Lock()
	next := sp.st.Settings
	sp.mu.Unlock()
	if !reflect.DeepEqual(next, want) {
		t.Fatalf("PATCH changed fields outside the request:\n got: %+v\nwant: %+v", next, want)
	}
}

func TestSuperSettingsPatchInterleavedWrites(t *testing.T) {
	const settingsPath, prefsPath = "/api/super/settings", "/api/ui-prefs"
	for _, tc := range []struct {
		name, firstPath, firstBody, secondPath, secondBody string
	}{
		{"settings then legacy prefs", settingsPath, `{"notify_level":"normal","auto_update":false}`, prefsPath, `{"coat":"husky","delegate_decision_label":" Next "}`},
		{"legacy prefs then settings", prefsPath, `{"coat":"husky","delegate_decision_label":" Next "}`, settingsPath, `{"notify_level":"normal","auto_update":false}`},
		{"unified patches", settingsPath, `{"coat":"husky","delegate_decision_label":" Next "}`, settingsPath, `{"notify_level":"normal","auto_update":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, sp, h := newMemoryTestServer(t)
			firstFlush, finishFlush := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(finishFlush) })
			var requests sync.WaitGroup
			defer requests.Wait()
			defer release()
			var firstSave sync.Once
			sp.flushSaveFn = func(db *sql.DB, snap *State, deleted []string, cache *flushCache) (map[string]string, error) {
				firstSave.Do(func() {
					close(firstFlush)
					<-finishFlush
				})
				return saveStateCachedWithSearchDelta(db, snap, deleted, cache)
			}
			first := make(chan *httptest.ResponseRecorder, 1)
			requests.Go(func() {
				first <- settingsRequest(h, s.token, http.MethodPatch, tc.firstPath, tc.firstBody)
			})
			select {
			case <-firstFlush:
			case early := <-first:
				t.Fatalf("first PATCH returned before persistence: %d %s", early.Code, early.Body.String())
			case <-time.After(5 * time.Second):
				t.Fatal("first PATCH did not reach persistence")
			}
			// The first save is paused after taking its SQLite snapshot. Let the
			// second request publish a newer state before the first flush finishes.
			changed := make(chan struct{}, 1)
			sp.mu.Lock()
			sp.subs[changed] = true
			sp.mu.Unlock()
			second := make(chan *httptest.ResponseRecorder, 1)
			requests.Go(func() {
				second <- settingsRequest(h, s.token, http.MethodPatch, tc.secondPath, tc.secondBody)
			})
			select {
			case <-changed:
			case early := <-second:
				t.Fatalf("second PATCH returned before applying its fields: %d %s", early.Code, early.Body.String())
			case <-time.After(5 * time.Second):
				t.Fatal("second PATCH did not apply its fields while the first flush was in progress")
			}
			release()
			for _, result := range []chan *httptest.ResponseRecorder{first, second} {
				if rec := <-result; rec.Code != http.StatusOK {
					t.Fatalf("interleaved PATCH = %d: %s", rec.Code, rec.Body.String())
				}
			}
			st, err := loadState(sp.db, s.home)
			if err != nil {
				t.Fatal(err)
			}
			if st.Settings.NotifyLevel != "normal" || st.Settings.autoUpdateEnabled() ||
				st.Settings.coat() != "husky" || st.Settings.delegateDecisionLabel() != "Next" || st.Settings.UIPrefsUpdatedAt == 0 {
				t.Fatalf("interleaved writes lost fields in SQLite: %+v", st.Settings)
			}
		})
	}
}

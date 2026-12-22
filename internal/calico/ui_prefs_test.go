package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestUIPrefsAPIWhitelistValidationAndPersistence(t *testing.T) {
	s, sp, _ := newMemoryTestServer(t)
	s.auths = newAuth(sp.db, s.token)
	baseTime := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return baseTime }
	h := s.Routes()

	doReq := func(method, path, body, tok string) *httptest.ResponseRecorder {
		t.Helper()
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, rd)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1) Unauthenticated access rejected with 401.
	if rec := doReq(http.MethodGet, "/api/ui-prefs", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/ui-prefs = %d, want 401", rec.Code)
	}
	if rec := doReq(http.MethodPatch, "/api/ui-prefs", `{"coat":"shiba"}`, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth PATCH /api/ui-prefs = %d, want 401", rec.Code)
	}

	// 2) Initial defaults with updated_at == 0.
	rec := doReq(http.MethodGet, "/api/ui-prefs", "", s.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/ui-prefs = %d: %s", rec.Code, rec.Body.String())
	}
	var initView UIPrefsView
	if err := json.Unmarshal(rec.Body.Bytes(), &initView); err != nil {
		t.Fatal(err)
	}
	if initView.Coat != DefaultCoatID || initView.PhrasePack != DefaultThinkingPackID ||
		initView.PhraseCustom != "" || !initView.DelegateDecisionEnabled ||
		initView.DelegateDecisionLabel != "" || initView.ComposerDispatchBarEnabled || initView.UpdatedAt != 0 {
		t.Fatalf("unexpected initial UIPrefsView: %+v", initView)
	}

	// 3) Empty PATCH {} is a no-op and must not bump updated_at.
	rec = doReq(http.MethodPatch, "/api/ui-prefs", `{}`, s.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	var noopView UIPrefsView
	_ = json.Unmarshal(rec.Body.Bytes(), &noopView)
	if noopView.UpdatedAt != 0 {
		t.Fatalf("empty PATCH bumped updated_at to %d, want 0", noopView.UpdatedAt)
	}

	// 4) Strict whitelist: unknown / privileged settings fields must be rejected with 400.
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.AskPermissions = false
	sp.mu.Unlock()
	for _, forbidden := range []string{
		`{"ask_permissions":true}`,
		`{"router_kind":"codex"}`,
		`{"router_model":"opus"}`,
		`{"worker_kind":"codex"}`,
		`{"engine_overrides":{"claude":{"command":"evil"}}}`,
		`{"notify_webhook":"https://evil.example"}`,
		`{"auto_update":false}`,
		`{"default_web_plugin":"foo"}`,
		`{"token":"stolen"}`,
		`{"coat":"shiba","ask_permissions":true}`,
		`{"unknown_key":123}`,
	} {
		rec = doReq(http.MethodPatch, "/api/ui-prefs", forbidden, s.token)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PATCH %s = %d, want 400: %s", forbidden, rec.Code, rec.Body.String())
		}
		var errResp map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
		if errResp["code"] != "unknown_field" {
			t.Fatalf("PATCH %s code = %v, want unknown_field: %s", forbidden, errResp["code"], rec.Body.String())
		}
	}
	sp.mu.Lock()
	if sp.st.Settings.AskPermissions || sp.st.Settings.RouterKind != "claude" || sp.st.Settings.coat() != DefaultCoatID || sp.st.Settings.UIPrefsUpdatedAt != 0 {
		sp.mu.Unlock()
		t.Fatalf("rejected PATCH mutated settings: %+v", sp.st.Settings)
	}
	sp.mu.Unlock()

	// 5) Invalid enum / type / null / over-length values rejected atomically without mutation.
	tooLongLabel := strings.Repeat("字", MaxDelegateDecisionLabelRunes+1)
	tooLongBody, _ := json.Marshal(map[string]any{"coat": "shiba", "delegate_decision_label": tooLongLabel})
	for _, tc := range []struct {
		body string
		code string
	}{
		{`{"coat":""}`, "coat_invalid"},
		{`{"coat":"siamese"}`, "coat_invalid"},
		{`{"coat":null}`, "coat_invalid"},
		{`{"coat":123}`, "coat_invalid"},
		{`{"phrase_pack":""}`, "phrase_pack_invalid"},
		{`{"phrase_pack":"__proto__"}`, "phrase_pack_invalid"},
		{`{"phrase_pack":null}`, "phrase_pack_invalid"},
		{`{"phrase_custom":null}`, "phrase_custom_invalid"},
		{`{"phrase_custom":42}`, "phrase_custom_invalid"},
		{`{"delegate_decision_enabled":"true"}`, "delegate_decision_enabled_invalid"},
		{`{"delegate_decision_enabled":null}`, "delegate_decision_enabled_invalid"},
		{`{"delegate_decision_label":null}`, "delegate_decision_label_invalid"},
		{string(tooLongBody), "delegate_decision_label_invalid"},
		{`{"composer_dispatch_bar_enabled":"true"}`, "composer_dispatch_bar_enabled_invalid"},
		{`{"composer_dispatch_bar_enabled":null}`, "composer_dispatch_bar_enabled_invalid"},
		{`{"composer_dispatch_bar_enabled":1}`, "composer_dispatch_bar_enabled_invalid"},
		{`null`, "invalid_json"},
		{`[]`, "invalid_json"},
		{`{"coat":"shiba"}{"coat":"husky"}`, "invalid_json"},
	} {
		rec = doReq(http.MethodPatch, "/api/ui-prefs", tc.body, s.token)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PATCH %s = %d, want 400: %s", tc.body, rec.Code, rec.Body.String())
		}
		var errResp map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
		if errResp["code"] != tc.code {
			t.Fatalf("PATCH %s code = %v, want %s: %s", tc.body, errResp["code"], tc.code, rec.Body.String())
		}
	}
	if sp.st.Settings.coat() != DefaultCoatID || sp.st.Settings.UIPrefsUpdatedAt != 0 {
		t.Fatalf("atomic validation failed; state mutated: coat=%q updated_at=%d", sp.st.Settings.coat(), sp.st.Settings.UIPrefsUpdatedAt)
	}

	// 6) Unrelated POST /api/super/settings must NOT bump ui_prefs_updated_at from 0.
	rec = doReq(http.MethodPost, "/api/super/settings", `{"settings":{"router_kind":"claude","worker_kind":"claude"}}`, s.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/super/settings = %d: %s", rec.Code, rec.Body.String())
	}
	if sp.st.Settings.UIPrefsUpdatedAt != 0 {
		t.Fatalf("unrelated /api/super/settings save bumped ui_prefs_updated_at to %d", sp.st.Settings.UIPrefsUpdatedAt)
	}

	// 7) Validate all 6 whitelisted coats & all 6 phrase packs.
	for _, c := range ValidCoatIDs() {
		payload, _ := json.Marshal(map[string]any{"coat": c})
		rec = doReq(http.MethodPatch, "/api/ui-prefs", string(payload), s.token)
		if rec.Code != http.StatusOK {
			t.Fatalf("PATCH coat=%s failed: %d %s", c, rec.Code, rec.Body.String())
		}
		var v UIPrefsView
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		if v.Coat != c || v.UpdatedAt <= 0 {
			t.Fatalf("PATCH coat=%s got %+v", c, v)
		}
	}
	for _, p := range ValidThinkingPhrasePackIDs() {
		payload, _ := json.Marshal(map[string]any{"phrase_pack": p})
		rec = doReq(http.MethodPatch, "/api/ui-prefs", string(payload), s.token)
		if rec.Code != http.StatusOK {
			t.Fatalf("PATCH phrase_pack=%s failed: %d %s", p, rec.Code, rec.Body.String())
		}
		var v UIPrefsView
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		if v.PhrasePack != p {
			t.Fatalf("PATCH phrase_pack=%s got %+v", p, v)
		}
	}

	// 8) Phrase custom normalization: control/bidi cleanup, 48-rune truncation (incl. astral),
	// 60-line cap, blank-line pruning, XSS literal preservation.
	var customLines []string
	customLines = append(customLines, "   ", "\t带制表符\x00清理\u202e\u200b…  ")
	customLines = append(customLines, strings.Repeat("测", 55))
	customLines = append(customLines, strings.Repeat("𠀀", 50))
	customLines = append(customLines, `<img src=x onerror=alert(1)>`)
	for i := 1; i <= 65; i++ {
		customLines = append(customLines, "  第 "+string(rune('A'+(i%26)))+" 句测试…  ")
	}
	rawCustom := strings.Join(customLines, "\r\n")
	patchPayload, _ := json.Marshal(map[string]any{
		"coat":                          "shiba",
		"phrase_pack":                   "custom",
		"phrase_custom":                 rawCustom,
		"delegate_decision_enabled":     false,
		"delegate_decision_label":       "  \u202e原神，\t启动！\u200b  ",
		"composer_dispatch_bar_enabled": true,
	})
	rec = doReq(http.MethodPatch, "/api/ui-prefs", string(patchPayload), s.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH normalized prefs = %d: %s", rec.Code, rec.Body.String())
	}
	var normView UIPrefsView
	if err := json.Unmarshal(rec.Body.Bytes(), &normView); err != nil {
		t.Fatal(err)
	}
	gotLines := strings.Split(normView.PhraseCustom, "\n")
	if len(gotLines) != MaxThinkingPhraseLines {
		t.Fatalf("normalized phrase_custom lines = %d, want %d", len(gotLines), MaxThinkingPhraseLines)
	}
	if gotLines[0] != "带制表符 清理…" {
		t.Fatalf("line 0 = %q, want %q", gotLines[0], "带制表符 清理…")
	}
	if utf8.RuneCountInString(gotLines[1]) != MaxThinkingPhraseRunes {
		t.Fatalf("line 1 rune count = %d, want %d", utf8.RuneCountInString(gotLines[1]), MaxThinkingPhraseRunes)
	}
	if utf8.RuneCountInString(gotLines[2]) != MaxThinkingPhraseRunes {
		t.Fatalf("line 2 astral rune count = %d, want %d", utf8.RuneCountInString(gotLines[2]), MaxThinkingPhraseRunes)
	}
	if gotLines[3] != `<img src=x onerror=alert(1)>` {
		t.Fatalf("line 3 XSS literal = %q", gotLines[3])
	}
	if normView.Coat != "shiba" || normView.PhrasePack != "custom" ||
		normView.DelegateDecisionEnabled || normView.DelegateDecisionLabel != "原神， 启动！" ||
		!normView.ComposerDispatchBarEnabled {
		t.Fatalf("unexpected normalized view: %+v", normView)
	}

	// 9) Legacy POST keeps replacement semantics for ordinary settings and
	// ignores stale appearance prefs echoed by older settings clients.
	rec = doReq(http.MethodPost, "/api/super/settings", `{"settings":{"reply_chars":320,"notify_level":"normal"}}`, s.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy POST setup = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodPost, "/api/super/settings", `{"settings":{"router_kind":"claude","worker_kind":"claude","coat":"husky","phrase_pack":"neko","phrase_custom":"old","composer_dispatch_bar_enabled":false,"ui_prefs_updated_at":1}}`, s.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/super/settings = %d: %s", rec.Code, rec.Body.String())
	}
	var legacy struct {
		Settings Settings `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Settings.ReplyChars != 0 || legacy.Settings.NotifyLevel != "quiet" {
		t.Fatalf("legacy POST no longer replaces ordinary settings: %+v", legacy.Settings)
	}
	rec = doReq(http.MethodGet, "/api/ui-prefs", "", s.token)
	var afterSettings UIPrefsView
	_ = json.Unmarshal(rec.Body.Bytes(), &afterSettings)
	if afterSettings != normView {
		t.Fatalf("unrelated settings save clobbered ui_prefs:\n got: %+v\nwant: %+v", afterSettings, normView)
	}

	// 10) Restart persistence: reload state directly from SQLite DB.
	reloaded, err := loadState(sp.db, s.home)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	if got := reloaded.Settings.uiPrefsView(); got != normView {
		t.Fatalf("reloaded ui_prefs mismatch:\n got: %+v\nwant: %+v", got, normView)
	}

	// 11) Paired machine credential can access GET/PATCH /api/ui-prefs (for CLI on nodes),
	// while still blocked on privileged /api/super/settings.
	code, _ := s.auths.newCode("machine")
	_, machineTok, err := s.auths.redeem(code, "machine", "node-box", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	if rec := doReq(http.MethodGet, "/api/ui-prefs", "", machineTok); rec.Code != http.StatusOK {
		t.Fatalf("machine GET /api/ui-prefs = %d, want 200", rec.Code)
	}
	if rec := doReq(http.MethodPatch, "/api/ui-prefs", `{"coat":"husky"}`, machineTok); rec.Code != http.StatusOK {
		t.Fatalf("machine PATCH /api/ui-prefs = %d, want 200", rec.Code)
	}
	if rec := doReq(http.MethodPost, "/api/super/settings", `{"settings":{"ask_permissions":true}}`, machineTok); rec.Code != http.StatusUnauthorized {
		t.Fatalf("machine POST /api/super/settings = %d, want 401", rec.Code)
	}
	if rec := doReq(http.MethodPatch, "/api/super/settings", `{"ask_permissions":true}`, machineTok); rec.Code != http.StatusUnauthorized {
		t.Fatalf("machine PATCH /api/super/settings = %d, want 401", rec.Code)
	}

	// 12) Reset restores defaults while keeping updated_at monotonically advancing.
	rec = doReq(http.MethodPatch, "/api/ui-prefs", `{"reset":true,"coat":"ragdoll"}`, s.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset+coat PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	var resetView UIPrefsView
	_ = json.Unmarshal(rec.Body.Bytes(), &resetView)
	if resetView.Coat != "ragdoll" || resetView.PhrasePack != DefaultThinkingPackID ||
		resetView.PhraseCustom != "" || !resetView.DelegateDecisionEnabled ||
		resetView.DelegateDecisionLabel != "" || resetView.ComposerDispatchBarEnabled ||
		resetView.UpdatedAt <= normView.UpdatedAt {
		t.Fatalf("unexpected reset+coat view: %+v (prev updated_at=%d)", resetView, normView.UpdatedAt)
	}
}

func TestUIPrefsSSEBroadcast(t *testing.T) {
	s, _, _ := newMemoryTestServer(t)
	s.broadcaster().pollInterval = 25 * time.Millisecond
	ts := httptest.NewServer(s.Routes())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/super/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d", resp.StatusCode)
	}

	events := make(chan superView, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		var evName string
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "event: ") {
				evName = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") && evName == "super" {
				var sv superView
				if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &sv) == nil {
					select {
					case events <- sv:
					default:
					}
				}
			}
		}
	}()

	// Wait for initial snapshot on SSE.
	select {
	case first := <-events:
		if first.UIPrefs == nil || first.UIPrefs.Coat != DefaultCoatID || first.UIPrefs.UpdatedAt != 0 {
			t.Fatalf("unexpected initial SSE ui_prefs: %+v", first.UIPrefs)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for initial SSE super event")
	}

	// PATCH the unified settings route and confirm live SSE push without reconnect.
	body := `{"coat":"black-cat","phrase_pack":"custom","phrase_custom":"第一句…\n第二句…","delegate_decision_enabled":true,"delegate_decision_label":"原神，启动！","composer_dispatch_bar_enabled":true}`
	patchReq, err := http.NewRequestWithContext(ctx, http.MethodPatch, ts.URL+"/api/super/settings", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	patchReq.Header.Set("Authorization", "Bearer "+s.token)
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /api/super/settings = %d", patchResp.StatusCode)
	}

	for {
		select {
		case sv := <-events:
			if sv.UIPrefs != nil && sv.UIPrefs.UpdatedAt > 0 {
				if sv.UIPrefs.Coat != "black-cat" ||
					sv.UIPrefs.PhrasePack != "custom" ||
					sv.UIPrefs.PhraseCustom != "第一句…\n第二句…" ||
					!sv.UIPrefs.DelegateDecisionEnabled ||
					sv.UIPrefs.DelegateDecisionLabel != "原神，启动！" ||
					!sv.UIPrefs.ComposerDispatchBarEnabled {
					t.Fatalf("unexpected broadcasted ui_prefs: %+v", sv.UIPrefs)
				}
				if sv.DelegateDecision == nil || !sv.DelegateDecision.Enabled || sv.DelegateDecision.Label != "原神，启动！" {
					t.Fatalf("broadcasted delegate_decision out of sync: %+v", sv.DelegateDecision)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for updated ui_prefs SSE broadcast")
		}
	}
}

func TestCLIPrefsGetSetResetAndSecurity(t *testing.T) {
	s, sp, _ := newMemoryTestServer(t)
	ts := httptest.NewServer(s.Routes())
	defer ts.Close()

	call := func(method, path string, body any) ([]byte, error) {
		var rd io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				return nil, err
			}
			rd = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, ts.URL+path, rd)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+s.token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		out, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 300 {
			return nil, cliHubResponseError(resp, out)
		}
		return out, nil
	}

	run := func(stdin string, args ...string) (string, string, error) {
		var stdout, stderr bytes.Buffer
		err := runPrefsCLI(args, call, strings.NewReader(stdin), &stdout, &stderr)
		return stdout.String(), stderr.String(), err
	}

	// 1) --help lists all 6 coats by cat slug, all 6 packs, and safety boundary.
	out, _, err := run("", "--help")
	if err != nil {
		t.Fatalf("prefs --help failed: %v", err)
	}
	for _, want := range []string{"calico | ginger | silver-shaded | russian-blue | ragdoll | black-cat", "minimal", "neko", "anime", "worker", "custom", "--coat", "--phrase-pack", "--phrase-custom-file", "--delegate-enabled", "--delegate-label", "--composer-dispatch-bar", "--reset"} {
		if !strings.Contains(out, want) {
			t.Fatalf("prefs --help missing %q:\n%s", want, out)
		}
	}
	for _, legacy := range []string{"border-calico", "shiba", "husky"} {
		if strings.Contains(out, legacy) {
			t.Fatalf("prefs --help must show cat slugs, found legacy coat ID %q:\n%s", legacy, out)
		}
	}

	// 2) get --json returns default state.
	out, _, err = run("", "get", "--json")
	if err != nil {
		t.Fatalf("prefs get --json: %v", err)
	}
	var v UIPrefsView
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("unmarshal get --json: %v (%s)", err, out)
	}
	if v.Coat != DefaultCoatID || v.PhrasePack != DefaultThinkingPackID || v.ComposerDispatchBarEnabled || v.UpdatedAt != 0 {
		t.Fatalf("unexpected get --json: %+v", v)
	}

	// 3) set with coat, custom phrases, space-separated --delegate-enabled false, --composer-dispatch-bar true, and label.
	out, _, err = run("", "set",
		"--coat", "ginger",
		"--phrase-pack", "custom",
		"--phrase-custom", "正在翻源码…\n正在跑单测…",
		"--delegate-enabled", "false",
		"--delegate-label", "原神，启动！",
		"--composer-dispatch-bar", "true",
		"--json",
	)
	if err != nil {
		t.Fatalf("prefs set failed: %v", err)
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatal(err)
	}
	if v.Coat != "shiba" || v.PhrasePack != "custom" || v.PhraseCustom != "正在翻源码…\n正在跑单测…" ||
		v.DelegateDecisionEnabled || v.DelegateDecisionLabel != "原神，启动！" || !v.ComposerDispatchBarEnabled || v.UpdatedAt <= 0 {
		t.Fatalf("unexpected set result: %+v", v)
	}

	// 4) --phrase-custom-file from disk & stdin ("-"), and clearing with empty string.
	tmpFile := filepath.Join(t.TempDir(), "phrases.txt")
	if err := os.WriteFile(tmpFile, []byte("  第一句… \n\n第二句…\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = run("", "set", "--phrase-custom-file", tmpFile, "--delegate-enabled=true", "--json")
	if err != nil {
		t.Fatalf("prefs set --phrase-custom-file failed: %v", err)
	}
	_ = json.Unmarshal([]byte(out), &v)
	if v.PhraseCustom != "第一句…\n第二句…" || !v.DelegateDecisionEnabled || v.Coat != "shiba" {
		t.Fatalf("unexpected file set result: %+v", v)
	}

	out, _, err = run("来自标准输入一…\n来自标准输入二…\n", "set", "--phrase-custom-file", "-", "--json")
	if err != nil {
		t.Fatalf("prefs set stdin failed: %v", err)
	}
	_ = json.Unmarshal([]byte(out), &v)
	if v.PhraseCustom != "来自标准输入一…\n来自标准输入二…" {
		t.Fatalf("unexpected stdin result: %+v", v)
	}

	// Clear label & custom text with explicit empty string flags.
	out, _, err = run("", "set", "--delegate-label", "", "--phrase-custom", "", "--json")
	if err != nil {
		t.Fatalf("prefs set empty clear failed: %v", err)
	}
	_ = json.Unmarshal([]byte(out), &v)
	if v.DelegateDecisionLabel != "" || v.PhraseCustom != "" || v.Coat != "shiba" {
		t.Fatalf("empty clear failed: %+v", v)
	}

	// Human-readable get output shows the cat slug; --json keeps the wire ID.
	out, _, err = run("", "get")
	if err != nil || !strings.Contains(out, "coat:                          ginger\n") || strings.Contains(out, "shiba") || !strings.Contains(out, "composer_dispatch_bar_enabled: true") {
		t.Fatalf("human get failed: err=%v out=%q", err, out)
	}

	// Legacy coat IDs stay accepted as CLI input.
	out, _, err = run("", "set", "--coat", "husky")
	if err != nil || !strings.Contains(out, "coat:                          silver-shaded\n") {
		t.Fatalf("legacy coat ID set failed: err=%v out=%q", err, out)
	}
	out, _, err = run("", "get", "--json")
	if err != nil {
		t.Fatalf("prefs get --json after legacy set: %v", err)
	}
	_ = json.Unmarshal([]byte(out), &v)
	if v.Coat != "husky" {
		t.Fatalf("legacy coat ID must persist as wire ID husky, got %+v", v)
	}

	// 5) --reset restores defaults cleanly.
	out, _, err = run("", "set", "--reset", "--json")
	if err != nil {
		t.Fatalf("prefs set --reset failed: %v", err)
	}
	_ = json.Unmarshal([]byte(out), &v)
	if v.Coat != DefaultCoatID || v.PhrasePack != DefaultThinkingPackID || v.PhraseCustom != "" ||
		!v.DelegateDecisionEnabled || v.DelegateDecisionLabel != "" || v.ComposerDispatchBarEnabled || v.UpdatedAt <= 0 {
		t.Fatalf("unexpected reset result: %+v", v)
	}

	// 6) Security & input validation rejections (never mutates security/engine fields).
	for _, badArgs := range [][]string{
		{"set"},
		{"set", "--ask-permissions", "true"},
		{"set", "--router-kind", "codex"},
		{"set", "--coat", "siamese"},
		{"set", "--coat", "Calico"},
		{"set", "--phrase-pack", "unknown"},
		{"set", "--phrase-custom", "a", "--phrase-custom-file", tmpFile},
		{"set", "--delegate-enabled", "maybe"},
		{"set", "--delegate-label", strings.Repeat("甲", MaxDelegateDecisionLabelRunes+1)},
		{"set", "--composer-dispatch-bar", "maybe"},
		{"set", "stray-positional"},
		{"get", "stray-positional"},
		{"delete"},
	} {
		if _, _, err := run("", badArgs...); err == nil {
			t.Fatalf("expected error for args %v, got nil", badArgs)
		}
	}

	// 7) ROUTER.md stays within byte budget and mentions `prefs`.
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	routerBytes, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	checkRouterDocBudget(t, routerBytes)
	if !strings.Contains(string(routerBytes), "`prefs`") {
		t.Fatalf("ROUTER.md missing `prefs` command reference")
	}
}

func TestCLICoatSlugsCoverWireIDs(t *testing.T) {
	t.Parallel()
	ids := ValidCoatIDs()
	if len(cliCoatSlugs) != len(ids) {
		t.Fatalf("cliCoatSlugs has %d entries, want one per wire ID %v", len(cliCoatSlugs), ids)
	}
	for _, id := range ids {
		slug := cliCoatSlug(id)
		for _, in := range []string{slug, " " + id + " "} {
			if got, err := cliCoatID(in); err != nil || got != id {
				t.Fatalf("cliCoatID(%q) = %q, %v; want %q", in, got, err, id)
			}
		}
	}
	if _, err := cliCoatID("shiba-inu"); err == nil || !strings.Contains(err.Error(), "allowed: calico, ginger, silver-shaded, russian-blue, ragdoll, black-cat") {
		t.Fatalf("invalid coat error must list cat slugs, got %v", err)
	}
}

func TestWebUIPrefsSyncMigrationXSSAndTDZ(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	script := `
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assert = require("node:assert/strict");

const rootDir = process.cwd();
const webBundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const webAppSrc = webBundle.readWebAppJS(rootDir);
const webPanelsSrc = webBundle.readWebAppPanelsJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

function runSuite(label, src, panels) {
  const patchPath = "/api/super/settings";
  function makeClassList() {
    const set = new Set();
    return {
      add(...cs) { cs.forEach((c) => c && set.add(c)); },
      remove(...cs) { cs.forEach((c) => set.delete(c)); },
      toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
      contains(c) { return set.has(c); },
      toString() { return [...set].join(" "); },
    };
  }
  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map();
    const attrs = new Map();
    const styles = new Map();
    const el = {
      id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
      hidden: false, inert: false, disabled: false, value: "", open: false, tabIndex: 0,
      textContent: "", innerHTML: "", className: "", title: "", href: "",
      scrollTop: 0, scrollHeight: 800, clientHeight: 600, scrollWidth: 800, clientWidth: 1000,
      offsetWidth: 300, offsetHeight: 60, offsetParent: {}, isConnected: true, children: [], dataset: {},
      classList: makeClassList(),
      style: {
        transform: "", opacity: "", transition: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      _qs: {}, _qsa: {},
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener() {},
      dispatch(t, ev = {}) {
        const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, stopImmediatePropagation() {}, ...ev };
        for (const fn of [...(listeners.get(t) || [])]) fn(e);
        return e;
      },
      querySelector(sel) {
        if (sel === '.coat-pick[data-pref="coat"]' || sel === '.phrase-pick[data-pref="phrasePack"]') {
          return el._qs[sel] || null;
        }
        if (el._qs[sel]) return el._qs[sel];
        const child = makeEl(sel);
        el._qs[sel] = child;
        return child;
      },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      closest() { return null; },
      contains(n) { return n === el; },
      matches() { return false; },
      focus() {}, blur() {},
      append() {}, appendChild(c) { return c; }, removeChild(c) { return c; }, remove() {},
      getBoundingClientRect() { return { top: 0, left: 0, right: 300, bottom: 600, width: 300, height: 600 }; },
    };
    return el;
  }

  function bootEnv(seedStorage, fetchImpl) {
    const storage = new Map(seedStorage || []);
    const bySel = new Map();
    const getEl = (sel) => {
      if (!bySel.has(sel)) {
        const id = sel.startsWith("#") ? sel.slice(1) : "";
        const tag = sel.includes("input") ? "INPUT" : sel.includes("textarea") ? "TEXTAREA" : "DIV";
        bySel.set(sel, makeEl(id, tag));
      }
      return bySel.get(sel);
    };
    const appEl = getEl("#app");
    const loginEl = getEl("#login");
    const prefsBody = getEl("#prefs-body");
    const wkEl = getEl("#super-working");
    const superThread = getEl("#super-thread");
    const superScroller = makeEl("super-scroller");
    superThread.parentElement = superScroller;
    for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
      const f = getEl(formSel);
      f._qs["textarea"] = getEl(inputSel);
      f._qs[".send"] = makeEl(formSel + " .send");
      f._qs[".files"] = makeEl(formSel + " .files");
      f._qs[".attach"] = makeEl(formSel + " .attach");
      f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
    }
    getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
    getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
    const metaCS = makeEl("meta-cs", "META");
    const metaLight = makeEl("meta-light", "META"); metaLight.dataset.themeColor = "light";
    const metaDark = makeEl("meta-dark", "META"); metaDark.dataset.themeColor = "dark";

    let nextTimerId = 1;
    const timers = new Map();
    const doc = {
      documentElement: makeEl("html", "HTML"),
      body: makeEl("body", "BODY"),
      activeElement: null,
      hidden: false,
      title: "Calico",
      hasFocus: () => true,
      createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
      createDocumentFragment: () => makeEl("", "#FRAGMENT"),
      createTextNode: (t) => ({ nodeType: 3, textContent: String(t ?? "") }),
      getElementById: (id) => getEl("#" + id),
      querySelector: (sel) => (sel === 'meta[name="color-scheme"]' ? metaCS : sel === "dialog[open]" ? null : getEl(sel)),
      querySelectorAll: (sel) => (sel === 'meta[name="theme-color"]' ? [metaLight, metaDark] : []),
      addEventListener() {},
      removeEventListener() {},
      dispatchEvent() {},
      fonts: { ready: Promise.resolve() },
    };
    const patchCalls = [];
    const ctx = {
      console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
      setTimeout: (fn, ms) => { const id = nextTimerId++; timers.set(id, { id, fn, ms: Number(ms) || 0 }); return id; },
      clearTimeout: (id) => timers.delete(id),
      setInterval: () => 0, clearInterval() {}, queueMicrotask,
      requestAnimationFrame: (fn) => { fn(0); return 1; }, cancelAnimationFrame() {},
      document: doc,
      location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "", protocol: "http:", host: "127.0.0.1:7788" },
      history: { state: null, pushState() {}, replaceState() {}, back() {} },
      navigator: { platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
      isSecureContext: true, innerWidth: 1440, innerHeight: 900,
      visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
      CSS: { escape: (s) => String(s), supports: () => true },
      HTMLDialogElement: { prototype: {} },
      Blob, Uint8Array, TextEncoder, atob, AbortController,
      crypto: { randomUUID: () => "uipref-uuid" },
      performance: { now: () => 0 },
      Event: class Event { constructor(t) { this.type = t; } },
      CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
      ResizeObserver: class { observe() {} disconnect() {} },
      MutationObserver: class { observe() {} disconnect() {} },
      IntersectionObserver: class { observe() {} disconnect() {} },
      EventSource: class { constructor() { this.readyState = 1; } addEventListener() {} close() {} },
      Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
      localStorage: {
        getItem: (k) => (storage.has(k) ? storage.get(k) : null),
        setItem: (k, v) => storage.set(k, String(v)),
        removeItem: (k) => storage.delete(k),
      },
      matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
      getComputedStyle: () => ({ getPropertyValue: () => "" }),
      addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
      fetch: async (url, init = {}) => {
        const u = String(url);
        const method = (init.method || "GET").toUpperCase();
        const body = init.body ? JSON.parse(init.body) : null;
        if (u === patchPath && method === "PATCH") {
          patchCalls.push(body);
        }
        if (fetchImpl) return fetchImpl(u, method, body);
        return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => "{}" };
      },
    };
    ctx.window = ctx;
    ctx.globalThis = ctx;

    vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
    const marker = "  boot();\n})();";
    const hook = [
      "  globalThis.__U = {",
      "    prefs, applyLook, renderPrefs, setView: (v) => { view = v; }, setPrefsTab,",
      "    applyUIPrefsFromHub, loadUIPrefs, selectCoatPref, selectThinkingPhrasePack,",
      "    flushPhraseCustomHubSync, resetUIPrefsSyncState,",
      "    normSup, applyLiveSuper, renderSuper, replyOptsMarkup,",
      "    delegateDecisionEnabled, delegateDecisionLabel, delegateDecisionCustomLabel,",
      "    composerDispatchBarEnabled, saveComposerDispatchBarEnabled,",
      "    resolveThinkingPhrasePool, resolveSuperWorkingText,",
      "    setLiveSynced: (v) => { liveSuperSynced = v; },",
      "    setSup: (s) => { sup = s; },",
      "  };",
      "})();",
    ].join("\n");
    assert.equal(src.includes(marker), true, label + ": expected boot() marker");
    vm.runInNewContext(src.replace(marker, hook), ctx, { filename: label });
    vm.runInNewContext(panels, ctx, { filename: label + ":app-panels.js" });
    return { ctx, U: ctx.__U, doc, storage, patchCalls, timers, appEl, loginEl, prefsBody, wkEl };
  }

  return (async () => {
    // A) Pre-seeded legacy localStorage + sideCollapsed TDZ boot regression + one-time silent migration
    {
      let hubState = {
        coat: "border-calico",
        phrase_pack: "calico",
        phrase_custom: "",
        delegate_decision_enabled: true,
        delegate_decision_label: "",
        composer_dispatch_bar_enabled: false,
        updated_at: 0,
      };
      const env = bootEnv([
        ["calico.sideCollapsed", "true"],
        ["calico.coat", JSON.stringify("shiba")],
        ["calico.phrasePack", JSON.stringify("neko")],
        ["calico.phraseCustom", JSON.stringify("自定义迁移一…\n自定义迁移二…")],
        ["calico.delegateDecisionEnabled", JSON.stringify(false)],
        ["calico.delegateDecisionLabel", JSON.stringify("旧委托文案")],
        ["calico.composerDispatchBarEnabled", JSON.stringify(true)],
      ], async (u, method, body) => {
        if (u === "/api/super/settings" && method === "PATCH") {
          hubState = { ...hubState, ...body, updated_at: 1001 };
          return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => JSON.stringify({ ui_prefs: hubState }) };
        }
        return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => JSON.stringify(hubState) };
      });
      assert.equal(env.appEl.classList.contains("side-collapsed"), true, label + ": sideCollapsed restored with zero TDZ");
      assert.equal(env.doc.documentElement.dataset.coat, "shiba", label + ": initial coat applied from localStorage cache");

      // First live snapshot with updated_at === 0 triggers one-time silent migration.
      env.U.applyUIPrefsFromHub(hubState, { fromSSE: true });
      await new Promise((r) => setTimeout(r, 0));
      assert.equal(env.patchCalls.length, 1, label + ": exactly one migration PATCH sent");
      assert.equal(env.patchCalls[0].coat, "shiba");
      assert.equal(env.patchCalls[0].phrase_pack, "neko");
      assert.equal(env.patchCalls[0].phrase_custom, "自定义迁移一…\n自定义迁移二…");
      assert.equal(env.patchCalls[0].delegate_decision_enabled, false);
      assert.equal(env.patchCalls[0].delegate_decision_label, "旧委托文案");
      assert.equal(env.patchCalls[0].composer_dispatch_bar_enabled, true);

      // Idempotent: a second updated_at === 0 snapshot does NOT re-migrate.
      env.U.applyUIPrefsFromHub({ coat: "border-calico", phrase_pack: "calico", phrase_custom: "", delegate_decision_enabled: true, delegate_decision_label: "", updated_at: 0 }, { fromSSE: true });
      await new Promise((r) => setTimeout(r, 0));
      assert.equal(env.patchCalls.length, 1, label + ": migration is strictly idempotent");
    }

    // B) Fresh empty localStorage + Hub updated_at === 0 must NOT send migration PATCH.
    {
      const env = bootEnv([], null);
      env.U.applyUIPrefsFromHub({ coat: "border-calico", phrase_pack: "calico", phrase_custom: "", delegate_decision_enabled: true, delegate_decision_label: "", updated_at: 0 }, { fromSSE: true });
      await new Promise((r) => setTimeout(r, 0));
      assert.equal(env.patchCalls.length, 0, label + ": fresh defaults must not send migration PATCH");
    }

    // C) Authoritative Hub (updated_at > 0) overrides old localStorage + live SSE hot-sync + XSS escaping.
    {
      const env = bootEnv([
        ["calico.coat", JSON.stringify("shiba")],
        ["calico.phrasePack", JSON.stringify("minimal")],
        ["calico.delegateDecisionLabel", JSON.stringify("旧本地文案")],
      ], null);
      env.U.setView("calico");
      env.U.setLiveSynced(true);
      const nowIso = new Date().toISOString();
      const card = { id: "e1", role: "calico", text: "怎么推进？", at: nowIso, options: ["方案 A", "方案 B"] };

      env.U.applyLiveSuper({
        router: { alive: true, status: "working", turn_kind: "chat" },
        entries: [card],
        pending: [{ id: "e1", at: nowIso, summary: "怎么推进？", options: card.options, kind: "opt" }],
        pinned: [],
        workers: [],
        ui_prefs: {
          coat: "black-cat",
          phrase_pack: "custom",
          phrase_custom: "<img src=x onerror=alert(1)>\n第二句自定义…",
          delegate_decision_enabled: true,
          delegate_decision_label: "<b>原神，启动！</b>",
          composer_dispatch_bar_enabled: true,
          updated_at: 2000,
        },
      });
      await new Promise((r) => setTimeout(r, 0));
      assert.equal(env.patchCalls.length, 0, label + ": authoritative Hub (updated_at > 0) must not trigger migration");
      assert.equal(env.doc.documentElement.dataset.coat, "black-cat", label + ": SSE hot-updates data-coat");
      assert.equal(env.storage.get("calico.coat"), JSON.stringify("black-cat"), label + ": SSE updates localStorage coat cache");
      assert.equal(env.storage.get("calico.phrasePack"), JSON.stringify("custom"), label + ": SSE updates localStorage phrasePack cache");
      assert.equal(env.storage.get("calico.delegateDecisionLabel"), JSON.stringify("<b>原神，启动！</b>"), label + ": SSE updates delegate cache");
      assert.equal(env.storage.get("calico.composerDispatchBarEnabled"), JSON.stringify(true), label + ": SSE updates composerDispatchBar cache");
      assert.equal(env.U.composerDispatchBarEnabled(), true, label + ": SSE enables composerDispatchBar in memory");
      assert.equal(env.U.delegateDecisionLabel(), "<b>原神，启动！</b>");

      // Check decision bar markup escapes XSS payload safely.
      const markup = env.U.replyOptsMarkup(card, 0, [card], new Set(["e1"]));
      assert.equal(markup.includes("<b>原神"), false, label + ": delegate button HTML must escape tags");
      assert.equal(markup.includes("&lt;b&gt;原神，启动！&lt;/b&gt;"), true, label + ": escaped delegate button label rendered");

      // Check thinking phrase pool resolves custom phrases cleanly.
      const pool = env.U.resolveThinkingPhrasePool();
      assert.equal(pool.packId, "custom");
      assert.equal(pool.items.length, 2);
      assert.equal(pool.items[0], "<img src=x onerror=alert(1)>");
      assert.equal(pool.items[1], "第二句自定义…");

      // Check Appearance panel reflects live state and escapes XSS payloads.
      env.U.setView("prefs");
      env.U.setPrefsTab("appearance");
      env.U.renderPrefs();
      const html = env.prefsBody.innerHTML;
      assert.equal(html.includes('data-v="black-cat"'), true);
      assert.equal(html.includes('class="coat-opt on" role="radio" aria-checked="true" tabindex="0" data-v="black-cat"'), true, label + ": coat radio synced");
      assert.equal(html.includes("<img src=x onerror=alert(1)>"), false, label + ": prefs HTML must not contain unescaped img tag");
      assert.equal(html.includes("&lt;img src=x onerror=alert(1)&gt;"), true, label + ": prefs HTML escapes custom phrase");
      assert.equal(html.includes("&lt;b&gt;原神，启动！&lt;/b&gt;"), true, label + ": prefs HTML escapes delegate label");
      assert.equal(html.includes('data-dispatch-bar-pref="enabled"'), true, label + ": prefs HTML renders composer dispatch bar switch");
      assert.equal(html.includes('aria-checked="true" data-dispatch-bar-pref="enabled"'), true, label + ": composer dispatch bar switch reflects SSE true");
    }

    // D) Device-local preferences stay in the browser;
    // offline errors degrade gracefully with zero uncaught rejections.
    {
      const env = bootEnv([], async () => { throw new Error("offline"); });
      env.U.setView("prefs");
      env.U.setPrefsTab("appearance");
      env.U.renderPrefs();

      for (const [k, v] of [["theme", "dark"], ["lang", "en"], ["font", "serif"], ["text", "large"], ["sendKey", "mod"]]) {
        const grp = makeEl("g-" + k); grp.dataset.pref = k;
        const btn = makeEl("b-" + k, "BUTTON"); btn.dataset.v = v;
        btn.closest = (sel) => (sel.includes(".seg") ? btn : sel === "[data-pref]" ? grp : null);
        env.prefsBody.dispatch("click", { target: btn });
      }
      assert.equal(env.patchCalls.length, 0, label + ": device-local prefs issue no settings PATCH");

      // Whitelisted coat & phrasePack still work locally even when Hub is offline (zero crash).
      env.U.selectCoatPref("ragdoll");
      env.U.selectThinkingPhrasePack("worker");
      await new Promise((r) => setTimeout(r, 0));
      assert.equal(env.storage.get("calico.coat"), JSON.stringify("ragdoll"));
      assert.equal(env.storage.get("calico.phrasePack"), JSON.stringify("worker"));
      assert.equal(env.patchCalls.length, 2, label + ": coat and phrasePack attempt PATCH " + patchPath);
      assert.equal(env.patchCalls[0].coat, "ragdoll");
      assert.equal(env.patchCalls[1].phrase_pack, "worker");
    }
  })();
}

(async () => {
  await runSuite("web/app.js", webAppSrc, webPanelsSrc);
  console.log("ALL UI PREFS WEB TESTS PASSED");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("node ui-prefs test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL UI PREFS WEB TESTS PASSED") {
		t.Fatalf("missing completion marker:\n%s", string(out))
	}
}

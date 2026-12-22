package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func samplePluginMessageAction() LocalPluginMessageAction {
	return LocalPluginMessageAction{ID: "inspect", Title: "Inspect", TitleZH: "Localized label", Icon: "plug", Scope: "topic", Path: "/api/inspect"}
}

func TestLocalPluginMessageActionsValidation(t *testing.T) {
	t.Parallel()
	valid := samplePluginMessageAction()
	valid.Summary = true
	if err := validatePluginMessageActions([]LocalPluginMessageAction{valid}); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"topic", "message"} {
		for _, path := range []string{"/inspect", "/api/inspect-v2_1", "/A/0"} {
			action := samplePluginMessageAction()
			action.Scope, action.Path = scope, path
			if err := validatePluginMessageActions([]LocalPluginMessageAction{action}); err != nil {
				t.Errorf("valid %s action %s rejected: %v", scope, path, err)
			}
		}
	}
	for _, field := range []string{"id", "title", "title_zh", "icon", "scope", "path"} {
		cases := map[string][]string{
			"id":       {"", "1bad", "Upper", "has space", "bad.dot", strings.Repeat("a", 33)},
			"title":    {"", "   ", "line\nnext", "tab\tlabel", "delete\x7f", "line\u2028next", "line\u2029next", strings.Repeat("a", 49)},
			"title_zh": {"  ", "line\rnext", strings.Repeat("a", 49)},
			"icon":     {"unknown", "PLUG", "<svg>"},
			"scope":    {"", "all", "Topic"},
			"path":     {"", "/", "api/inspect", "//outside.example/inspect", "/api//inspect", "/api/", "/api/../inspect", "/api/./inspect", "/api/file.json", "/api/%2e%2e", "/api?value=1", "/api#part", "/api\\inspect", "/api:inspect", "/api;inspect", "/api inspect", "/api\ninspect", "/api/\u00e9", "https://outside.example/inspect", strings.Repeat("/a", 1025)},
		}
		for _, value := range cases[field] {
			t.Run(field+"/"+fmt.Sprintf("%q", value), func(t *testing.T) {
				action := samplePluginMessageAction()
				switch field {
				case "id":
					action.ID = value
				case "title":
					action.Title = value
				case "title_zh":
					action.TitleZH = value
				case "icon":
					action.Icon = value
				case "scope":
					action.Scope = value
				case "path":
					action.Path = value
				}
				if err := validatePluginMessageActions([]LocalPluginMessageAction{action}); err == nil {
					t.Fatal("invalid action accepted")
				}
			})
		}
	}
	for _, value := range []bool{true, false} {
		action := samplePluginMessageAction()
		action.Scope = "message"
		action.Summary = value
		if err := validatePluginMessageActions([]LocalPluginMessageAction{action}); (err != nil) != value {
			t.Errorf("message action with summary=%v: %v", value, err)
		}
	}
	if err := validatePluginMessageActions([]LocalPluginMessageAction{valid, valid}); err == nil {
		t.Fatal("duplicate IDs accepted")
	}
	actions := make([]LocalPluginMessageAction, 5)
	for i := range actions {
		actions[i] = samplePluginMessageAction()
		actions[i].ID = fmt.Sprintf("action-%d", i)
	}
	if err := validatePluginMessageActions(actions[:4]); err != nil {
		t.Fatal(err)
	}
	if err := validatePluginMessageActions(actions); err == nil {
		t.Fatal("five actions accepted")
	}
}

func TestLocalPluginBuiltinIcons(t *testing.T) {
	t.Parallel()
	for _, icon := range []string{"gauge", "chart", "activity"} {
		t.Run(icon, func(t *testing.T) {
			dir := t.TempDir()
			actions := fmt.Sprintf(`[{"id":"inspect","title":"Inspect","icon":%q,"scope":"topic","path":"/inspect"}]`, icon)
			manifest := fmt.Sprintf(`{
				"schema_version":2, "id":"icon-demo", "name":"Icon Demo", "description":"A sample plugin.",
				"kind":"service", "version":"1.0.0", "min_calico_version":"0.1.0", "permissions":{"access":"read_only"},
				"icon":%q, "sidebar":{"title":"Metrics","path":"/metrics","icon":%q}, "message_actions":%s
			}`, icon, icon, actions)
			path := filepath.Join(dir, "plugin.json")
			if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
				t.Fatal(err)
			}
			loaded, _, err := loadLocalPluginManifestFile(path, "icon-demo")
			if err != nil {
				t.Fatal(err)
			}
			if loaded.Icon != icon || loaded.Sidebar == nil || loaded.Sidebar.Icon != icon || len(loaded.MessageActions) != 1 || loaded.MessageActions[0].Icon != icon {
				t.Fatalf("built-in icon was not preserved: %+v", loaded)
			}
			if result := validateOnePluginDir(dir, filepath.Join(dir, ".calico"), dir, true); !result.Valid {
				t.Fatalf("strict validation rejected built-in icon: %+v", result)
			}
			if got := sanitizeDynamicPluginMessageActions(json.RawMessage(actions)); len(got) != 1 || got[0].Icon != icon {
				t.Fatalf("dynamic action lost built-in icon: %+v", got)
			}
		})
	}
}

func TestLocalPluginMessageActionsDynamicSanitization(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`[]`, `null`, `{}`, `true`, `"invalid"`, `[null]`, `[1]`,
		`[{"id":"inspect","title":"Inspect","scope":"topic","path":"/api","icon":"unknown"}]`,
		`[{"id":"inspect","title":"Inspect","scope":"topic","path":"/api","summary":"yes"}]`,
		`[{"id":"inspect","title":"Inspect","scope":"topic","path":"//outside.example"}]`,
	} {
		var parsed statusCmdJSON
		if err := json.Unmarshal([]byte(`{"state":"running","message_actions":`+raw+`}`), &parsed); err != nil {
			t.Fatal(err)
		}
		if parsed.State != "running" {
			t.Fatal("action data corrupted plugin state")
		}
		got := sanitizeDynamicPluginMessageActions(parsed.MessageActions)
		if got == nil || len(got) != 0 {
			t.Fatalf("invalid or empty override %s produced %#v", raw, got)
		}
	}
	valid := `[{"id":"inspect","title":"Inspect","scope":"topic","path":"/api/inspect","summary":true,"future_option":{"enabled":true}}]`
	got := sanitizeDynamicPluginMessageActions(json.RawMessage(valid))
	if len(got) != 1 || !got[0].Summary {
		t.Fatalf("valid override with a future field lost flags: %+v", got)
	}
}

func TestLocalPluginMessageActionJSONKnownFieldTypes(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"id", "title", "title_zh", "icon", "scope", "path", "summary"} {
		t.Run(field, func(t *testing.T) {
			raw := []byte(fmt.Sprintf(`{%q:{"invalid":true},"future_option":true}`, field))
			var action LocalPluginMessageAction
			if err := json.Unmarshal(raw, &action); err == nil {
				t.Fatalf("invalid known field %s accepted alongside a future field", field)
			}
		})
	}
}

func TestLocalPluginMessageActionsManifestLoading(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	manifest := `{"schema_version":2,"id":"action-demo","name":"Action Demo","description":"A sample plugin.","kind":"service","version":"1.0.0","min_calico_version":"0.1.0","permissions":{"access":"read_only"},"message_actions":%s}`
	for _, tc := range []struct {
		actions string
		valid   bool
		unknown bool
	}{
		{`[{"id":"inspect","title":"Inspect","scope":"topic","path":"/api/inspect"}]`, true, false},
		{`[{"id":"inspect","title":"Inspect","scope":"topic","path":"/api/inspect","unknown":true}]`, true, true},
		{`[{"id":"inspect","title":"Inspect","scope":"topic","path":"/api/inspect","icon":"unknown"}]`, false, false},
		{`[{"id":"inspect","title":"Inspect","scope":"topic","path":"/api/../inspect"}]`, false, false},
		{`[{"id":"inspect","title":"Inspect","scope":"topic","path":"/api/inspect","summary":"yes"}]`, false, false},
		{`[{"id":"inspect","title":"Inspect","scope":5,"path":"/api/inspect","unknown":true}]`, false, true},
		{`{}`, false, false},
	} {
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(fmt.Sprintf(manifest, tc.actions)), 0o644); err != nil {
			t.Fatal(err)
		}
		_, _, err := loadLocalPluginManifestFile(filepath.Join(dir, "plugin.json"), "action-demo")
		if (err == nil) != tc.valid {
			t.Fatalf("actions %s: got error %v, valid=%v", tc.actions, err, tc.valid)
		}
		for _, strict := range []bool{false, true} {
			result := validateOnePluginDir(dir, filepath.Join(dir, ".calico"), dir, strict)
			if wantValid := tc.valid && !(strict && tc.unknown); result.Valid != wantValid {
				t.Fatalf("actions %s (strict=%v): validation=%+v, want valid=%v", tc.actions, strict, result, wantValid)
			}
			foundUnknown := false
			for _, check := range result.Checks {
				if check.Name != "unknown_fields" {
					continue
				}
				foundUnknown = true
				wantStatus := "warn"
				if strict {
					wantStatus = "fail"
				}
				if check.Status != wantStatus || !strings.Contains(check.Message, "message_actions[0].unknown") {
					t.Fatalf("unexpected unknown action field check: %+v", check)
				}
			}
			if foundUnknown != tc.unknown {
				t.Fatalf("unknown action fields reported=%v, want %v: %+v", foundUnknown, tc.unknown, result)
			}
		}
	}
}

func TestLocalPluginMessageActionsAPI(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	manifestActions := `[{"id":"inspect","title":"Inspect","scope":"topic","path":"/api/inspect"}]`
	for _, tc := range []struct {
		id, webURL, status string
		unsafe             bool
	}{
		{"static-actions", "http://127.0.0.1:9201", `{"state":"running"}`, false},
		{"dynamic-actions", "http://localhost:9202", `{"state":"running","message_actions":[{"id":"detail","title":"Details","scope":"message","path":"/api/detail","future_option":true}]}`, false},
		{"clear-actions", "http://[::1]:9203", `{"state":"running","message_actions":[]}`, false},
		{"invalid-actions", "http://127.0.0.1:9204", `{"state":"running","message_actions":{"invalid":true}}`, false},
		{"external-actions", "https://outside.example", `{"state":"running"}`, false},
		{"missing-web", "", `{"state":"running"}`, false},
		{"stopped-actions", "http://127.0.0.1:9205", `{"state":"stopped"}`, false},
		{"error-actions", "http://127.0.0.1:9206", `{"state":"error"}`, false},
		{"unsafe-actions", "http://127.0.0.1:9207", `{"state":"running"}`, true},
		{"dynamic-web", "", `{"state":"running","web_url":"http://127.0.0.1:9208"}`, false},
	} {
		dir := filepath.Join(calicoDir, "plugins", tc.id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"id":%q,"name":"Action Demo","description":"A sample plugin.","kind":"service","version":"1.0.0","web_url":%q,"message_actions":%s,"status_cmd":["${PLUGIN_DIR}/ctl.sh"]}`, tc.id, tc.webURL, manifestActions)
		path := filepath.Join(dir, "plugin.json")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if tc.unsafe {
			if err := os.Chmod(path, 0o666); err != nil {
				t.Fatal(err)
			}
		}
		writeTestExecutable(t, filepath.Join(dir, "ctl.sh"), "#!/bin/sh\nprintf '%s\\n' '"+tc.status+"'\n")
	}
	rec := doPluginReq(t, s.Routes(), "GET", "/api/super/plugins?refresh=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list returned %d: %s", rec.Code, rec.Body.String())
	}
	var response LocalPluginsListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	byID := map[string]LocalPluginView{}
	for _, view := range response.Plugins {
		byID[view.ID] = view
	}
	for _, id := range []string{"static-actions", "dynamic-actions", "dynamic-web"} {
		view, ok := byID[id]
		if !ok || len(view.MessageActions) != 1 || view.WebProxyURL != "/plugins/"+id+"/" {
			t.Fatalf("expected safe actions for %s: %+v", id, view)
		}
	}
	if byID["dynamic-actions"].MessageActions[0].ID != "detail" {
		t.Error("dynamic action did not replace manifest")
	}
	if byID["invalid-actions"].State != "connected" {
		t.Error("malformed actions corrupted status state")
	}
	for _, id := range []string{"clear-actions", "invalid-actions", "external-actions", "missing-web", "stopped-actions", "error-actions", "unsafe-actions"} {
		view, ok := byID[id]
		if !ok || len(view.MessageActions) != 0 {
			t.Errorf("unexpected actions for %s: %+v", id, view)
		}
		raw, err := json.Marshal(view)
		if err != nil || strings.Contains(string(raw), `"message_actions"`) {
			t.Errorf("suppressed actions leaked into JSON for %s: %s (%v)", id, raw, err)
		}
	}
}

func TestLocalPluginMessageActionsRuntimeGatesAndClone(t *testing.T) {
	t.Parallel()
	m := &LocalPluginManager{}
	action := samplePluginMessageAction()
	action.Summary = true
	it := &discoveredLocalPlugin{id: "action-demo", manifest: LocalPluginManifest{WebURL: "http://127.0.0.1:9201", MessageActions: []LocalPluginMessageAction{action}}}
	probe := cachedPluginProbe{state: "connected", enabled: true}
	proxy := "/plugins/action-demo/"
	got := m.effectiveMessageActions(it, probe, proxy)
	if len(got) != 1 {
		t.Fatal("valid actions suppressed")
	}
	got[0].Title = "Changed"
	got[0].Summary = false
	if it.manifest.MessageActions[0].Title != "Inspect" || !it.manifest.MessageActions[0].Summary {
		t.Fatal("view mutation changed cached manifest")
	}
	for _, state := range []string{"", "connecting", "disabled", "unconfigured", "error"} {
		probe.state = state
		if len(m.effectiveMessageActions(it, probe, proxy)) != 0 {
			t.Errorf("actions exposed in state %q", state)
		}
	}
	probe.state = "connected"
	probe.enabled = false
	if len(m.effectiveMessageActions(it, probe, proxy)) != 0 {
		t.Fatal("disabled probe exposed actions")
	}
	probe.enabled = true
	it.meta.Disabled = true
	if len(m.effectiveMessageActions(it, probe, proxy)) != 0 {
		t.Fatal("disabled metadata exposed actions")
	}
	it.meta.Disabled = false
	if len(m.effectiveMessageActions(it, probe, "")) != 0 {
		t.Fatal("missing validated proxy exposed actions")
	}
	if len(m.effectiveMessageActions(nil, probe, proxy)) != 0 {
		t.Fatal("nil plugin exposed actions")
	}
}

func TestLocalPluginMessageActionsManifestDiff(t *testing.T) {
	t.Parallel()
	m := &LocalPluginManager{}
	base := LocalPluginManifest{MessageActions: []LocalPluginMessageAction{samplePluginMessageAction()}}
	for _, field := range []string{"id", "title", "title_zh", "icon", "scope", "path", "summary"} {
		t.Run(field, func(t *testing.T) {
			changed := base
			changed.MessageActions = slices.Clone(base.MessageActions)
			action := &changed.MessageActions[0]
			switch field {
			case "id":
				action.ID = "details"
			case "title":
				action.Title = "Details"
			case "title_zh":
				action.TitleZH = "Updated label"
			case "icon":
				action.Icon = "cpu"
			case "scope":
				action.Scope = "message"
			case "path":
				action.Path = "/api/details"
			case "summary":
				action.Summary = true
			}
			diff := m.computePluginManifestDiff(&base, &changed)
			if !diff.HasChanges || !diff.RequiresConfirmation {
				t.Fatalf("changing action %s must require confirmation: %+v", field, diff)
			}
			if field != "id" {
				if len(diff.Changes) != 1 || diff.Changes[0].Category != "message_action_changed" || diff.Changes[0].Field != "message_actions[inspect]" || diff.Changes[0].Severity != "medium" {
					t.Fatalf("unexpected action change: %+v", diff)
				}
				var before, after LocalPluginMessageAction
				if err := json.Unmarshal([]byte(diff.Changes[0].Before[0]), &before); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal([]byte(diff.Changes[0].After[0]), &after); err != nil {
					t.Fatal(err)
				}
				if before != base.MessageActions[0] || after != *action {
					t.Fatalf("action diff lost declaration details: %+v", diff.Changes[0])
				}
				if field == "scope" || field == "path" {
					want := fmt.Sprintf("%s %s -> %s %s", before.Scope, before.Path, after.Scope, after.Path)
					if !strings.Contains(diff.Changes[0].Summary, want) {
						t.Fatalf("action target change missing from summary: %s", diff.Changes[0].Summary)
					}
				}
			}
		})
	}

	empty := LocalPluginManifest{}
	added := m.computePluginManifestDiff(&empty, &base)
	if !added.HasChanges || !added.RequiresConfirmation || len(added.Changes) != 1 || added.Changes[0].Category != "message_action_added" {
		t.Fatalf("action addition must require confirmation: %+v", added)
	}
	removed := m.computePluginManifestDiff(&base, &empty)
	if !removed.HasChanges || removed.RequiresConfirmation || len(removed.Changes) != 1 || removed.Changes[0].Category != "message_action_removed" || removed.Changes[0].Severity != "info" {
		t.Fatalf("action removal must be informational: %+v", removed)
	}
	second := samplePluginMessageAction()
	second.ID = "details"
	ordered := LocalPluginManifest{MessageActions: []LocalPluginMessageAction{base.MessageActions[0], second}}
	reordered := LocalPluginManifest{MessageActions: []LocalPluginMessageAction{second, base.MessageActions[0]}}
	for _, candidate := range []*LocalPluginManifest{&ordered, &reordered} {
		diff := m.computePluginManifestDiff(&ordered, candidate)
		if diff.HasChanges || diff.RequiresConfirmation || len(diff.Changes) != 0 {
			t.Fatalf("unchanged or reordered declarations must not require confirmation: %+v", diff)
		}
	}
}

func TestLocalPluginMessageActionsUpdatePreviewAndConfirmation(t *testing.T) {
	t.Parallel()
	action := samplePluginMessageAction()
	changed := action
	changed.Path = "/api/details"
	for _, tc := range []struct {
		name       string
		installed  []LocalPluginMessageAction
		actions    []LocalPluginMessageAction
		confirm    bool
		applyBatch bool
	}{
		{"added", nil, []LocalPluginMessageAction{action}, true, false},
		{"changed", []LocalPluginMessageAction{action}, []LocalPluginMessageAction{changed}, true, true},
		{"removed", []LocalPluginMessageAction{action}, nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, calicoDir := newTestPluginServer(t)
			m := s.sup.plugins
			srcDir := t.TempDir()
			manifest := LocalPluginManifest{
				ID: "action-demo", Name: "Action Demo", Description: "Action update fixture.",
				Kind: "service", Version: "1.0.0", WebURL: "http://127.0.0.1:9201",
			}
			writeManifest := func() {
				t.Helper()
				raw, err := json.Marshal(manifest)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(srcDir, "plugin.json"), raw, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			manifest.MessageActions = tc.installed
			writeManifest()
			preview, err := m.PreviewInstall(context.Background(), srcDir, "")
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := m.ConfirmInstall(context.Background(), LocalPluginInstallRequest{PreviewToken: preview.PreviewToken}); err != nil {
				t.Fatal(err)
			}
			installedActions := func() []LocalPluginMessageAction {
				t.Helper()
				mf, _, err := loadLocalPluginManifestFile(filepath.Join(calicoDir, "plugins", manifest.ID, "plugin.json"), manifest.ID)
				if err != nil {
					t.Fatal(err)
				}
				return mf.MessageActions
			}

			manifest.MessageActions = tc.actions
			writeManifest()
			// Keep the version fixed: action declarations alone must surface an update.
			singleRec := doPluginReq(t, s.Routes(), "POST", "/api/super/plugins/action-demo/update", map[string]any{})
			if singleRec.Code != http.StatusOK {
				t.Fatalf("single preview returned %d: %s", singleRec.Code, singleRec.Body.String())
			}
			var single LocalPluginUpdateResponse
			if err := json.Unmarshal(singleRec.Body.Bytes(), &single); err != nil {
				t.Fatal(err)
			}
			if !single.HasUpdate || single.PreviewToken == "" || single.Diff == nil || !single.Diff.HasChanges || single.Diff.RequiresConfirmation != tc.confirm || single.Manifest == nil || single.Manifest.Diff == nil || single.Manifest.Diff.RequiresConfirmation != tc.confirm {
				t.Fatalf("single update preview lost action confirmation: %+v", single)
			}
			batchRec := doPluginReq(t, s.Routes(), "POST", "/api/super/plugins/update", map[string]any{})
			if batchRec.Code != http.StatusOK {
				t.Fatalf("batch preview returned %d: %s", batchRec.Code, batchRec.Body.String())
			}
			var batch LocalPluginBatchUpdateResponse
			if err := json.Unmarshal(batchRec.Body.Bytes(), &batch); err != nil {
				t.Fatal(err)
			}
			if !batch.DryRun || batch.PreviewToken == "" || batch.RequiresConfirmation != tc.confirm || len(batch.Items) != 1 || !batch.Items[0].HasUpdate || batch.Items[0].Diff == nil || batch.Items[0].Diff.RequiresConfirmation != tc.confirm {
				t.Fatalf("batch update preview lost action confirmation: %+v", batch)
			}
			if got := installedActions(); !slices.Equal(got, tc.installed) {
				t.Fatalf("preview applied actions before confirmation: %+v", got)
			}
			endpoint, token := "/api/super/plugins/action-demo/update", single.PreviewToken
			if tc.applyBatch {
				endpoint, token = "/api/super/plugins/update", batch.PreviewToken
			}
			applied := doPluginReq(t, s.Routes(), "POST", endpoint, map[string]any{"preview_token": token})
			if applied.Code != http.StatusOK {
				t.Fatalf("confirmed update returned %d: %s", applied.Code, applied.Body.String())
			}
			if got := installedActions(); !slices.Equal(got, tc.actions) {
				t.Fatalf("confirmed update actions=%+v, want %+v: %s", got, tc.actions, applied.Body.String())
			}
		})
	}
}

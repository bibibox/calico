package calico

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLocalPluginBridgeInheritsTopLevelIcon(t *testing.T) {
	dir := t.TempDir()
	calicoDir := filepath.Join(dir, ".calico")
	pluginsDir := filepath.Join(calicoDir, "plugins")
	mgr := newLocalPluginManager(calicoDir, dir, nil, nil, nil)

	writeBridge := func(id, manifestJSON string, extraFiles map[string]string) *AgentPluginSpec {
		t.Helper()
		pDir := filepath.Join(pluginsDir, id)
		if err := os.MkdirAll(pDir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", id, err)
		}
		mfPath := filepath.Join(pDir, "plugin.json")
		if err := os.WriteFile(mfPath, []byte(manifestJSON), 0o600); err != nil {
			t.Fatalf("write manifest %s: %v", id, err)
		}
		for name, body := range extraFiles {
			if err := os.WriteFile(filepath.Join(pDir, name), []byte(body), 0o600); err != nil {
				t.Fatalf("write %s/%s: %v", id, name, err)
			}
		}
		mf, permErr, err := loadLocalPluginManifestFile(mfPath, id)
		if err != nil || permErr != "" {
			t.Fatalf("load manifest %s: permErr=%q err=%v", id, permErr, err)
		}
		spec, err := mgr.loadAgentSpec(&discoveredLocalPlugin{
			id:           id,
			dir:          pDir,
			resolvedDir:  pDir,
			manifestPath: mfPath,
			manifest:     mf,
		})
		if err != nil {
			t.Fatalf("loadAgentSpec %s: %v", id, err)
		}
		return spec
	}

	// 1. Inline agent inherits top-level manifest icon.
	inline := writeBridge("demo-term", `{
		"schema_version": 2,
		"id": "demo-term",
		"name": "Demo Terminal",
		"version": "1.0.0",
		"description": "Bridge plugin with top-level icon.",
		"kind": "bridge",
		"icon": "terminal",
		"agent": {
			"id": "demo-term",
			"label": "Demo Terminal",
			"command": "echo"
		}
	}`, nil)
	if inline.Icon != "terminal" {
		t.Fatalf("inline spec.Icon = %q, want %q", inline.Icon, "terminal")
	}

	// 2. Explicit agent.icon takes precedence over top-level manifest icon.
	explicit := writeBridge("demo-override", `{
		"schema_version": 2,
		"id": "demo-override",
		"name": "Demo Override",
		"version": "1.0.0",
		"description": "Bridge plugin with explicit agent icon.",
		"kind": "bridge",
		"icon": "terminal",
		"agent": {
			"id": "demo-override",
			"label": "Demo Override",
			"icon": "code",
			"command": "echo"
		}
	}`, nil)
	if explicit.Icon != "code" {
		t.Fatalf("explicit spec.Icon = %q, want %q", explicit.Icon, "code")
	}

	// 3. agent_file inherits top-level manifest icon when omitted in sub-spec.
	subSpec := writeBridge("demo-file", `{
		"schema_version": 2,
		"id": "demo-file",
		"name": "Demo File",
		"version": "1.0.0",
		"description": "Bridge plugin using agent_file.",
		"kind": "bridge",
		"icon": "terminal",
		"agent_file": "agent.json"
	}`, map[string]string{
		"agent.json": `{
			"id": "demo-file",
			"label": "Demo File",
			"command": "echo"
		}`,
	})
	if subSpec.Icon != "terminal" {
		t.Fatalf("agent_file spec.Icon = %q, want %q", subSpec.Icon, "terminal")
	}

	// 4. Undeclared top-level icon falls back to bridge default icon ("cpu"), never breaks existing plugins.
	defaulted := writeBridge("demo-default", `{
		"schema_version": 2,
		"id": "demo-default",
		"name": "Demo Default",
		"version": "1.0.0",
		"description": "Bridge plugin without icon.",
		"kind": "bridge",
		"agent": {
			"id": "demo-default",
			"label": "Demo Default",
			"command": "echo"
		}
	}`, nil)
	if defaulted.Icon != "cpu" {
		t.Fatalf("defaulted spec.Icon = %q, want %q", defaulted.Icon, "cpu")
	}

	// 5. Explicit built-in brand icons at top level are preserved (not reset to "cpu").
	for _, tc := range []struct {
		id   string
		icon string
	}{
		{"claude-custom", "claude"},
		{"codex-custom", "codex"},
		{"openai-custom", "openai"},
		{"agy-custom", "antigravity"},
		{"cursor-custom", "cursor-agent"},
		{"omp-custom", "oh-my-pi"},
	} {
		spec := writeBridge(tc.id, `{
			"schema_version": 2,
			"id": "`+tc.id+`",
			"name": "`+tc.id+`",
			"version": "1.0.0",
			"description": "Bridge plugin declaring a brand icon.",
			"kind": "bridge",
			"icon": "`+tc.icon+`",
			"agent": {
				"id": "`+tc.id+`",
				"label": "`+tc.id+`",
				"command": "echo"
			}
		}`, nil)
		if spec.Icon != tc.icon {
			t.Fatalf("%s spec.Icon = %q, want %q", tc.id, spec.Icon, tc.icon)
		}
	}

	// 6. Unknown top-level icon still falls back to bridge default icon ("cpu").
	unknown := writeBridge("demo-unknown-icon", `{
		"schema_version": 2,
		"id": "demo-unknown-icon",
		"name": "Demo Unknown Icon",
		"version": "1.0.0",
		"description": "Bridge plugin with unknown icon token.",
		"kind": "bridge",
		"icon": "not-a-real-icon",
		"agent": {
			"id": "demo-unknown-icon",
			"label": "Demo Unknown Icon",
			"command": "echo"
		}
	}`, nil)
	if unknown.Icon != "cpu" {
		t.Fatalf("unknown icon spec.Icon = %q, want %q", unknown.Icon, "cpu")
	}

	// 7. LocalPluginView exposes agent sub-spec icon override and detect_as for bridge plugins.
	viewDir := filepath.Join(pluginsDir, "alt-bridge")
	if err := os.MkdirAll(viewDir, 0o700); err != nil {
		t.Fatalf("mkdir alt-bridge: %v", err)
	}
	viewMF := `{
		"schema_version": 2,
		"id": "alt-bridge",
		"name": "Alt Bridge",
		"version": "1.0.0",
		"description": "Bridge plugin with sub-spec detect_as and icon.",
		"kind": "bridge",
		"icon": "terminal",
		"agent": {
			"id": "alt-bridge",
			"label": "Alt Bridge",
			"icon": "codex",
			"detect_as": "codex",
			"command": "echo"
		}
	}`
	mfPath := filepath.Join(viewDir, "plugin.json")
	if err := os.WriteFile(mfPath, []byte(viewMF), 0o600); err != nil {
		t.Fatalf("write alt-bridge manifest: %v", err)
	}
	mf, permErr, err := loadLocalPluginManifestFile(mfPath, "alt-bridge")
	if err != nil || permErr != "" {
		t.Fatalf("load alt-bridge manifest: permErr=%q err=%v", permErr, err)
	}
	view := mgr.buildView(&discoveredLocalPlugin{
		id:           "alt-bridge",
		dir:          viewDir,
		resolvedDir:  viewDir,
		manifestPath: mfPath,
		manifest:     mf,
	}, cachedPluginProbe{state: "connected"})
	if view.Icon != "codex" {
		t.Fatalf("view.Icon = %q, want %q", view.Icon, "codex")
	}
	if view.DetectAs != "codex" {
		t.Fatalf("view.DetectAs = %q, want %q", view.DetectAs, "codex")
	}
}

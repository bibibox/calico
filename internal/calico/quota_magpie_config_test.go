package calico

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newMagpieConfigManager returns a quota manager whose Claude Code gateway is a
// loopback Magpie with a token, plus an empty Codex home; magpieJSON (when not
// empty) is written to CALICO_DIR/magpie.json.
func newMagpieConfigManager(t *testing.T, magpieJSON string) *quotaManager {
	t.Helper()
	home := t.TempDir()
	qm := newQuotaManager(home, t.TempDir())
	qm.claudeConfigDir, qm.codexHome = filepath.Join(home, ".claude"), filepath.Join(home, ".codex")
	if err := os.MkdirAll(qm.claudeConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeMagpieFile(t, filepath.Join(qm.claudeConfigDir, "settings.json"),
		`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:3425","ANTHROPIC_AUTH_TOKEN":"claude-tok"}}`)
	if magpieJSON != "" {
		writeMagpieFile(t, filepath.Join(qm.calicoDir, magpieConfigFile), magpieJSON)
	}
	return qm
}

func writeMagpieFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func magpieKeys(srcs []magpieSource) map[string]string {
	keys := map[string]string{}
	for _, s := range srcs {
		keys[s.name] = s.key
	}
	return keys
}

// An explicit key_env that resolves to nothing must skip the source instead of
// reading anonymously; a source that names no key stays anonymous.
func TestMagpieSourcesKeyEnvUnsetSkipsSource(t *testing.T) {
	t.Setenv("CALICO_TEST_MAGPIE_EMPTY", "   ")
	t.Setenv("CALICO_TEST_MAGPIE_KEY", " real-key ")
	qm := newMagpieConfigManager(t, `{"discover":false,"sources":[
		{"name":"Unset","url":"https://a.example","key_env":"CALICO_TEST_MAGPIE_UNSET"},
		{"name":"Empty","url":"https://b.example","key_env":"CALICO_TEST_MAGPIE_EMPTY"},
		{"name":"Blank","url":"https://c.example","key_env":"  "},
		{"name":"Keyed","url":"https://d.example","key_env":"CALICO_TEST_MAGPIE_KEY"},
		{"name":"Anon","url":"https://e.example"}]}`)

	got := magpieKeys(qm.magpieSources())
	want := map[string]string{"Keyed": "real-key", "Anon": ""}
	if len(got) != len(want) {
		t.Fatalf("sources = %v, want %v", got, want)
	}
	for name, key := range want {
		if k, ok := got[name]; !ok || k != key {
			t.Fatalf("source %q key = %q (present %v), want %q", name, k, ok, key)
		}
	}
}

// A broken magpie.json fails closed: neither partial sources nor discovery.
// (Explicit gateway merging is covered by TestMagpieSourcesDiscoveryAndExplicit.)
func TestMagpieSourcesBrokenConfigFailsClosed(t *testing.T) {
	bad := `{"sources":[{"name":"Half","url":"https://a.example"}],"discover":`
	if got := newMagpieConfigManager(t, bad).magpieSources(); got != nil {
		t.Fatalf("malformed config: sources = %v, want none", magpieKeys(got))
	}

	qm := newMagpieConfigManager(t, "")
	if err := os.Mkdir(filepath.Join(qm.calicoDir, magpieConfigFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := qm.magpieSources(); got != nil {
		t.Fatalf("unreadable config: sources = %v, want none", magpieKeys(got))
	}

	// A missing file is the normal case and still discovers the gateway.
	if got := newMagpieConfigManager(t, "").magpieSources(); len(got) != 1 || got[0].key != "claude-tok" {
		t.Fatalf("no config: sources = %v, want the Claude gateway", magpieKeys(got))
	}
}

// Aliases rename discovered sources by normalized address only: explicit names
// win, unknown addresses add nothing, ids stay put. Same-named sources carry
// origin + loopback port on every path, never the address or credential.
func TestMagpieSourcesAliasesAndOriginMetadata(t *testing.T) {
	qm := newMagpieConfigManager(t, "")
	if err := os.MkdirAll(qm.codexHome, 0o755); err != nil {
		t.Fatal(err)
	}
	writeMagpieFile(t, filepath.Join(qm.codexHome, "config.toml"), `model_provider = "magpie"
[model_providers.magpie]
base_url = "http://localhost:3426/v1"
experimental_bearer_token = "codex-tok"
`)
	auto := qm.magpieSources()
	if len(auto) != 2 || auto[0].name != "Magpie · Claude Code" || auto[1].name != "Magpie · Codex" || auto[0].origin != "claude" || auto[1].origin != "codex" {
		t.Fatalf("discovered = %+v", auto)
	}

	cfg := filepath.Join(qm.calicoDir, magpieConfigFile)
	for body, want := range map[string][2]string{
		`{"aliases":{"http://127.0.0.1:3425/v1/":"VPS","http://LOCALHOST:3426":" Laptop ","http://127.0.0.1:9999":"Ghost"}}`: {"VPS", "Laptop"},
		`{"aliases":{"http://127.0.0.1:3425":"VPS"}}`:                               {"VPS", "Magpie"},
		`{"aliases":{"http://127.0.0.1:3425":"VPS","http://localhost:3426":"VPS"}}`: {"VPS · Claude Code", "VPS · Codex"},
	} {
		writeMagpieFile(t, cfg, body)
		got := qm.magpieSources()
		if len(got) != 2 || got[0].name != want[0] || got[1].name != want[1] || got[0].id != auto[0].id || got[1].id != auto[1].id {
			t.Fatalf("%s: got %+v, want %v with unchanged ids", body, got, want)
		}
	}
	writeMagpieFile(t, cfg, `{"sources":[{"name":"Devbox","url":"http://127.0.0.1:3425"}],"aliases":{"http://127.0.0.1:3425":"VPS"}}`)
	if got := qm.magpieSources(); len(got) != 2 || got[0].name != "Devbox" || got[1].name != "Magpie" {
		t.Fatalf("explicit name must beat the alias: %+v", got)
	}

	src, now := auto[1], time.Now()
	fresh, _ := reconcileMagpie(MagpieQuota{}, false, magpieRead{src: src, ok: true, quota: MagpieQuota{Accounts: []AgentQuota{}}}, now)
	prev := MagpieQuota{SourceID: src.id, Accounts: []AgentQuota{{Kind: "codex"}}}
	kept, _ := reconcileMagpie(prev, true, magpieRead{src: src, ok: true, quota: MagpieQuota{Error: string(errMagpieUnreachable)}}, now)
	qm.magpies = nil
	for name, q := range map[string]MagpieQuota{"fresh": fresh, "kept": kept, "placeholder": qm.magpieOneLocked(src, now)} {
		b, _ := json.Marshal(q)
		if q.Origin != "codex" || q.Port != "3426" || strings.Contains(string(b), "localhost") || strings.Contains(string(b), "codex-tok") {
			t.Fatalf("%s: %s", name, b)
		}
	}
}

// Codex providers whose env_key has no value are skipped, not read anonymously.
func TestDiscoverCodexMagpieEnvKeyUnset(t *testing.T) {
	home := t.TempDir()
	writeMagpieFile(t, filepath.Join(home, "config.toml"), `model_provider = "magpie"
[model_providers.magpie]
base_url = "http://127.0.0.1:3426/v1"
env_key = "CALICO_TEST_MAGPIE_UNSET"
`)
	if s, ok := discoverCodexMagpie(home); ok {
		t.Fatalf("env_key unset: got source %+v (key %q), want skip", s, s.key)
	}
	t.Setenv("CALICO_TEST_MAGPIE_UNSET", "codex-key")
	s, ok := discoverCodexMagpie(home)
	if !ok || s.key != "codex-key" || s.baseURL != "http://127.0.0.1:3426" || !s.loopback {
		t.Fatalf("env_key set: source = %+v (key %q, ok %v)", s, s.key, ok)
	}
}

func TestNormalizeMagpieBaseURLTrailingDot(t *testing.T) {
	for _, raw := range []string{"https://api.anthropic.com./v1", "https://API.Anthropic.com.", "https://chatgpt.com./x"} {
		if base, _, ok := normalizeMagpieBaseURL(raw); ok {
			t.Fatalf("%s: accepted as Magpie (%q)", raw, base)
		}
	}
	base, loopback, ok := normalizeMagpieBaseURL("http://localhost./v1")
	if !ok || !loopback {
		t.Fatalf("localhost.: base %q loopback %v ok %v", base, loopback, ok)
	}
}

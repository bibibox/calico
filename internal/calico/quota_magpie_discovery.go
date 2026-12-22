package calico

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Magpie source discovery reads local configuration only and never touches the
// network. Explicit sources come from CALICO_DIR/magpie.json:
//
//	{"discover":true,"sources":[{"name":"Devbox","url":"http://127.0.0.1:13425","key_env":"OPTIONAL_VAR"}]}
//
// Unless "discover" is false, the gateways that Claude Code
// (settings.json env ANTHROPIC_BASE_URL) and Codex (config.toml current
// model_provider base_url) already talk to are added as well, but only when they
// point at loopback. Optional "aliases" ({"http://127.0.0.1:3425":"VPS"}) only
// rename such discovered sources; they never add one. Credentials stay in memory
// and are only ever sent to the exact base URL they were configured for.

const magpieConfigFile = "magpie.json"

// magpieSource is one Magpie endpoint plus the credential used to read it.
type magpieSource struct {
	id            string
	name          string
	claudeGateway bool // local Claude Code is routed through this Magpie

	baseURL  string // scheme://host[:port][/prefix] without trailing /v1
	key      string // secret; never serialized or logged
	explicit bool   // configured in magpie.json, read without probing
	origin   string // "claude" | "codex" for discovered sources
	loopback bool
}

// String keeps credentials out of any accidental %v / %+v / %#v formatting.
func (s magpieSource) String() string   { return "magpieSource(" + s.id + ")" }
func (s magpieSource) GoString() string { return s.String() }

// port is a loopback source's explicit port: with origin, it tells same-named
// local sources apart without exposing the address.
func (s magpieSource) port() string {
	if !s.loopback {
		return ""
	}
	u, err := url.Parse(s.baseURL)
	if err != nil {
		return ""
	}
	return u.Port()
}

type magpieFileConfig struct {
	Discover *bool `json:"discover"`
	Sources  []struct {
		Name   string `json:"name"`
		URL    string `json:"url"`
		KeyEnv string `json:"key_env"`
	} `json:"sources"`
	Aliases map[string]string `json:"aliases"`
}

// magpieSources lists the Magpie sources of this machine: explicit sources
// first, then trusted loopback gateways discovered from Claude Code and Codex.
// Sources with the same base URL and credential are merged (explicit name wins).
// An unreadable or malformed magpie.json fails closed: no source at all, rather
// than half a config or a silent fallback to discovery.
func (qm *quotaManager) magpieSources() []magpieSource {
	var cfg magpieFileConfig
	if qm.calicoDir != "" {
		b, err := os.ReadFile(filepath.Join(qm.calicoDir, magpieConfigFile))
		switch {
		case err == nil:
			if json.Unmarshal(b, &cfg) != nil {
				return nil
			}
		case !errors.Is(err, fs.ErrNotExist):
			return nil
		}
	}
	var auto []magpieSource
	if cfg.Discover == nil || *cfg.Discover {
		if s, ok := discoverClaudeMagpie(qm.claudeConfigDir); ok {
			auto = append(auto, s)
		}
		if s, ok := discoverCodexMagpie(qm.codexHome); ok {
			auto = append(auto, s)
		}
	}

	var out []magpieSource
	for _, e := range cfg.Sources {
		base, loopback, ok := normalizeMagpieBaseURL(e.URL)
		if !ok || (!loopback && !strings.HasPrefix(base, "https://")) {
			continue
		}
		name := strings.TrimSpace(e.Name)
		keyEnv := strings.TrimSpace(e.KeyEnv)
		s := magpieSource{name: orStr(name, "Magpie"), baseURL: base, explicit: true, loopback: loopback}
		if e.KeyEnv != "" {
			// key_env was configured: if it resolves to nothing, skip the source.
			// Reading anonymously instead could expose a wider account list.
			if s.key = strings.TrimSpace(os.Getenv(keyEnv)); s.key == "" {
				continue
			}
		}
		for _, a := range auto {
			if a.baseURL != base {
				continue
			}
			s.claudeGateway = s.claudeGateway || a.claudeGateway
			// Without key_env, reuse the credential the agent already sends to
			// this exact address so naming a discovered gateway needs no secret.
			if s.key == "" {
				s.key = a.key
			}
		}
		s.id = magpieSourceID(orStr(magpieSlug(name), "magpie"), "cfg\x00"+name+"\x00"+base+"\x00"+keyEnv)
		if !mergeMagpieSource(out, s) {
			out = append(out, s)
		}
	}
	var discovered []magpieSource
	for _, a := range auto {
		if a.loopback && !mergeMagpieSource(out, a) && !mergeMagpieSource(discovered, a) {
			a.id = magpieSourceID(a.origin, a.origin+"\x00"+a.baseURL)
			discovered = append(discovered, a)
		}
	}
	// Discovered sources keep the default name unless aliased by address; ones
	// still sharing a name get their origin as before ("Magpie · Codex").
	// Renaming never changes a source's id.
	aliases := map[string]string{}
	for _, raw := range slices.Sorted(maps.Keys(cfg.Aliases)) {
		base, _, ok := normalizeMagpieBaseURL(raw)
		if name := strings.TrimSpace(cfg.Aliases[raw]); ok && name != "" {
			aliases[base] = name
		}
	}
	names := map[string]int{}
	for i := range discovered {
		discovered[i].name = orStr(aliases[discovered[i].baseURL], "Magpie")
		names[discovered[i].name]++
	}
	for i := range discovered {
		if names[discovered[i].name] > 1 {
			discovered[i].name += " · " + map[string]string{"claude": "Claude Code", "codex": "Codex"}[discovered[i].origin]
		}
	}
	return append(out, discovered...)
}

// mergeMagpieSource folds s into an entry with the same address and credential.
func mergeMagpieSource(list []magpieSource, s magpieSource) bool {
	for i := range list {
		if list[i].baseURL == s.baseURL && list[i].key == s.key {
			list[i].claudeGateway = list[i].claudeGateway || s.claudeGateway
			return true
		}
	}
	return false
}

// normalizeMagpieBaseURL accepts http(s) URLs without credentials, query or
// fragment, strips a trailing "/v1", and reports whether the host is loopback.
// Official Anthropic / OpenAI endpoints are never treated as Magpie.
func normalizeMagpieBaseURL(raw string) (base string, loopback, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" || u.Hostname() == "" {
		return "", false, false
	}
	// A trailing DNS root dot ("api.anthropic.com.") names the same host.
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	for _, official := range []string{"anthropic.com", "claude.ai", "openai.com", "chatgpt.com"} {
		if host == official || strings.HasSuffix(host, "."+official) {
			return "", false, false
		}
	}
	p := strings.TrimRight(u.EscapedPath(), "/")
	p = strings.TrimRight(strings.TrimSuffix(p, "/v1"), "/")
	return u.Scheme + "://" + strings.ToLower(u.Host) + p, isLoopbackHostname(host), true
}

func magpieSourceID(prefix, seed string) string {
	sum := sha256.Sum256([]byte("calico/magpie/source\x00" + seed))
	return prefix + "-" + hex.EncodeToString(sum[:5])
}

func magpieSlug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if b.Len() > 0 && !dash {
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 24 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

// discoverClaudeMagpie reads Claude Code settings.json env read-only.
func discoverClaudeMagpie(configDir string) (magpieSource, bool) {
	if configDir == "" {
		return magpieSource{}, false
	}
	b, err := os.ReadFile(filepath.Join(configDir, "settings.json"))
	if err != nil {
		return magpieSource{}, false
	}
	var cfg struct {
		Env map[string]any `json:"env"`
	}
	if json.Unmarshal(b, &cfg) != nil {
		return magpieSource{}, false
	}
	env := func(k string) string {
		v, _ := cfg.Env[k].(string)
		return strings.TrimSpace(v)
	}
	base, loopback, ok := normalizeMagpieBaseURL(env("ANTHROPIC_BASE_URL"))
	if !ok {
		return magpieSource{}, false
	}
	return magpieSource{
		baseURL: base, loopback: loopback, origin: "claude", claudeGateway: true,
		key: orStr(env("ANTHROPIC_AUTH_TOKEN"), env("ANTHROPIC_API_KEY")),
	}, true
}

// discoverCodexMagpie resolves the active Codex model_provider (profile aware)
// from config.toml and returns its base_url with env_key /
// experimental_bearer_token credential.
func discoverCodexMagpie(codexHome string) (magpieSource, bool) {
	if codexHome == "" {
		return magpieSource{}, false
	}
	b, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		return magpieSource{}, false
	}
	var (
		activeProfile, topProvider string
		profileProvider            = map[string]string{}
		providers                  = map[string]map[string]string{}
		section                    []string
		inArrayTable               bool
	)
	for _, rawLine := range strings.Split(string(b), "\n") {
		line := strings.TrimSpace(stripTOMLComment(rawLine))
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "[[") && strings.HasSuffix(line, "]]"):
			section, inArrayTable = nil, true
			continue
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			section, inArrayTable = parseTOMLTablePath(line[1:len(line)-1]), false
			continue
		case inArrayTable:
			continue
		}
		kRaw, vRaw, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		full := append(slices.Clone(section), parseTOMLTablePath(kRaw)...)
		val := unquoteTOMLValue(vRaw)
		switch {
		case len(full) == 1 && full[0] == "profile":
			activeProfile = val
		case len(full) == 1 && full[0] == "model_provider":
			topProvider = val
		case len(full) == 3 && full[0] == "profiles" && full[2] == "model_provider":
			profileProvider[full[1]] = val
		case len(full) == 3 && full[0] == "model_providers":
			if providers[full[1]] == nil {
				providers[full[1]] = map[string]string{}
			}
			providers[full[1]][full[2]] = val
		}
	}
	provider := topProvider
	if p := profileProvider[activeProfile]; activeProfile != "" && p != "" {
		provider = p
	}
	p := providers[provider]
	if provider == "" || p == nil {
		return magpieSource{}, false
	}
	base, loopback, ok := normalizeMagpieBaseURL(p["base_url"])
	if !ok {
		return magpieSource{}, false
	}
	key := p["experimental_bearer_token"]
	if key == "" && p["env_key"] != "" {
		// env_key is configured but unset here: skip the provider instead of
		// falling back to an anonymous read of a possibly wider account list.
		if key = strings.TrimSpace(os.Getenv(p["env_key"])); key == "" {
			return magpieSource{}, false
		}
	}
	return magpieSource{baseURL: base, loopback: loopback, origin: "codex", key: key}, true
}

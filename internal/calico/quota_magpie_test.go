package calico

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type magpieStubRT func(*http.Request) (*http.Response, error)

func (f magpieStubRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func magpieStubResp(code int, body string, hdr ...string) *http.Response {
	h := http.Header{}
	for i := 0; i+1 < len(hdr); i += 2 {
		h.Set(hdr[i], hdr[i+1])
	}
	return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(body))}
}

// magpieSampleCards mirrors Magpie v0.1.6576 /v1/magpie/quotas/cards, including
// a text window ("text" is a bool, "display" carries the rendered string).
const magpieSampleCards = `{"object":"list","data":[{"provider":"claude","kind":"subscription","name":"Claude","user":"someone@example.com","plan":"ultra","readAt":"2026-12-16T06:37:27.35510399Z","via":["12345678abcdefab"],"windows":[{"name":"5 hours","used":25,"resetsAt":"2026-12-16T07:00:00Z"},{"name":"7 days","used":68,"resetsAt":"2026-12-20T12:00:00Z"},{"name":"7 days · Fable","used":17,"resetsAt":"2026-12-20T12:00:00Z"}]},` +
	`{"provider":"codex","kind":"subscription","name":"Codex","user":"other@example.com","plan":"pro","readAt":"2026-12-16T06:30:00Z","asOf":"2026-12-16T05:00:00Z","readError":"token for other@example.com expired","via":["edge","12345678abcdefab"],"windows":[{"name":"5 hours","used":0},{"text":true,"used":0,"display":"$5 left","name":"Extra"},{"name":"7 days","unlimited":true},{"name":"30 days","notReadSince":"2026-12-15T00:00:00Z"}]},` +
	`{"provider":"claude","kind":"apikey","name":"API","via":["12345678abcdefab"]}]}`

// magpieFakeKey has the shape of a Magpie-issued key (sk-magpie-key- + 48 hex).
const magpieFakeKey = "sk-magpie-key-0123456789abcdef0123456789abcdef0123456789abcdef"

func newMagpieTestQM(t *testing.T, rt magpieStubRT) *quotaManager {
	t.Helper()
	qm := newQuotaManager(t.TempDir(), t.TempDir())
	qm.claudeConfigDir = t.TempDir()
	qm.codexHome = t.TempDir()
	qm.magpieTransport = rt
	return qm
}

func TestMagpieSourcesDiscoveryAndExplicit(t *testing.T) {
	qm := newMagpieTestQM(t, nil)
	writeMagpieFile(t, filepath.Join(qm.claudeConfigDir, "settings.json"),
		`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:3425","ANTHROPIC_AUTH_TOKEN":"tok-a"}}`)
	writeMagpieFile(t, filepath.Join(qm.codexHome, "config.toml"), strings.Join([]string{
		`model_provider = "openai"`, `profile = "work"`,
		`[profiles.work]`, `model_provider = "magpie"`,
		`[model_providers.magpie]`, `base_url = "http://127.0.0.1:3425/v1/" # gateway`, `experimental_bearer_token = "tok-a"`,
	}, "\n"))

	// Claude and Codex share address + credential: one merged discovered source.
	got := qm.magpieSources()
	if len(got) != 1 || got[0].name != "Magpie" || !got[0].claudeGateway || got[0].explicit || got[0].key != "tok-a" {
		t.Fatalf("merged discovery = %#v / %+v", got, got)
	}
	if strings.Contains(got[0].id, "tok-a") || got[0].String() != "magpieSource("+got[0].id+")" {
		t.Fatalf("source id/format must not expose the key: %q", got[0].id)
	}
	if again := qm.magpieSources(); again[0].id != got[0].id {
		t.Fatalf("source id not stable: %q vs %q", got[0].id, again[0].id)
	}

	// Explicit entries: naming the discovered gateway adopts its credential;
	// plain http to a non-loopback host and official endpoints are rejected.
	t.Setenv("MAGPIE_TEST_KEY", "tok-remote")
	writeMagpieFile(t, filepath.Join(qm.calicoDir, magpieConfigFile), `{"sources":[
		{"name":"Devbox","url":"http://127.0.0.1:3425/v1"},
		{"name":"Remote","url":"https://magpie.example.net/v1","key_env":"MAGPIE_TEST_KEY"},
		{"name":"Plain","url":"http://10.0.0.5:3425"},
		{"name":"Official","url":"https://api.anthropic.com"}]}`)
	got = qm.magpieSources()
	if len(got) != 2 {
		t.Fatalf("explicit sources = %+v", got)
	}
	if got[0].name != "Devbox" || !got[0].explicit || got[0].key != "tok-a" || !got[0].claudeGateway || got[0].baseURL != "http://127.0.0.1:3425" {
		t.Fatalf("Devbox should absorb the discovered source: %#v", got[0])
	}
	if got[1].name != "Remote" || got[1].key != "tok-remote" || got[1].baseURL != "https://magpie.example.net" || got[1].claudeGateway {
		t.Fatalf("Remote source = %#v", got[1])
	}

	// Discovery off; non-loopback discovered gateways are never auto-connected.
	writeMagpieFile(t, filepath.Join(qm.calicoDir, magpieConfigFile), `{"discover":false}`)
	if got := qm.magpieSources(); len(got) != 0 {
		t.Fatalf("discover=false still returned %+v", got)
	}
	os.Remove(filepath.Join(qm.calicoDir, magpieConfigFile))
	writeMagpieFile(t, filepath.Join(qm.claudeConfigDir, "settings.json"),
		`{"env":{"ANTHROPIC_BASE_URL":"https://gateway.example.net","ANTHROPIC_AUTH_TOKEN":"tok-b"}}`)
	if got := qm.magpieSources(); len(got) != 1 || got[0].origin != "codex" || got[0].claudeGateway {
		t.Fatalf("only the loopback Codex gateway should remain: %+v", got)
	}
}

func TestReadMagpieDecodesCardsWithoutPII(t *testing.T) {
	var paths []string
	qm := newMagpieTestQM(t, func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		// Bearer only: the key is never repeated in a second header.
		if r.Header.Get("Authorization") != "Bearer tok-a" || r.Header.Get("x-api-key") != "" {
			t.Errorf("credential headers on %s: auth=%v x-api-key=%v", r.URL.Path,
				r.Header.Get("Authorization") != "", r.Header.Get("x-api-key") != "")
		}
		switch r.URL.Path {
		case "/v1":
			return magpieStubResp(200, `{"name":"magpie"}`), nil
		case "/v1/magpie/quotas/cards":
			return magpieStubResp(200, magpieSampleCards), nil
		}
		return magpieStubResp(404, ""), nil
	})
	src := magpieSource{id: "claude-x", name: "Magpie", baseURL: "http://127.0.0.1:3425", key: "tok-a", claudeGateway: true, loopback: true}
	q, ok := qm.readMagpie(context.Background(), src, false)
	if !ok || q.Error != "" || !q.ClaudeGateway || q.SourceID != "claude-x" || q.FetchedAt == "" {
		t.Fatalf("readMagpie = %+v ok=%v", q, ok)
	}
	if strings.Join(paths, ",") != "GET /v1,GET /v1/magpie/quotas/cards" {
		t.Fatalf("requests = %v", paths)
	}
	if q.InstanceID != "12345678abcdefab" || q.ViewID != "" {
		t.Fatalf("instance/view = %q/%q (a non-Magpie key must not yield a view id)", q.InstanceID, q.ViewID)
	}
	raw, _ := json.Marshal(q)
	for _, leak := range []string{"example.com", "tok-a", "expired", "$5 left"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("payload leaks %q: %s", leak, raw)
		}
	}
	if len(q.Accounts) != 2 {
		t.Fatalf("accounts = %+v", q.Accounts)
	}

	claude := q.Accounts[0]
	if claude.Kind != "claude" || claude.Name != "Claude · Ultra" || claude.Status != "ok" || claude.Stale ||
		claude.UpdatedAt != "2026-12-16T06:37:27Z" || len(claude.Pools) != 2 {
		t.Fatalf("claude account = %+v", claude)
	}
	base, fable := claude.Pools[0], claude.Pools[1]
	if base.Group != "" || len(base.Windows) != 2 || base.Windows[0].ID != "5h" || base.Windows[0].RemainingPct != 75 ||
		base.Windows[1].ID != "weekly" || base.Windows[1].RemainingPct != 32 || base.Windows[1].DurationMins != 10080 {
		t.Fatalf("base pool = %+v", base)
	}
	if fable.Group != "Fable" || len(fable.Windows) != 1 || fable.Windows[0].RemainingPct != 83 || fable.Windows[0].ResetsAt == nil {
		t.Fatalf("fable pool = %+v", fable)
	}

	// Old values (asOf + readError): stale, 0% used without resetsAt counts as
	// full, while text / unlimited / unread windows never pose as 100%.
	codex := q.Accounts[1]
	if codex.Kind != "codex" || codex.Name != "Codex · Pro" || !codex.Stale || codex.UpdatedAt != "2026-12-16T05:00:00Z" {
		t.Fatalf("codex account = %+v", codex)
	}
	if len(codex.Pools) != 1 || len(codex.Pools[0].Windows) != 1 || codex.Pools[0].Windows[0].RemainingPct != 100 || codex.Pools[0].Windows[0].ResetsAt != nil {
		t.Fatalf("codex pools = %+v", codex.Pools)
	}
	// The text window "Extra" is neither counted as a percentage nor noted.
	for _, want := range []string{"上次数据", "不限量", "暂未读取"} {
		if !strings.Contains(codex.Note, want) {
			t.Fatalf("codex note %q missing %q", codex.Note, want)
		}
	}
	if strings.Contains(codex.Note, "Extra") {
		t.Fatalf("codex note %q mentions the text window", codex.Note)
	}

	// Only a Magpie-issued key yields a view id, salted per instance.
	if v := magpieViewID("12345678abcdefab", magpieFakeKey); v == "" || strings.Contains(v, magpieFakeKey) ||
		v == magpieViewID("12345678abcdefab", magpieFakeKey[:len(magpieFakeKey)-1]+"9") ||
		v == magpieViewID("other", magpieFakeKey) {
		t.Fatalf("view id must be derived per instance and per credential: %q", v)
	}
	for _, weak := range []string{"", "tok-a", "sk-magpie-key-短", strings.ToUpper(magpieFakeKey), magpieFakeKey + "0"} {
		if v := magpieViewID("12345678abcdefab", weak); v != "" {
			t.Fatalf("unverifiable key must not produce a view id: %q", v)
		}
	}
}

// Magpie's envelope must be recognizable: a broken shape is an error (the
// caller keeps its cache), while an empty or null list is a valid empty read.
func TestDecodeMagpieCardsEnvelope(t *testing.T) {
	for _, bad := range []string{
		`{"object":"list","data":{}}`,
		`{"object":"list"}`,
		`{"object":"error","message":"nope"}`,
		`{"object":"list","data":[{"kind":"subscription","windows":[{"name":"5 hours","used":"many"}]}]}`,
		`{"object":"list","data":[{"kind":"subscription","windows":[{"name":"Extra","text":"$5 left"}]}]}`,
		`[]`, ``,
	} {
		if cards, ok := decodeMagpieCards([]byte(bad)); ok {
			t.Fatalf("%s accepted (%d cards)", bad, len(cards))
		}
	}
	for _, good := range []string{`{"object":"list","data":[]}`, `{"object":"list","data":null}`} {
		if cards, ok := decodeMagpieCards([]byte(good)); !ok || len(cards) != 0 {
			t.Fatalf("%s = %+v ok=%v", good, cards, ok)
		}
	}
}

// Identities, keys and paths never reach a kind, name, plan or window label;
// real plan names and Chinese window names survive.
func TestMagpieAccountsSanitizesDisplayText(t *testing.T) {
	used := func(v float64) *float64 { return &v }
	got := magpieAccounts([]magpieCard{
		{Provider: "someone@example.com", Kind: "subscription", Name: "someone@example.com", Plan: magpieFakeKey},
		{Provider: "anthropic", Kind: "Subscription", Name: "Claude", Plan: "max", ReadAt: "2026-12-16T06:00:00Z",
			Windows: []magpieWindow{{Name: "5 小时窗口", Used: used(10)}, {Name: "7 days · Fable", Used: used(20)}}},
		{Provider: "https://gw.example.net/v1", Kind: "subscription", Name: "/Users/someone/.magpie"},
		{Provider: "claude", Kind: "apikey", Name: "API"},
	})
	if len(got) != 3 {
		t.Fatalf("accounts = %+v (non-subscription cards must be skipped)", got)
	}
	if got[0].Kind != "account" || got[0].Name != "账号" {
		t.Fatalf("identity card = %+v", got[0])
	}
	if got[1].Kind != "claude" || got[1].Name != "Claude · Max" || len(got[1].Pools) != 2 ||
		got[1].Pools[0].Windows[0].Label != "5 小时窗口" || got[1].Pools[1].Group != "Fable" {
		t.Fatalf("claude card = %+v pools %+v", got[1], got[1].Pools)
	}
	if got[2].Kind != "account-2" || got[2].Name != "账号 #2" {
		t.Fatalf("url/path card = %+v", got[2])
	}
	raw, _ := json.Marshal(got)
	for _, leak := range []string{"example.com", "example.net", "sk-magpie", "someone", "Users"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("accounts leak %q: %s", leak, raw)
		}
	}
}

func TestReadMagpieConfirmationAndFailures(t *testing.T) {
	auto := magpieSource{id: "claude-x", name: "Magpie", baseURL: "http://127.0.0.1:3425", key: "tok", claudeGateway: true}
	explicit := auto
	explicit.explicit = true

	// An unknown discovered endpoint is only probed; nothing else is requested.
	var paths []string
	qm := newMagpieTestQM(t, func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		return magpieStubResp(200, `{"name":"other-gateway"}`), nil
	})
	if q, ok := qm.readMagpie(context.Background(), auto, true); ok || q.Error != "" || q.ClaudeGateway || len(paths) != 1 {
		t.Fatalf("non-Magpie discovered source: %+v ok=%v paths=%v", q, ok, paths)
	}
	if q, ok := qm.readMagpie(context.Background(), explicit, true); !ok || q.Error != string(errMagpieNotMagpie) || q.ClaudeGateway {
		t.Fatalf("non-Magpie explicit source: %+v ok=%v", q, ok)
	}

	// Network failure: safe hint only; explicit sources still report true.
	qm.magpieTransport = magpieStubRT(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp 127.0.0.1:3425: secret detail")
	})
	if q, ok := qm.readMagpie(context.Background(), auto, false); ok || q.Error != string(errMagpieUnreachable) {
		t.Fatalf("discovered network failure: %+v ok=%v", q, ok)
	}
	if q, ok := qm.readMagpie(context.Background(), explicit, false); !ok || q.Error != string(errMagpieUnreachable) || len(q.Accounts) != 0 {
		t.Fatalf("explicit network failure: %+v ok=%v", q, ok)
	}

	// Explicit read skips the probe; redirects are never followed.
	paths = nil
	qm.magpieTransport = magpieStubRT(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.Method+" "+r.URL.Host+r.URL.Path)
		return magpieStubResp(302, "", "Location", "https://evil.example.net/steal"), nil
	})
	if q, ok := qm.readMagpie(context.Background(), explicit, false); !ok || q.Error != string(errMagpieRedirect) || len(paths) != 1 {
		t.Fatalf("redirect: %+v ok=%v paths=%v", q, ok, paths)
	}

	// A card list of the wrong shape is an error, never an empty reading that
	// would erase the cached accounts.
	qm.magpieTransport = magpieStubRT(func(r *http.Request) (*http.Response, error) {
		return magpieStubResp(200, `{"object":"list","data":{}}`), nil
	})
	if q, ok := qm.readMagpie(context.Background(), explicit, false); !ok || q.Error != string(errMagpieBadData) || len(q.Accounts) != 0 {
		t.Fatalf("broken card envelope: %+v ok=%v", q, ok)
	}

	// Manual refresh: probe, POST without parameters, then cached cards when
	// the POST is throttled.
	paths = nil
	qm.magpieTransport = magpieStubRT(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		switch r.URL.Path {
		case "/v1":
			return magpieStubResp(200, `{"name":"Magpie"}`), nil
		case "/v1/magpie/quotas/refresh":
			return magpieStubResp(429, `{"error":"slow down"}`), nil
		}
		return magpieStubResp(200, magpieSampleCards), nil
	})
	q, ok := qm.readMagpie(context.Background(), auto, true)
	if !ok || len(q.Accounts) != 2 || !strings.HasPrefix(q.Error, string(errMagpieBusy)) || !q.ClaudeGateway {
		t.Fatalf("throttled refresh: %+v ok=%v", q, ok)
	}
	if strings.Join(paths, ",") != "GET /v1,POST /v1/magpie/quotas/refresh,GET /v1/magpie/quotas/cards" {
		t.Fatalf("refresh requests = %v", paths)
	}
}

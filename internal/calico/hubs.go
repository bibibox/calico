package calico

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Other hubs this hub's page also shows. Hubs on networks that can't reach
// each other (a devbox, a cloud computer, a Mac mini at home) can all be
// reached from the browser: the page talks to each one directly with the
// token kept here, so every browser signed in to this hub sees the same set.
type remoteHub struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	URL   string `json:"url"`
	Token string `json:"token"`
}

const maxRegisteredHubs = 64

var hubsMu sync.Mutex

func (s *Server) hubsPath() string { return filepath.Join(s.calicoDataDir(), "hubs.json") }

func loadHubs(path string) []remoteHub {
	var hs []remoteHub
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &hs)
	}
	if hs == nil {
		hs = []remoteHub{}
	}
	return hs
}

func saveHubs(path string, list []remoteHub) error {
	b, _ := json.MarshalIndent(list, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func (s *Server) getHubs(w http.ResponseWriter, r *http.Request) {
	hubsMu.Lock()
	defer hubsMu.Unlock()
	writeJSON(w, 200, map[string]any{"hubs": loadHubs(s.hubsPath())})
}

func validHTTPBaseURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" || u.User != nil {
		return nil, false
	}
	if strings.Contains(u.Hostname(), ":") && !strings.HasPrefix(u.Host, "[") {
		return nil, false
	}
	if strings.HasPrefix(u.Host, "[") {
		if _, _, err := net.SplitHostPort(u.Host); err != nil {
			if !strings.HasSuffix(u.Host, "]") || net.ParseIP(u.Hostname()) == nil {
				return nil, false
			}
		} else if net.ParseIP(u.Hostname()) == nil {
			return nil, false
		}
	}
	return u, true
}

func stripControlChars(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s))
}

func cleanRemoteHubName(raw, fallback string) string {
	name := stripControlChars(raw)
	if rs := []rune(name); len(rs) > 30 {
		name = strings.TrimSpace(string(rs[:30]))
	}
	if name == "" {
		return fallback
	}
	return name
}

func validHubKey(k string) bool {
	return k != "" && len(k) <= 32 && !strings.ContainsAny(k, "!/?#&@ \t\r\n")
}

func normalizedHubURL(u *url.URL) string {
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + strings.TrimRight(u.Path, "/")
}

func (s *Server) setHubs(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Hubs []remoteHub `json:"hubs"`
	}
	if !decode(w, r, &body) {
		return
	}
	seen := map[string]bool{}
	out := []remoteHub{}
	for _, h := range body.Hubs {
		h.Key, h.Name = strings.TrimSpace(h.Key), strings.TrimSpace(h.Name)
		h.URL = strings.TrimRight(strings.TrimSpace(h.URL), "/")
		u, ok := validHTTPBaseURL(h.URL)
		if !validHubKey(h.Key) || seen[h.Key] || !ok || h.Token == "" {
			writeJSON(w, 400, map[string]any{"error": "hub 信息不完整：" + h.Name})
			return
		}
		h.Name = cleanRemoteHubName(h.Name, u.Hostname())
		seen[h.Key] = true
		out = append(out, h)
	}
	hubsMu.Lock()
	defer hubsMu.Unlock()
	if err := saveHubs(s.hubsPath(), out); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"hubs": out})
}

// isSelfHubURL reports whether u leads here. Hubs behind one proxy may share its host, each under its own path: ours as
// a public URL has it, or as the proxy says (X-Forwarded-Prefix).
func (s *Server) isSelfHubURL(r *http.Request, u *url.URL) bool {
	path := strings.Trim(u.Path, "/")
	known := false
	for _, raw := range s.publicURLs {
		if own, ok := parseHTTPBaseURL(raw, true); ok && strings.EqualFold(own.Host, u.Host) {
			if strings.Trim(own.Path, "/") == path {
				return true
			}
			known = true
		}
	}
	prefix, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Prefix"), ",")
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	return strings.EqualFold(r.Host, u.Host) && (prefix != "" || !known) && prefix == path
}

// registerHub atomically upserts a single peer hub entry without exposing any stored token.
func (s *Server) registerHub(w http.ResponseWriter, r *http.Request) {
	var body remoteHub
	if !decode(w, r, &body) {
		return
	}
	urlStr := strings.TrimRight(strings.TrimSpace(body.URL), "/")
	u, ok := validHTTPBaseURL(urlStr)
	if !ok || u.RawQuery != "" || u.Fragment != "" {
		writeJSON(w, 400, map[string]any{"error": "invalid hub url"})
		return
	}
	if s.isSelfHubURL(r, u) {
		writeJSON(w, 400, map[string]any{"error": "cannot register hub to itself"})
		return
	}
	tok := strings.TrimSpace(body.Token)
	if tok == "" || len(tok) > 512 {
		writeJSON(w, 400, map[string]any{"error": "invalid hub token"})
		return
	}
	name, normTarget := cleanRemoteHubName(body.Name, u.Hostname()), normalizedHubURL(u)

	hubsMu.Lock()
	defer hubsMu.Unlock()
	path := s.hubsPath()
	cur := loadHubs(path)
	seen, matchIdx := make(map[string]bool, len(cur)), -1
	for i, h := range cur {
		seen[h.Key] = true
		if matchIdx < 0 {
			if eu, eok := validHTTPBaseURL(strings.TrimRight(strings.TrimSpace(h.URL), "/")); eok && normalizedHubURL(eu) == normTarget {
				matchIdx = i
			}
		}
	}
	existed := matchIdx >= 0
	var entry remoteHub
	if existed {
		entry = remoteHub{Key: cur[matchIdx].Key, Name: name, URL: urlStr, Token: tok}
		cur[matchIdx] = entry
	} else {
		if len(cur) >= maxRegisteredHubs {
			writeJSON(w, 400, map[string]any{"error": "too many hubs"})
			return
		}
		key := strings.TrimSpace(body.Key)
		for !validHubKey(key) || seen[key] {
			key = "h" + randomToken()[:6]
		}
		entry = remoteHub{Key: key, Name: name, URL: urlStr, Token: tok}
		cur = append(cur, entry)
	}
	if err := saveHubs(path, cur); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":      true,
		"existed": existed,
		"hub":     map[string]any{"key": entry.Key, "name": entry.Name, "url": entry.URL},
	})
}

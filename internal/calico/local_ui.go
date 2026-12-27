package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// defaultLocalUI is where a node serves the hub's web UI on its own computer.
const defaultLocalUI = "127.0.0.1:17788"

// nodeUI is this node's local UI address, told to the hub when connecting.
var nodeUI string

// localUICookieMaxAge mirrors the hub's paired-browser cookie lifetime.
const localUICookieMaxAge = 365 * 24 * time.Hour

// localUIProxy forwards the hub's web UI to the node's loopback browser and
// completes a passwordless session exchange. The node already authenticates to
// the hub with its machine token (node.json); on the first HTML navigation
// from a loopback browser it exchanges that identity for a browser session
// token and plants it as an HttpOnly cookie on the response. The browser the
// installer auto-opens at 127.0.0.1:17788 therefore boots straight into the
// main UI with no second pairing code. The session secret never enters the URL,
// browser history or process arguments.
type localUIProxy struct {
	hub        string
	machineTok string
	client     *http.Client
	proxy      *httputil.ReverseProxy
	hubAway    atomic.Bool // logged once an outage

	exchangeMu sync.Mutex // serializes token exchange (single-flight)
	mu         sync.Mutex
	uiToken    string // cached browser session token, persisted in node.json
	cookieName string // hub-scoped cookie name reported by /api/node/local-session
}

var errLocalUINodeUnauthorized = errors.New("node identity rejected by hub")

// hubRestartWaits rides out a hub restart; one that stays away is told in about 2s.
var hubRestartWaits = []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 600 * time.Millisecond, 900 * time.Millisecond}

// hubRestartTransport hides a hub's restart from the page. A refused connection is dialed again, whatever the
// request: nothing of it was sent. One dropped under way is asked again only when that is harmless.
type hubRestartTransport struct{ base http.RoundTripper }

func newHubRestartTransport() hubRestartTransport {
	tr := getHubDirectTransport().Clone()
	dial := tr.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		for _, wait := range hubRestartWaits {
			if !errors.Is(err, syscall.ECONNREFUSED) || !sleepFor(ctx, wait) {
				break
			}
			conn, err = dial(ctx, network, addr)
		}
		return conn, err
	}
	return hubRestartTransport{tr}
}

func (t hubRestartTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(r)
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) || (r.Body != nil && r.Body != http.NoBody) {
		return resp, err
	}
	for _, wait := range hubRestartWaits[:2] {
		dropped := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
		if !dropped || !sleepFor(r.Context(), wait) {
			break
		}
		resp, err = t.base.RoundTrip(r)
	}
	return resp, err
}

// sleepFor reports whether d passed before ctx ended.
func sleepFor(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func newLocalUIProxy(hub, machineTok, uiToken string, target *url.URL) *localUIProxy {
	transport := newHubRestartTransport()
	p := &localUIProxy{
		hub:        strings.TrimRight(hub, "/"),
		machineTok: machineTok,
		uiToken:    uiToken,
		// Dial the hub directly, like pairNode: a sandbox http_proxy usually
		// cannot reach a private-network hub and answers 502.
		client: &http.Client{Timeout: 15 * time.Second, Transport: transport},
	}
	p.proxy = &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Header.Del("X-Forwarded-For")
		},
		FlushInterval: -1, // event streams (SSE) pass through as they come
		ModifyResponse: func(*http.Response) error {
			p.hubAway.Store(false)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				return
			}
			if !p.hubAway.Swap(true) {
				log.Printf("本机界面：连不上 hub（%s）：%v", p.hub, err)
			}
			msg := "暂时连不上 Hub（" + p.hub + "），正在等待恢复…"
			if strings.HasPrefix(r.URL.Path, "/api/") {
				body := map[string]any{"error": msg, "code": "hub_unreachable"}
				if errors.Is(err, syscall.ECONNREFUSED) {
					body["delivery"] = "rejected" // a message that never left this computer (00b's deliveryOf)
				}
				writeJSON(w, http.StatusBadGateway, body)
				return
			}
			w.Header().Set("Refresh", "3")
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			w.Write([]byte(msg + "\n"))
		},
	}
	return p
}

func (p *localUIProxy) targetCookieName() string {
	p.mu.Lock()
	cn := p.cookieName
	p.mu.Unlock()
	if cn != "" {
		return cn
	}
	return cookieName
}

func (p *localUIProxy) setSessionCookie(w http.ResponseWriter, tok string) {
	http.SetCookie(w, &http.Cookie{
		Name:     p.targetCookieName(),
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(localUICookieMaxAge / time.Second),
		Expires:  time.Now().Add(localUICookieMaxAge),
	})
}

// ServeHTTP bootstraps a loopback browser session for a fresh HTML navigation
// that carries no matching hub cookie, handles loopback silent restore, then
// forwards all other requests to the hub.
func (p *localUIProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.URL.Path == "/api/local-ui/restore" {
		p.handleLocalRestore(w, r)
		return
	}
	if p.shouldBootstrap(r) {
		if tok, err := p.exchangeUIToken(r.Context()); err != nil {
			// Degrade to the ordinary login/pair gate rather than failing the page.
			log.Printf("本机界面：免配对会话换取失败，回退到配对/登录页：%v", err)
		} else if tok != "" {
			p.setSessionCookie(w, tok)
			log.Printf("本机界面：已为 %s 完成免配对会话", r.RemoteAddr)
		}
	}
	p.proxy.ServeHTTP(w, r)
}

// handleLocalRestore lets the SPA silently recover its HttpOnly session cookie
// on loopback local_ui without ever exposing the token to JavaScript.
func (p *localUIProxy) handleLocalRestore(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !isLoopbackHost(r.Host) {
		w.Header().Set("X-Calico-Auth", "forbidden")
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "loopback required"})
		return
	}
	if orig := strings.TrimSpace(r.Header.Get("Origin")); orig != "" {
		u, err := url.Parse(orig)
		if err != nil || !isLoopbackHost(u.Host) {
			w.Header().Set("X-Calico-Auth", "forbidden")
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "loopback origin required"})
			return
		}
	}
	tok, err := p.exchangeUIToken(r.Context())
	if err != nil {
		if errors.Is(err, errLocalUINodeUnauthorized) {
			w.Header().Set("X-Calico-Auth", "revoked")
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	if tok == "" {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "empty ui session token"})
		return
	}
	p.setSessionCookie(w, tok)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// shouldBootstrap limits the passwordless exchange to top-level HTML
// navigations arriving over loopback Hosts. A LAN-exposed UI (--ui 0.0.0.0)
// or a DNS-rebinding request carrying a foreign Host keeps the ordinary
// unauthenticated proxy plus the explicit ?pair= flow.
func (p *localUIProxy) shouldBootstrap(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		return false
	}
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		return false
	}
	if !isLoopbackHost(r.Host) {
		return false
	}
	p.mu.Lock()
	cn := p.cookieName
	p.mu.Unlock()
	if cn == "" {
		// Haven't learned this hub's instance-scoped cookie name yet; run the
		// reuse-friendly exchange so a foreign hub's cookie cannot block SSO.
		return true
	}
	if c, err := r.Cookie(cn); err == nil && c.Value != "" {
		return false // browser already holds a session cookie for this hub
	}
	return true
}

// exchangeUIToken calls the hub's node-local-session endpoint with the node's
// machine token. The persisted ui_token is offered for reuse so the hub keeps
// one browser device per node install; a newly minted token is persisted back
// to node.json (0600). Concurrent callers are serialized and share the result.
func (p *localUIProxy) exchangeUIToken(ctx context.Context) (string, error) {
	p.exchangeMu.Lock()
	defer p.exchangeMu.Unlock()
	p.mu.Lock()
	existing := p.uiToken
	p.mu.Unlock()

	body, _ := json.Marshal(map[string]string{"ui_token": existing})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.hub+"/api/node/local-session", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.machineTok)
	resp, err := p.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	var out struct {
		Token      string `json:"token"`
		CookieName string `json:"cookie_name"`
		Error      string `json:"error"`
	}
	if json.Unmarshal(raw, &out) != nil {
		if resp.StatusCode == http.StatusUnauthorized && strings.TrimSpace(resp.Header.Get("X-Calico-Auth")) != "" {
			return "", fmt.Errorf("%w: hub returned 401", errLocalUINodeUnauthorized)
		}
		return "", fmt.Errorf("hub returned %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if resp.StatusCode == http.StatusUnauthorized {
		hdr := strings.TrimSpace(resp.Header.Get("X-Calico-Auth"))
		errLow := strings.ToLower(strings.TrimSpace(out.Error))
		if hdr != "" || errLow == "node identity required" || errLow == "unauthorized" {
			if out.Error != "" {
				return "", fmt.Errorf("%w: %s", errLocalUINodeUnauthorized, out.Error)
			}
			return "", errLocalUINodeUnauthorized
		}
		return "", fmt.Errorf("hub gateway returned 401: %s", strings.TrimSpace(out.Error))
	}
	if resp.StatusCode != http.StatusOK || out.Token == "" {
		if out.Error != "" {
			return "", errors.New(out.Error)
		}
		return "", fmt.Errorf("hub returned status %d", resp.StatusCode)
	}
	cn := strings.TrimSpace(out.CookieName)
	if cn == "" {
		cn = cookieName
	}
	p.mu.Lock()
	p.uiToken = out.Token
	p.cookieName = cn
	p.mu.Unlock()
	if existing != out.Token {
		persistNodeUIToken(out.Token)
	}
	return out.Token, nil
}

// persistNodeUIToken stores the browser session token next to the machine
// token in node.json, under the same 0600 trust boundary.
func persistNodeUIToken(tok string) {
	cfg, ok := loadNodeConfig()
	if !ok {
		return
	}
	cfg.UIToken = tok
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return
	}
	if err := os.WriteFile(nodeConfigPath(), b, 0o600); err != nil {
		log.Printf("本机界面：保存会话 token 失败：%v", err)
	}
}

// startLocalUI makes the hub's web UI available at http://127.0.0.1:<port> on
// this computer, and returns that address ("" if it isn't serving). Browsers
// treat 127.0.0.1 as a secure origin, so Chrome offers "Install Calico" (a
// Dock app) and notifications work, which they don't on the hub's plain-HTTP
// LAN address. The proxy also performs the loopback passwordless session
// exchange (see localUIProxy), so the page the installer opens needs no
// second pairing code.
func startLocalUI(ctx context.Context, addr string, cfg nodeConfig) string {
	if addr == "" || addr == "off" {
		return ""
	}
	target, err := url.Parse(cfg.Hub)
	if err != nil || target.Host == "" {
		log.Printf("本机界面：hub 地址不对（%q）", cfg.Hub)
		return ""
	}
	handler := http.Handler(newLocalUIProxy(cfg.Hub, cfg.Token, cfg.UIToken, target))
	ln, err := net.Listen("tcp", addr)
	if err != nil && addr == defaultLocalUI && (errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT) || !hasIPv4Loopback()) {
		if ln6, err6 := net.Listen("tcp", "[::1]:17788"); err6 == nil {
			ln, err = ln6, nil
		}
	}
	if err != nil {
		log.Printf("本机界面没有启动（%s）：%v", addr, err)
		return ""
	}
	tcp := ln.Addr().(*net.TCPAddr)
	local := "http://" + localDialAddr(tcp, hasIPv4Loopback)
	log.Printf("本机界面：%s （转发到 %s；在 Chrome 里可以安装成 app）", local, cfg.Hub)
	hs := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sc, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		hs.Shutdown(sc)
	}()
	go func() {
		if err := hs.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("本机界面停止：%v", err)
		}
	}()
	return local
}

// localApp: if the browser asking runs on a computer with a local UI (a node
// that connects from the same address, or the hub's own machine), where it is.
// A page on the LAN address can't look at 127.0.0.1 itself.
func (s *Server) localApp(w http.ResponseWriter, r *http.Request) {
	ip := canonicalIP(splitHost(r.RemoteAddr))
	if ip == "" || isLoopbackHost(ip) {
		writeJSON(w, 200, map[string]any{})
		return
	}
	ms := s.herdr.Machines()
	for _, m := range ms {
		if !m.Local && m.Online && m.ui != "" && canonicalIP(m.ip) == ip {
			writeJSON(w, 200, map[string]any{"url": m.ui, "machine": m.Name})
			return
		}
	}
	if len(ms) > 0 {
		if localURL := s.localLoopbackURL(); localURL != "" {
			if addrs, err := net.InterfaceAddrs(); err == nil {
				for _, a := range addrs {
					var ifIP net.IP
					switch v := a.(type) {
					case *net.IPNet:
						ifIP = v.IP
					case *net.IPAddr:
						ifIP = v.IP
					}
					if ifIP != nil && canonicalIP(ifIP.String()) == ip {
						writeJSON(w, 200, map[string]any{"url": localURL, "machine": ms[0].Name})
						return
					}
				}
			}
		}
	}
	writeJSON(w, 200, map[string]any{})
}

func (s *Server) localLoopbackURL() string {
	if s.localAddr != "" {
		if !isLoopbackHost(s.localAddr) {
			return ""
		}
		return "http://" + s.localAddr
	}
	if s.port == 0 {
		return ""
	}
	host := "127.0.0.1"
	if !hasIPv4Loopback() {
		host = "::1"
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(s.port))
}

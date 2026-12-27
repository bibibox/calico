package calico

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	pluginProxyMaxHTMLBytes      = 16 << 20
	pluginProxyMinGzipBytes      = 256
	pluginProxyGzipLevel         = gzip.DefaultCompression
	defaultWebPluginProbeTimeout = 2 * time.Second
	defaultWebPluginDialTimeout  = 300 * time.Millisecond
)

var pluginProxyGzipWriterPool = sync.Pool{
	New: func() any {
		zw, err := gzip.NewWriterLevel(io.Discard, pluginProxyGzipLevel)
		if err != nil {
			return gzip.NewWriter(io.Discard)
		}
		return zw
	},
}

type localPluginForbiddenError struct{ msg string }

func (e *localPluginForbiddenError) Error() string { return e.msg }

type pluginAuthContextKey struct{}

type pluginAuthInfo struct {
	token            string
	stripQueryParams []string
}

var (
	pluginProxyTransportOnce sync.Once
	pluginProxyTransport     *http.Transport
)

func getPluginProxyTransport() *http.Transport {
	pluginProxyTransportOnce.Do(func() {
		pluginProxyTransport = newLoopbackOnlyTransport()
	})
	return pluginProxyTransport
}

func newLoopbackOnlyTransport() *http.Transport {
	baseDialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return &http.Transport{
		Proxy: nil, // Never route loopback plugin traffic through HTTP_PROXY/HTTPS_PROXY.
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialLoopbackOnly(ctx, baseDialer, net.DefaultResolver, network, addr)
		},
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// dialLoopbackOnly enforces at the socket-dial boundary that only verified
// loopback IP addresses (netip.Addr.IsLoopback) can ever be connected,
// preventing SSRF and DNS rebinding attacks.
func dialLoopbackOnly(ctx context.Context, dialer *net.Dialer, resolver *net.Resolver, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid upstream address: %w", err)
	}
	if !isValidTCPPort(port) {
		return nil, errors.New("invalid upstream port")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" || ip.Is4In6() || !ip.IsLoopback() {
			return nil, errors.New("upstream address is not loopback")
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	if !strings.EqualFold(strings.TrimSpace(host), "localhost") {
		return nil, errors.New("upstream host is not loopback")
	}
	ips, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	loopbackIPs := make([]netip.Addr, 0, len(ips))
	for _, rawIP := range ips {
		ip := rawIP.Unmap()
		if ip.Zone() != "" || !ip.IsLoopback() {
			return nil, errors.New("upstream host resolved to non-loopback address")
		}
		loopbackIPs = append(loopbackIPs, ip)
	}
	if len(loopbackIPs) == 0 {
		return nil, errors.New("upstream host resolved to no loopback address")
	}
	var lastErr error
	for _, ip := range loopbackIPs {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}

func isValidTCPPort(port string) bool {
	if port == "" {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

// parseLoopbackPluginWebURL returns the parsed target URL iff raw is a valid
// http/https plugin web_url pointing strictly to a loopback host (127.0.0.1 /
// 127.x.y.z, [::1], or localhost).
func parseLoopbackPluginWebURL(raw string) (*url.URL, bool) {
	clean, err := validatePluginWebURL(raw)
	if err != nil || clean == "" {
		return nil, false
	}
	u, err := url.Parse(clean)
	if err != nil {
		return nil, false
	}
	if p := u.Port(); p != "" && !isValidTCPPort(p) {
		return nil, false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return nil, false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" || addr.Is4In6() || !addr.IsLoopback() {
			return nil, false
		}
		return u, true
	}
	if host == "localhost" {
		return u, true
	}
	return nil, false
}

// pluginWebProxyURL returns the Hub reverse-proxy entry path for a local plugin
// when its validated web_url points to a loopback address.
func pluginWebProxyURL(id, webURL string) string {
	if validateLocalPluginID(id) != nil {
		return ""
	}
	if _, ok := parseLoopbackPluginWebURL(webURL); !ok {
		return ""
	}
	return "/plugins/" + id + "/"
}

func (m *LocalPluginManager) effectiveWebURL(it *discoveredLocalPlugin, probe cachedPluginProbe) string {
	if it == nil || it.permError != "" {
		return ""
	}
	if probe.webURL != "" {
		if clean, err := validatePluginWebURL(probe.webURL); err == nil && clean != "" {
			return clean
		}
	}
	if it.manifest.WebURL != "" {
		if clean, err := validatePluginWebURL(it.manifest.WebURL); err == nil && clean != "" {
			return clean
		}
	}
	return ""
}

func sanitizeDynamicPluginSidebar(raw *LocalPluginSidebar) *LocalPluginSidebar {
	if raw == nil {
		return nil
	}
	var out LocalPluginSidebar
	hasAny := false
	if raw.Enabled != nil {
		b := *raw.Enabled
		out.Enabled = &b
		hasAny = true
	}
	if title := strings.TrimSpace(raw.Title); title != "" && utf8.RuneCountInString(title) <= localPluginMaxSidebarTitleRunes {
		validTitle := true
		for _, r := range title {
			if r < 0x20 || r == 0x7f || unicode.IsControl(r) {
				validTitle = false
				break
			}
		}
		if validTitle {
			out.Title = title
			hasAny = true
		}
	}
	if cleanPath, err := validatePluginSidebarURL("sidebar.path", raw.Path); err == nil && cleanPath != "" {
		out.Path = cleanPath
		hasAny = true
	}
	if cleanURL, err := validatePluginSidebarURL("sidebar.url", raw.URL); err == nil && cleanURL != "" {
		out.URL = cleanURL
		hasAny = true
	}
	if icon := strings.ToLower(strings.TrimSpace(raw.Icon)); icon != "" && localPluginIcons[icon] {
		out.Icon = icon
		hasAny = true
	}
	if !hasAny {
		return nil
	}
	return &out
}

func validatedSidebarSpecTarget(sb *LocalPluginSidebar) string {
	if sb == nil {
		return ""
	}
	if raw := strings.TrimSpace(sb.Path); raw != "" {
		if clean, err := validatePluginSidebarURL("sidebar.path", raw); err == nil && clean != "" {
			return clean
		}
	}
	if raw := strings.TrimSpace(sb.URL); raw != "" {
		if clean, err := validatePluginSidebarURL("sidebar.url", raw); err == nil && clean != "" {
			return clean
		}
	}
	return ""
}

// effectiveSidebarView resolves the sanitized sidebar page entry for a plugin.
// Background plugins without a valid page target return nil (omitted in JSON).
// Plugins with a web target that explicitly set sidebar.enabled=false return
// &LocalPluginSidebarView{Enabled: false} so clients suppress fallback to web_url.
func (m *LocalPluginManager) effectiveSidebarView(it *discoveredLocalPlugin, probe cachedPluginProbe, webURL, webProxyURL string) *LocalPluginSidebarView {
	if it == nil || it.permError != "" {
		return nil
	}
	var explicitEnabled *bool
	if probe.sidebar != nil && probe.sidebar.Enabled != nil {
		explicitEnabled = probe.sidebar.Enabled
	} else if it.manifest.Sidebar != nil && it.manifest.Sidebar.Enabled != nil {
		explicitEnabled = it.manifest.Sidebar.Enabled
	}

	target := validatedSidebarSpecTarget(probe.sidebar)
	if target == "" {
		target = validatedSidebarSpecTarget(it.manifest.Sidebar)
	}
	if target == "" && webProxyURL != "" {
		if clean, err := validatePluginSidebarURL("web_proxy_url", webProxyURL); err == nil {
			target = clean
		}
	}
	if target == "" && webURL != "" {
		if clean, err := validatePluginWebURL(webURL); err == nil {
			target = clean
		}
	}

	if explicitEnabled != nil && !*explicitEnabled {
		if target != "" || webURL != "" || webProxyURL != "" {
			return &LocalPluginSidebarView{Enabled: false}
		}
		return nil
	}
	if target == "" {
		return nil
	}

	title := ""
	if probe.sidebar != nil && probe.sidebar.Title != "" {
		title = probe.sidebar.Title
	} else if it.manifest.Sidebar != nil && it.manifest.Sidebar.Title != "" {
		title = it.manifest.Sidebar.Title
	} else if it.manifest.Name != "" {
		title = it.manifest.Name
	} else {
		title = it.id
	}

	icon := ""
	if probe.sidebar != nil && localPluginIcons[probe.sidebar.Icon] {
		icon = probe.sidebar.Icon
	} else if it.manifest.Sidebar != nil && localPluginIcons[it.manifest.Sidebar.Icon] {
		icon = it.manifest.Sidebar.Icon
	} else if it.manifest.Kind != "bridge" {
		icon = orStr(it.manifest.Icon, defaultIconForKind(it.manifest.Kind))
	}

	return &LocalPluginSidebarView{
		Enabled: true,
		Title:   title,
		URL:     target,
		Icon:    icon,
	}
}

// resolveWebProxyTarget looks up an installed plugin by ID and returns its
// validated loopback upstream target URL (including dynamic status_cmd override).
func (m *LocalPluginManager) resolveWebProxyTarget(ctx context.Context, id string) (*url.URL, error) {
	it, err := m.findByID(id)
	if err != nil {
		return nil, err
	}
	if it.permError != "" {
		return nil, &localPluginForbiddenError{"plugin manifest permissions are unsafe"}
	}
	probeCtx, cancel := context.WithTimeout(ctx, effectiveStatusTimeout(&it.manifest)+2*time.Second)
	defer cancel()
	probe := m.probeOne(probeCtx, it, false)
	webURL := m.effectiveWebURL(it, probe)
	if webURL == "" {
		return nil, &localPluginNotFoundError{"plugin does not expose a web_url"}
	}
	target, ok := parseLoopbackPluginWebURL(webURL)
	if !ok {
		return nil, &localPluginForbiddenError{"plugin web_url is not a loopback address"}
	}
	return target, nil
}

func probeLoopbackTargetReachable(ctx context.Context, target *url.URL) bool {
	if target == nil {
		return false
	}
	host := strings.TrimSpace(target.Hostname())
	if host == "" {
		return false
	}
	port := target.Port()
	if port == "" {
		port = defaultSchemePort(target.Scheme)
	}
	dialCtx, cancel := context.WithTimeout(ctx, defaultWebPluginDialTimeout)
	defer cancel()
	dialer := &net.Dialer{Timeout: defaultWebPluginDialTimeout}
	conn, err := dialLoopbackOnly(dialCtx, dialer, net.DefaultResolver, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// ResolveDefaultWebProxyTarget verifies that plugin id is installed, enabled,
// healthy, exposes a valid loopback web_url, and currently accepts loopback TCP
// connections. Returns ("/plugins/<id>/", true) only when all checks succeed;
// otherwise returns ("", false) so `/` degrades cleanly to native Calico UI.
func (m *LocalPluginManager) ResolveDefaultWebProxyTarget(ctx context.Context, id string) (string, bool) {
	if m == nil {
		return "", false
	}
	id = strings.ToLower(strings.TrimSpace(id))
	if validateLocalPluginID(id) != nil {
		return "", false
	}
	it, err := m.findByID(id)
	if err != nil || it.readOnly || it.permError != "" || it.meta.Disabled {
		return "", false
	}
	timeout := effectiveStatusTimeout(&it.manifest)
	if timeout > defaultWebPluginProbeTimeout {
		timeout = defaultWebPluginProbeTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	probe := m.probeOne(probeCtx, it, false)
	statusCmd, _, _, _, _ := m.effectiveCommands(&it.manifest)
	switch {
	case len(statusCmd) > 0:
		if probe.state != "connected" {
			return "", false
		}
	case it.manifest.Kind != "service":
		if !probe.enabled || probe.state == "disabled" || probe.state == "error" {
			return "", false
		}
	}
	webURL := m.effectiveWebURL(it, probe)
	target, ok := parseLoopbackPluginWebURL(webURL)
	if !ok {
		return "", false
	}
	if !probeLoopbackTargetReachable(probeCtx, target) {
		m.invalidateCache(it.id)
		return "", false
	}
	return "/plugins/" + it.id + "/", true
}

func hasNativeEscapeQuery(q url.Values) bool {
	if !q.Has("native") {
		return false
	}
	v := strings.ToLower(strings.TrimSpace(q.Get("native")))
	return v != "0" && v != "false" && v != "no"
}

func isNativeEscapeHeader(raw string) bool {
	v := strings.ToLower(strings.TrimSpace(raw))
	return v != "" && v != "0" && v != "false" && v != "no"
}

func acceptsHTMLNavigation(accept string) bool {
	s := strings.ToLower(strings.TrimSpace(accept))
	if s == "" {
		return true
	}
	for _, part := range strings.Split(s, ",") {
		mt, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		mt = strings.TrimSpace(mt)
		if mt == "text/html" || mt == "application/xhtml+xml" || mt == "text/*" || mt == "*/*" {
			return true
		}
	}
	return false
}

func shouldBypassDefaultWebRedirect(r *http.Request) bool {
	q := r.URL.Query()
	if hasNativeEscapeQuery(q) || q.Has("pair") || q.Has("peer_invite") || q.Has("lk_mobile_jump_to_browser") || q.Has("lk_jump_to_browser") {
		return true
	}
	if isNativeEscapeHeader(r.Header.Get("X-Calico-Native")) {
		return true
	}
	if strings.TrimSpace(r.Header.Get("X-Forwarded-Prefix")) != "" {
		return true
	}
	if strings.TrimSpace(r.Header.Get("Upgrade")) != "" {
		return true
	}
	if sfd := strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest")); sfd != "" && !strings.EqualFold(sfd, "document") {
		return true
	}
	if sfm := strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")); sfm != "" && !strings.EqualFold(sfm, "navigate") {
		return true
	}
	if !acceptsHTMLNavigation(r.Header.Get("Accept")) {
		return true
	}
	return false
}

// authenticateDefaultWebRoot only authenticates browser document navigations
// carrying a Hub session cookie or valid ?t=<token>. Unauthenticated requests
// (including transparent reverse-proxy back-origin fetches whose Hub cookies
// were stripped by pluginProxy) and Authorization: Bearer API/script calls are
// excluded so login, QR pairing, and transparent proxy plugins never loop.
func (s *Server) authenticateDefaultWebRoot(r *http.Request) (mintToken string, stripParams []string, ok bool) {
	q := r.URL.Query()
	collectExtra := func(base []string) []string {
		if at := strings.TrimSpace(q.Get("access_token")); at != "" {
			if am, adev := s.whoToken(at); am || adev != nil {
				base = append(base, "access_token")
			}
		}
		return base
	}
	if q.Has("t") {
		t := strings.TrimSpace(q.Get("t"))
		if t == "" {
			return "", nil, false
		}
		m, dev := s.whoToken(t)
		if isOwnerIdentity(m, dev) {
			return t, collectExtra([]string{"t"}), true
		}
		return "", nil, false
	}
	master, dev, _, fromCookie := s.identityWithToken(r)
	if fromCookie && isOwnerIdentity(master, dev) {
		return "", collectExtra(nil), true
	}
	return "", nil, false
}

func (s *Server) resolveDefaultWebPluginRedirect(ctx context.Context) string {
	if s.node || s.sup == nil || s.sup.plugins == nil {
		return ""
	}
	pluginID := s.sup.defaultWebPlugin()
	if pluginID == "" {
		return ""
	}
	loc, ok := s.sup.plugins.ResolveDefaultWebProxyTarget(ctx, pluginID)
	if !ok {
		return ""
	}
	return loc
}

// rootHandler wraps static asset serving to optionally redirect authenticated
// browser navigations on `/` to a configured default local web plugin
// (`/plugins/<id>/`). Default-off (opt-in), loop-safe for transparent proxy
// plugins, bypassable via `/?native=1` or `X-Calico-Native: 1`, and degrades
// cleanly to native Calico UI whenever the plugin is missing, disabled, or down.
func (s *Server) rootHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			next.ServeHTTP(w, r)
			return
		}
		if s.node || s.sup == nil || s.sup.plugins == nil {
			next.ServeHTTP(w, r)
			return
		}
		pluginID := s.sup.defaultWebPlugin()
		if pluginID == "" {
			next.ServeHTTP(w, r)
			return
		}
		if shouldBypassDefaultWebRedirect(r) {
			next.ServeHTTP(w, r)
			return
		}
		mintToken, stripParams, authed := s.authenticateDefaultWebRoot(r)
		if !authed {
			next.ServeHTTP(w, r)
			return
		}
		loc, ok := s.sup.plugins.ResolveDefaultWebProxyTarget(r.Context(), pluginID)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		if mintToken != "" {
			s.setTokenCookie(w, r, mintToken)
		}
		if rawQ := stripQueryParams(r.URL.RawQuery, stripParams); rawQ != "" {
			loc += "?" + rawQ
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Add("Vary", "Cookie")
		http.Redirect(w, r, loc, http.StatusFound)
	})
}

// pluginAuth authenticates /plugins/{id} and /plugins/{id}/... using Calico Hub's
// existing session cookie / Bearer token / SSE access_token, plus ?t=<token>
// for GET/HEAD navigation. Unauthenticated requests are rejected with 401 before
// any plugin lookup or upstream connection.
func (s *Server) pluginAuth(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info, ok := s.authenticatePluginProxyRequest(w, r)
		if !ok {
			w.Header().Set("X-Calico-Auth", "required")
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		if !s.node {
			w.Header().Set("X-Calico-Web", s.webBuild())
		}
		ctx := context.WithValue(r.Context(), pluginAuthContextKey{}, info)
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) authenticatePluginProxyRequest(w http.ResponseWriter, r *http.Request) (pluginAuthInfo, bool) {
	var stripParams []string
	checkStrip := func(param string) {
		if v := strings.TrimSpace(r.URL.Query().Get(param)); v != "" {
			if m, dev := s.whoToken(v); m || dev != nil {
				stripParams = append(stripParams, param)
			}
		}
	}
	checkStrip("t")
	checkStrip("access_token")

	master, d, tok, _ := s.identityWithToken(r)
	if isOwnerIdentity(master, d) {
		return pluginAuthInfo{token: tok, stripQueryParams: stripParams}, true
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if t := strings.TrimSpace(r.URL.Query().Get("t")); t != "" {
			m, dev := s.whoToken(t)
			if isOwnerIdentity(m, dev) {
				// Persist Hub session cookie so subresources and API calls from
				// the plugin page remain authenticated without ?t= in URLs.
				s.setTokenCookie(w, r, t)
				return pluginAuthInfo{token: t, stripQueryParams: stripParams}, true
			}
		}
	}
	return pluginAuthInfo{}, false
}

func (s *Server) pluginProxyRedirect(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if validateLocalPluginID(id) != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "plugin not found"})
		return
	}
	loc := "/plugins/" + id + "/"
	info, _ := r.Context().Value(pluginAuthContextKey{}).(pluginAuthInfo)
	if q := stripQueryParams(r.URL.RawQuery, info.stripQueryParams); q != "" {
		loc += "?" + q
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, loc, http.StatusFound)
}

func (s *Server) pluginProxy(w http.ResponseWriter, r *http.Request) {
	pm := s.sup.localPlugins()
	if pm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins manager not ready"})
		return
	}
	id := r.PathValue("id")
	if validateLocalPluginID(id) != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "plugin not found"})
		return
	}
	prefix := "/plugins/" + id
	if !strings.HasPrefix(r.URL.Path, prefix+"/") {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "plugin not found"})
		return
	}

	// Enforce strict same-origin verification on non-safe methods and protocol upgrades.
	if requiresPluginSameOriginCheck(r) {
		if err := verifyPluginProxySameOrigin(r); err != nil {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin request rejected"})
			return
		}
	}

	target, err := pm.resolveWebProxyTarget(r.Context(), id)
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		var nf *localPluginNotFoundError
		var forb *localPluginForbiddenError
		var bad *localPluginBadRequestError
		switch {
		case errors.As(err, &forb):
			writeJSON(w, http.StatusForbidden, map[string]any{"error": forb.Error()})
		case errors.As(err, &nf), errors.As(err, &bad):
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "plugin web target not found"})
		default:
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "failed to resolve plugin target"})
		}
		return
	}

	targetOrigin := target.Scheme + "://" + target.Host
	authInfo, _ := r.Context().Value(pluginAuthContextKey{}).(pluginAuthInfo)
	hubCookieName := s.cookieName()
	clientAcceptsGzip := pluginClientAcceptsGzip(r)
	clientIfNoneMatch := strings.Join(r.Header.Values("If-None-Match"), ", ")
	clientHasRange := strings.TrimSpace(r.Header.Get("Range")) != "" || strings.TrimSpace(r.Header.Get("If-Range")) != ""
	clientIsUpgrade := strings.TrimSpace(r.Header.Get("Upgrade")) != ""

	// Allow same-origin Referer and self-framing inside the proxied plugin while
	// preventing cross-origin leaks or third-party clickjacking.
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")

	rp := &httputil.ReverseProxy{
		Transport:     getPluginProxyTransport(),
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			outPath, outRawPath, outQuery := buildPluginUpstreamURL(pr.In.URL, prefix, target, authInfo.stripQueryParams)
			pr.Out.URL.Scheme = target.Scheme
			pr.Out.URL.Host = target.Host
			pr.Out.URL.Path = outPath
			pr.Out.URL.RawPath = outRawPath
			pr.Out.URL.RawQuery = outQuery
			pr.Out.Host = target.Host

			// Strip Calico Hub credentials so Hub tokens never reach local plugins.
			stripCalicoCredentials(pr.Out.Header, hubCookieName, authInfo.token)

			// Rewrite verified same-origin Origin/Referer to the upstream loopback origin.
			if orig := strings.TrimSpace(pr.In.Header.Get("Origin")); orig != "" {
				if isSameOriginHeaderValue(orig, pr.In) {
					pr.Out.Header.Set("Origin", targetOrigin)
				} else {
					pr.Out.Header.Del("Origin")
				}
			}
			if ref := strings.TrimSpace(pr.In.Header.Get("Referer")); ref != "" {
				if rewrittenRef, ok := rewriteSameOriginReferer(ref, pr.In, prefix, target, authInfo.stripQueryParams); ok {
					pr.Out.Header.Set("Referer", rewrittenRef)
				} else {
					pr.Out.Header.Del("Referer")
				}
			}

			pr.Out.Header.Set("X-Forwarded-Prefix", prefix)
			// Request uncompressed loopback payloads so text/html responses can be
			// safely rewritten without unsupported upstream encodings; Hub compresses
			// eligible egress responses on demand for clients accepting gzip.
			pr.Out.Header.Set("Accept-Encoding", "identity")
		},
		ModifyResponse: func(resp *http.Response) error {
			// Avoid duplicate security headers (Hub sets nosniff, same-origin, SAMEORIGIN).
			resp.Header.Del("X-Content-Type-Options")
			resp.Header.Del("Referrer-Policy")
			resp.Header.Del("X-Frame-Options")

			// Rewrite 3xx Location headers pointing to the loopback target or root-relative path.
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				if loc := resp.Header.Get("Location"); loc != "" {
					if rewritten := rewritePluginLocationHeader(loc, target, prefix); rewritten != loc {
						resp.Header.Set("Location", rewritten)
					}
				}
			}

			// Scope plugin Set-Cookie headers to /plugins/<id>/ so plugins stay isolated.
			if cookies := resp.Header.Values("Set-Cookie"); len(cookies) > 0 {
				resp.Header.Del("Set-Cookie")
				for _, sc := range cookies {
					resp.Header.Add("Set-Cookie", rewritePluginSetCookie(sc, prefix))
				}
			}

			// Rewrite text/html root-relative paths and inject lightweight JS prefix shim.
			if resp.Request != nil && isHTMLContentType(resp.Header.Get("Content-Type")) &&
				resp.StatusCode >= 200 && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotModified {
				if resp.Request.Method == http.MethodHead {
					// HEAD carries no body to rewrite; drop stale upstream ETag / Content-Length
					// that would mismatch rewritten GET payloads.
					resp.Header.Del("ETag")
					resp.Header.Del("Content-Length")
					resp.ContentLength = -1
				} else if err := rewritePluginHTMLResponse(resp, prefix, clientIfNoneMatch); err != nil {
					return err
				}
			}

			// Advertise Vary: Accept-Encoding on responses eligible for egress gzip
			// negotiation (including uncompressed replies and 304s carrying compressible types).
			if shouldVaryPluginProxyAcceptEncoding(resp.StatusCode, resp.Header, resp.ContentLength) {
				ensureVaryAcceptEncoding(resp.Header)
			}
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, proxyErr error) {
			if errors.Is(proxyErr, context.Canceled) {
				return
			}
			code := http.StatusBadGateway
			if isUpstreamUnavailableError(proxyErr) {
				code = http.StatusServiceUnavailable
			}
			rw.Header().Set("Cache-Control", "no-store")
			if strings.Contains(req.Header.Get("Accept"), "text/html") {
				rw.Header().Set("Content-Type", "text/html; charset=utf-8")
				rw.WriteHeader(code)
				_, _ = io.WriteString(rw, renderPluginProxyErrorHTML(id, code))
				return
			}
			writeJSON(rw, code, map[string]any{
				"error":  "plugin upstream unavailable",
				"plugin": id,
			})
		},
	}

	if clientAcceptsGzip && r.Method != http.MethodHead && !clientHasRange && !clientIsUpgrade {
		gw := newPluginProxyGzipResponseWriter(w)
		completed := false
		defer func() {
			if completed {
				_ = gw.Close()
			} else {
				gw.Abort()
			}
		}()
		rp.ServeHTTP(gw, r)
		completed = true
		return
	}
	rp.ServeHTTP(w, r)
}

func requiresPluginSameOriginCheck(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("Upgrade")) != "" {
		return true
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

func verifyPluginProxySameOrigin(r *http.Request) error {
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		if sfs != "same-origin" {
			return errors.New("cross-site Sec-Fetch-Site")
		}
	}
	if orig := strings.TrimSpace(r.Header.Get("Origin")); orig != "" {
		if !isSameOriginHeaderValue(orig, r) {
			return errors.New("origin mismatch")
		}
	}
	if ref := strings.TrimSpace(r.Header.Get("Referer")); ref != "" {
		if !isSameOriginRefererValue(ref, r) {
			return errors.New("referer mismatch")
		}
	}
	return nil
}

func isSameOriginHeaderValue(origin string, r *http.Request) bool {
	if origin == "" || strings.EqualFold(origin, "null") {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Path != "" && u.Path != "/" {
		return false
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return isSameOriginURL(u, r)
}

func isSameOriginRefererValue(referer string, r *http.Request) bool {
	if referer == "" {
		return false
	}
	u, err := url.Parse(referer)
	if err != nil {
		return false
	}
	return isSameOriginURL(u, r)
}

func isSameOriginURL(u *url.URL, r *http.Request) bool {
	if u == nil || r == nil || u.User != nil || u.Host == "" || strings.TrimSpace(r.Host) == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if r.TLS != nil {
		if scheme != "https" {
			return false
		}
	} else if xfp := firstForwardedToken(r.Header.Get("X-Forwarded-Proto")); xfp == "http" || xfp == "https" {
		if scheme != xfp {
			return false
		}
	}
	uHost, uPort := canonicalHostPort(u.Host, scheme)
	rHost, rPort := canonicalHostPort(r.Host, scheme)
	return uHost != "" && uHost == rHost && uPort == rPort
}

func firstForwardedToken(raw string) string {
	first, _, _ := strings.Cut(raw, ",")
	return strings.ToLower(strings.TrimSpace(first))
}

func defaultSchemePort(scheme string) string {
	if strings.EqualFold(scheme, "https") {
		return "443"
	}
	return "80"
}

func canonicalHostPort(hostPort, scheme string) (string, string) {
	hp := strings.TrimSpace(hostPort)
	if hp == "" {
		return "", ""
	}
	if h, p, err := net.SplitHostPort(hp); err == nil {
		if p == "" {
			p = defaultSchemePort(scheme)
		}
		return strings.ToLower(h), p
	}
	return strings.ToLower(strings.Trim(hp, "[]")), defaultSchemePort(scheme)
}

func stripCalicoCredentials(h http.Header, hubCookieName, authedToken string) {
	h.Del("Authorization")
	h.Del("Proxy-Authorization")

	rawCookies := h.Values("Cookie")
	if len(rawCookies) == 0 {
		return
	}
	req := &http.Request{Header: http.Header{"Cookie": rawCookies}}
	kept := make([]string, 0)
	for _, c := range req.Cookies() {
		if isCalicoAuthCookie(c.Name, c.Value, hubCookieName, authedToken) {
			continue
		}
		kept = append(kept, c.Name+"="+c.Value)
	}
	if len(kept) == 0 {
		h.Del("Cookie")
		return
	}
	h.Set("Cookie", strings.Join(kept, "; "))
}

func isCalicoAuthCookie(name, value, hubCookieName, authedToken string) bool {
	if name == hubCookieName || name == cookieName || strings.HasPrefix(name, cookieName+"_") {
		return true
	}
	if authedToken != "" && value == authedToken {
		return true
	}
	return false
}

func stripQueryParams(rawQuery string, params []string) string {
	if rawQuery == "" || len(params) == 0 {
		return rawQuery
	}
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return rawQuery
	}
	changed := false
	for _, p := range params {
		if p != "" && vals.Has(p) {
			vals.Del(p)
			changed = true
		}
	}
	if !changed {
		return rawQuery
	}
	return vals.Encode()
}

func buildPluginUpstreamURL(in *url.URL, prefix string, target *url.URL, stripParams []string) (outPath, outRawPath, outQuery string) {
	subPath := strings.TrimPrefix(in.Path, prefix)
	if subPath == "" {
		subPath = "/"
	}
	subRawPath := ""
	if in.RawPath != "" && strings.HasPrefix(in.RawPath, prefix+"/") {
		subRawPath = strings.TrimPrefix(in.RawPath, prefix)
	}

	outPath = subPath
	outRawPath = subRawPath
	if subPath == "/" && target.Path != "" && target.Path != "/" {
		outPath = target.Path
		outRawPath = target.RawPath
	}

	outQuery = stripQueryParams(in.RawQuery, stripParams)
	if subPath == "/" && outQuery == "" && target.RawQuery != "" {
		outQuery = target.RawQuery
	}
	return outPath, outRawPath, outQuery
}

func rewriteSameOriginReferer(referer string, r *http.Request, prefix string, target *url.URL, stripParams []string) (string, bool) {
	ru, err := url.Parse(referer)
	if err != nil || !isSameOriginURL(ru, r) {
		return "", false
	}
	ru.Scheme = target.Scheme
	ru.Host = target.Host
	if strings.HasPrefix(ru.Path, prefix+"/") {
		ru.Path = strings.TrimPrefix(ru.Path, prefix)
		if ru.RawPath != "" && strings.HasPrefix(ru.RawPath, prefix+"/") {
			ru.RawPath = strings.TrimPrefix(ru.RawPath, prefix)
		}
		if ru.Path == "/" && target.Path != "" && target.Path != "/" {
			ru.Path = target.Path
			ru.RawPath = target.RawPath
		}
	} else if ru.Path == prefix {
		ru.Path = "/"
		ru.RawPath = ""
		if target.Path != "" && target.Path != "/" {
			ru.Path = target.Path
			ru.RawPath = target.RawPath
		}
	}
	ru.RawQuery = stripQueryParams(ru.RawQuery, stripParams)
	return ru.String(), true
}

func rewritePluginLocationHeader(loc string, target *url.URL, prefix string) string {
	trimmed := strings.TrimSpace(loc)
	if trimmed == "" || strings.HasPrefix(trimmed, "//") {
		return loc
	}
	if strings.HasPrefix(trimmed, "/") {
		if trimmed == prefix {
			return prefix + "/"
		}
		if shouldPrefixPluginPath(trimmed, prefix) {
			return prefix + trimmed
		}
		return trimmed
	}
	lu, err := url.Parse(trimmed)
	if err != nil || lu.Scheme == "" || lu.Host == "" {
		return loc
	}
	if !isSameLoopbackOrigin(lu, target) {
		return loc
	}
	p := lu.EscapedPath()
	if p == "" {
		p = "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if p == prefix {
		p = prefix + "/"
	} else if shouldPrefixPluginPath(p, prefix) {
		p = prefix + p
	}
	var b strings.Builder
	b.WriteString(p)
	if lu.RawQuery != "" {
		b.WriteByte('?')
		b.WriteString(lu.RawQuery)
	}
	if frag := lu.EscapedFragment(); frag != "" {
		b.WriteByte('#')
		b.WriteString(frag)
	}
	return b.String()
}

func isSameLoopbackOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	if !strings.EqualFold(a.Scheme, b.Scheme) {
		return false
	}
	ah, ap := canonicalHostPort(a.Host, a.Scheme)
	bh, bp := canonicalHostPort(b.Host, b.Scheme)
	if ap != bp {
		return false
	}
	if ah == bh {
		return true
	}
	return isLoopbackHostname(ah) && isLoopbackHostname(bh)
}

func isLoopbackHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Zone() == "" && !ip.Is4In6() && ip.IsLoopback()
	}
	return false
}

func rewritePluginSetCookie(raw, prefix string) string {
	parts := strings.Split(raw, ";")
	if len(parts) == 0 {
		return raw
	}
	out := make([]string, 0, len(parts)+1)
	out = append(out, strings.TrimSpace(parts[0]))
	hasPath := false
	for _, attr := range parts[1:] {
		trimmed := strings.TrimSpace(attr)
		if trimmed == "" {
			continue
		}
		k, v, hasEq := strings.Cut(trimmed, "=")
		keyLower := strings.ToLower(strings.TrimSpace(k))
		switch keyLower {
		case "domain":
			// Drop upstream loopback Domain so the browser accepts the cookie on Hub's host.
			continue
		case "path":
			hasPath = true
			pv := strings.TrimSpace(v)
			if !hasEq || pv == "" || pv == "/" {
				out = append(out, "Path="+prefix+"/")
			} else if strings.HasPrefix(pv, "/") && shouldPrefixPluginPath(pv, prefix) {
				out = append(out, "Path="+prefix+pv)
			} else if pv == prefix {
				out = append(out, "Path="+prefix+"/")
			} else {
				out = append(out, "Path="+pv)
			}
		default:
			out = append(out, trimmed)
		}
	}
	if !hasPath {
		out = append(out, "Path="+prefix+"/")
	}
	return strings.Join(out, "; ")
}

func isHTMLContentType(ct string) bool {
	if strings.TrimSpace(ct) == "" {
		return false
	}
	mt, _, err := mime.ParseMediaType(ct)
	return err == nil && strings.EqualFold(mt, "text/html")
}

func rewritePluginHTMLResponse(resp *http.Response, prefix, clientIfNoneMatch string) error {
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	var reader io.Reader
	var gzReader *gzip.Reader
	switch enc {
	case "", "identity":
		reader = resp.Body
	case "gzip":
		var err error
		gzReader, err = gzip.NewReader(resp.Body)
		if err != nil {
			return nil
		}
		reader = gzReader
	default:
		// Unknown compression encoding: pass through unmodified.
		return nil
	}

	limited := io.LimitReader(reader, pluginProxyMaxHTMLBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		if gzReader != nil {
			_ = gzReader.Close()
		}
		return err
	}
	if len(raw) > pluginProxyMaxHTMLBytes {
		// Too large to rewrite in memory; stream the original body intact.
		origBody := resp.Body
		var combined io.Reader = io.MultiReader(bytes.NewReader(raw), reader)
		resp.Body = struct {
			io.Reader
			io.Closer
		}{
			Reader: combined,
			Closer: multiCloser{gzReader, origBody},
		}
		if gzReader != nil {
			resp.Header.Del("Content-Encoding")
			resp.Header.Del("Content-Length")
			resp.ContentLength = -1
		}
		return nil
	}
	if gzReader != nil {
		_ = gzReader.Close()
	}
	_ = resp.Body.Close()

	rewritten := rewritePluginHTML(raw, prefix)
	resp.Header.Del("Content-Encoding")
	resp.Header.Del("Transfer-Encoding")
	// Always clear stale upstream ETag since the HTML bytes changed after rewriting.
	resp.Header.Del("ETag")

	if resp.StatusCode == http.StatusOK && resp.Request != nil && resp.Request.Method == http.MethodGet &&
		!hasCacheControlDirective(resp.Header.Values("Cache-Control"), "no-store") {
		weakETag := computePluginHTMLWeakETag(rewritten)
		resp.Header.Set("ETag", weakETag)
		if matchesIfNoneMatch(clientIfNoneMatch, weakETag) {
			resp.StatusCode = http.StatusNotModified
			resp.Status = strconv.Itoa(http.StatusNotModified) + " " + http.StatusText(http.StatusNotModified)
			resp.Body = http.NoBody
			resp.ContentLength = 0
			resp.Header.Del("Content-Length")
			ensureVaryAcceptEncoding(resp.Header)
			return nil
		}
	}

	resp.Body = io.NopCloser(bytes.NewReader(rewritten))
	resp.ContentLength = int64(len(rewritten))
	resp.Header.Set("Content-Length", strconv.Itoa(len(rewritten)))
	return nil
}

func computePluginHTMLWeakETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `W/"` + hex.EncodeToString(sum[:12]) + `"`
}

func stripWeakETagPrefix(tag string) string {
	t := strings.TrimSpace(tag)
	if strings.HasPrefix(t, "W/") {
		return strings.TrimSpace(t[2:])
	}
	return t
}

// matchesIfNoneMatch evaluates an If-None-Match header against targetETag using
// RFC 9110 Section 13.1.2 weak comparison.
func matchesIfNoneMatch(inm, targetETag string) bool {
	target := stripWeakETagPrefix(targetETag)
	if target == "" {
		return false
	}
	s := strings.TrimSpace(inm)
	if s == "" {
		return false
	}
	if s == "*" {
		return true
	}
	for len(s) > 0 {
		s = strings.TrimLeft(s, " \t,")
		if s == "" {
			break
		}
		if s[0] == '*' && (len(s) == 1 || s[1] == ',' || s[1] == ' ' || s[1] == '\t') {
			return true
		}
		start := 0
		if strings.HasPrefix(s, "W/") {
			start = 2
		}
		if start >= len(s) || s[start] != '"' {
			if idx := strings.IndexByte(s, ','); idx >= 0 {
				s = s[idx+1:]
				continue
			}
			break
		}
		end := strings.IndexByte(s[start+1:], '"')
		if end < 0 {
			break
		}
		opaque := s[start : start+1+end+1]
		if opaque == target {
			return true
		}
		s = s[start+1+end+1:]
	}
	return false
}

func pluginClientAcceptsGzip(r *http.Request) bool {
	if r == nil {
		return false
	}
	vals := r.Header.Values("Accept-Encoding")
	if len(vals) == 0 {
		return false
	}
	for _, headerVal := range vals {
		for _, part := range strings.Split(headerVal, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			tok, params, hasParams := strings.Cut(part, ";")
			tok = strings.ToLower(strings.TrimSpace(tok))
			if tok != "gzip" {
				continue
			}
			if !hasParams {
				return true
			}
			q := 1.0
			for _, kv := range strings.Split(params, ";") {
				k, v, ok := strings.Cut(kv, "=")
				if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
					parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
					if err != nil {
						q = 0
					} else {
						q = parsed
					}
				}
			}
			return q > 0
		}
	}
	return false
}

func isPluginProxyCompressibleContentType(ct string) bool {
	ct = strings.TrimSpace(ct)
	if ct == "" {
		return false
	}
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil {
		base, _, _ := strings.Cut(ct, ";")
		mt = strings.ToLower(strings.TrimSpace(base))
	}
	if mt == "" {
		return false
	}
	switch mt {
	case "text/event-stream",
		"application/x-ndjson",
		"application/ndjson",
		"application/jsonl",
		"application/json-seq",
		"application/stream+json":
		return false
	}
	if strings.HasPrefix(mt, "text/") {
		return true
	}
	switch mt {
	case "application/javascript",
		"application/x-javascript",
		"application/ecmascript",
		"application/json",
		"application/xml",
		"application/wasm",
		"image/svg+xml":
		return true
	}
	if strings.HasPrefix(mt, "application/") && (strings.HasSuffix(mt, "+json") || strings.HasSuffix(mt, "+xml")) {
		return true
	}
	return false
}

func hasNonIdentityContentEncoding(h http.Header) bool {
	for _, v := range h.Values("Content-Encoding") {
		for _, tok := range strings.Split(v, ",") {
			t := strings.TrimSpace(tok)
			if t != "" && !strings.EqualFold(t, "identity") {
				return true
			}
		}
	}
	return false
}

func hasCacheControlDirective(vals []string, directive string) bool {
	for _, v := range vals {
		for _, part := range strings.Split(v, ",") {
			name, _, _ := strings.Cut(strings.TrimSpace(part), "=")
			if strings.EqualFold(strings.TrimSpace(name), directive) {
				return true
			}
		}
	}
	return false
}

func ensureVaryAcceptEncoding(h http.Header) {
	existing := h.Values("Vary")
	if len(existing) == 0 {
		h.Set("Vary", "Accept-Encoding")
		return
	}
	kept := make([]string, 0, len(existing)+1)
	for _, v := range existing {
		for _, tok := range strings.Split(v, ",") {
			t := strings.TrimSpace(tok)
			if t == "" {
				continue
			}
			if t == "*" || strings.EqualFold(t, "Accept-Encoding") {
				return
			}
			kept = append(kept, t)
		}
	}
	kept = append(kept, "Accept-Encoding")
	h.Set("Vary", strings.Join(kept, ", "))
}

func isPluginProxyCompressibleStatus(code int) bool {
	return code >= 200 &&
		code != http.StatusNoContent &&
		code != http.StatusPartialContent &&
		code != http.StatusNotModified
}

func parseKnownContentLength(h http.Header) int64 {
	cl := strings.TrimSpace(h.Get("Content-Length"))
	if cl == "" {
		return -1
	}
	n, err := strconv.ParseInt(cl, 10, 64)
	if err != nil || n < 0 {
		return -1
	}
	return n
}

func shouldCompressPluginResponse(code int, h http.Header) (bool, int64) {
	if !isPluginProxyCompressibleStatus(code) {
		return false, -1
	}
	if hasNonIdentityContentEncoding(h) {
		return false, -1
	}
	if hasCacheControlDirective(h.Values("Cache-Control"), "no-transform") {
		return false, -1
	}
	if strings.EqualFold(strings.TrimSpace(h.Get("X-Accel-Buffering")), "no") {
		return false, -1
	}
	if !isPluginProxyCompressibleContentType(h.Get("Content-Type")) {
		return false, -1
	}
	knownLen := parseKnownContentLength(h)
	if knownLen >= 0 && knownLen < pluginProxyMinGzipBytes {
		return false, knownLen
	}
	return true, knownLen
}

func shouldVaryPluginProxyAcceptEncoding(code int, h http.Header, contentLength int64) bool {
	if code == http.StatusNotModified {
		return !hasNonIdentityContentEncoding(h) &&
			!hasCacheControlDirective(h.Values("Cache-Control"), "no-transform") &&
			isPluginProxyCompressibleContentType(h.Get("Content-Type"))
	}
	ok, knownLen := shouldCompressPluginResponse(code, h)
	if !ok {
		return false
	}
	if knownLen < 0 && contentLength >= 0 && contentLength < pluginProxyMinGzipBytes {
		return false
	}
	return true
}

type pluginProxyGzipState uint8

const (
	pluginProxyGzipPending pluginProxyGzipState = iota
	pluginProxyGzipBuffering
	pluginProxyGzipActive
	pluginProxyGzipPassthrough
)

type pluginProxyGzipResponseWriter struct {
	w      http.ResponseWriter
	state  pluginProxyGzipState
	status int
	buf    []byte
	zw     *gzip.Writer
}

func newPluginProxyGzipResponseWriter(w http.ResponseWriter) *pluginProxyGzipResponseWriter {
	return &pluginProxyGzipResponseWriter{w: w}
}

func (g *pluginProxyGzipResponseWriter) Header() http.Header {
	return g.w.Header()
}

func (g *pluginProxyGzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.w
}

func (g *pluginProxyGzipResponseWriter) WriteHeader(code int) {
	if g.state != pluginProxyGzipPending {
		return
	}
	if code >= 100 && code < 200 {
		if code == http.StatusSwitchingProtocols {
			g.state = pluginProxyGzipPassthrough
		}
		g.w.WriteHeader(code)
		return
	}
	g.status = code
	eligible, knownLen := shouldCompressPluginResponse(code, g.w.Header())
	if !eligible {
		g.state = pluginProxyGzipPassthrough
		g.w.WriteHeader(code)
		return
	}
	if knownLen >= pluginProxyMinGzipBytes {
		g.startGzip()
		return
	}
	// Unknown Content-Length: defer header commit until either enough bytes
	// arrive for gzip or an early Flush/Close signals a small or streaming body.
	g.state = pluginProxyGzipBuffering
}

func (g *pluginProxyGzipResponseWriter) startGzip() {
	h := g.w.Header()
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	ensureVaryAcceptEncoding(h)
	g.w.WriteHeader(g.status)
	zw := pluginProxyGzipWriterPool.Get().(*gzip.Writer)
	zw.Reset(g.w)
	g.zw = zw
	g.state = pluginProxyGzipActive
}

func (g *pluginProxyGzipResponseWriter) commitPassthrough() error {
	buffered := g.buf
	g.buf = nil
	g.state = pluginProxyGzipPassthrough
	g.w.WriteHeader(g.status)
	if len(buffered) > 0 {
		_, err := g.w.Write(buffered)
		return err
	}
	return nil
}

func (g *pluginProxyGzipResponseWriter) Write(p []byte) (int, error) {
	if g.state == pluginProxyGzipPending {
		g.WriteHeader(http.StatusOK)
	}
	switch g.state {
	case pluginProxyGzipPassthrough:
		return g.w.Write(p)
	case pluginProxyGzipActive:
		return g.zw.Write(p)
	case pluginProxyGzipBuffering:
		if len(p) == 0 {
			return 0, nil
		}
		if len(g.buf)+len(p) >= pluginProxyMinGzipBytes {
			buffered := g.buf
			g.buf = nil
			g.startGzip()
			if len(buffered) > 0 {
				if _, err := g.zw.Write(buffered); err != nil {
					return 0, err
				}
			}
			return g.zw.Write(p)
		}
		g.buf = append(g.buf, p...)
		return len(p), nil
	default:
		return g.w.Write(p)
	}
}

func (g *pluginProxyGzipResponseWriter) Flush() {
	switch g.state {
	case pluginProxyGzipPassthrough:
		if f, ok := g.w.(http.Flusher); ok {
			f.Flush()
		}
	case pluginProxyGzipActive:
		if g.zw != nil {
			_ = g.zw.Flush()
		}
		if f, ok := g.w.(http.Flusher); ok {
			f.Flush()
		}
	case pluginProxyGzipBuffering:
		// ReverseProxy's maxLatencyWriter triggers an immediate initial Flush
		// before the first body Read when FlushInterval < 0; wait until at least
		// one chunk arrives so chunked compressible responses can still gzip.
		if len(g.buf) == 0 {
			return
		}
		_ = g.commitPassthrough()
		if f, ok := g.w.(http.Flusher); ok {
			f.Flush()
		}
	}
}

func (g *pluginProxyGzipResponseWriter) Close() error {
	switch g.state {
	case pluginProxyGzipBuffering:
		return g.commitPassthrough()
	case pluginProxyGzipActive:
		zw := g.zw
		g.zw = nil
		g.state = pluginProxyGzipPassthrough
		if zw == nil {
			return nil
		}
		err := zw.Close()
		zw.Reset(io.Discard)
		pluginProxyGzipWriterPool.Put(zw)
		return err
	default:
		return nil
	}
}

// Abort releases pooled resources without emitting a gzip trailer when
// ReverseProxy aborts mid-stream (e.g. panic(http.ErrAbortHandler)).
func (g *pluginProxyGzipResponseWriter) Abort() {
	if g.zw != nil {
		zw := g.zw
		g.zw = nil
		zw.Reset(io.Discard)
		pluginProxyGzipWriterPool.Put(zw)
	}
	g.buf = nil
	g.state = pluginProxyGzipPassthrough
}

type multiCloser []io.Closer

func (mc multiCloser) Close() error {
	var firstErr error
	for _, c := range mc {
		if c == nil {
			continue
		}
		if err := c.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func shouldPrefixPluginPath(val, prefix string) bool {
	if !strings.HasPrefix(val, "/") || strings.HasPrefix(val, "//") {
		return false
	}
	if val == prefix ||
		strings.HasPrefix(val, prefix+"/") ||
		strings.HasPrefix(val, prefix+"?") ||
		strings.HasPrefix(val, prefix+"#") {
		return false
	}
	return true
}

func buildPluginProxyShimScript(prefix string) []byte {
	quoted := strconv.Quote(prefix)
	// Compact inline shim injected right after <head> to transparently prefix
	// root-relative fetch / XHR / EventSource calls while leaving // and already
	// prefixed /plugins/<id>/ paths untouched.
	return []byte(`<script>(function(){var P=` + quoted + `,P1=P+"/";if(window.__calicoPluginProxyPrefix===P)return;window.__calicoPluginProxyPrefix=P;function rw(u){if(typeof u==="string"){if(u.charAt(0)==="/"&&u.charAt(1)!=="/"&&u!==P&&u.indexOf(P1)!==0&&u.indexOf(P+"?")!==0&&u.indexOf(P+"#")!==0)return P+u;if(typeof location!=="undefined"&&location.origin&&u.indexOf(location.origin+"/")===0){var p=u.slice(location.origin.length);if(p!==P&&p.indexOf(P1)!==0&&p.indexOf(P+"?")!==0&&p.indexOf(P+"#")!==0)return location.origin+P+p;}return u;}if(typeof URL!=="undefined"&&u instanceof URL&&typeof location!=="undefined"&&u.origin===location.origin){var q=u.pathname;if(q.charAt(0)==="/"&&q!==P&&q.indexOf(P1)!==0){var n=new URL(u.href);n.pathname=P+q;return n;}}return u;}if(typeof window.fetch==="function"){var f=window.fetch;window.fetch=function(i,o){if(typeof i==="string"||(typeof URL!=="undefined"&&i instanceof URL)){i=rw(i);}else if(typeof Request!=="undefined"&&i instanceof Request){try{var r=new URL(i.url);if(r.origin===location.origin&&r.pathname.charAt(0)==="/"&&r.pathname!==P&&r.pathname.indexOf(P1)!==0){r.pathname=P+r.pathname;i=new Request(r.href,i);}}catch(e){}}return f.call(window,i,o);};}if(typeof XMLHttpRequest!=="undefined"&&XMLHttpRequest.prototype&&XMLHttpRequest.prototype.open){var xo=XMLHttpRequest.prototype.open;XMLHttpRequest.prototype.open=function(){var a=Array.prototype.slice.call(arguments);if(a.length>=2)a[1]=rw(a[1]);return xo.apply(this,a);};}if(typeof window.EventSource==="function"){var E=window.EventSource,W=function(u,c){return c!==undefined?new E(rw(u),c):new E(rw(u));};W.prototype=E.prototype;W.CONNECTING=E.CONNECTING;W.OPEN=E.OPEN;W.CLOSED=E.CLOSED;window.EventSource=W;}})();</script>`)
}

// rewritePluginHTML rewrites root-relative href/src/action attributes on HTML
// tags and injects the lightweight runtime prefix shim right after <head>
// without altering <script>/<style> bodies or <meta> tags.
func rewritePluginHTML(src []byte, prefix string) []byte {
	var out bytes.Buffer
	out.Grow(len(src) + 1200)

	headEndPos := -1
	htmlEndPos := -1
	doctypeEndPos := -1

	i := 0
	for i < len(src) {
		rel := bytes.IndexByte(src[i:], '<')
		if rel < 0 {
			out.Write(src[i:])
			break
		}
		out.Write(src[i : i+rel])
		i += rel

		// HTML comment: <!-- ... -->
		if bytes.HasPrefix(src[i:], []byte("<!--")) {
			end := bytes.Index(src[i+4:], []byte("-->"))
			if end < 0 {
				out.Write(src[i:])
				break
			}
			out.Write(src[i : i+4+end+3])
			i += 4 + end + 3
			continue
		}

		// Declaration / DOCTYPE: <! ... >
		if i+1 < len(src) && src[i+1] == '!' {
			end := bytes.IndexByte(src[i+2:], '>')
			if end < 0 {
				out.Write(src[i:])
				break
			}
			decl := src[i : i+2+end+1]
			out.Write(decl)
			if doctypeEndPos < 0 && len(decl) >= 9 && strings.EqualFold(string(decl[:9]), "<!doctype") {
				doctypeEndPos = out.Len()
			}
			i += 2 + end + 1
			continue
		}

		// Processing instruction / closing tag: <? ... > or </ ... >
		if i+1 < len(src) && (src[i+1] == '?' || src[i+1] == '/') {
			end := bytes.IndexByte(src[i+2:], '>')
			if end < 0 {
				out.Write(src[i:])
				break
			}
			out.Write(src[i : i+2+end+1])
			i += 2 + end + 1
			continue
		}

		// Stray '<' not starting an HTML tag name.
		if i+1 >= len(src) || !isHTMLAlpha(src[i+1]) {
			out.WriteByte('<')
			i++
			continue
		}

		// Parse opening tag name.
		nameStart := i + 1
		nameEnd := nameStart
		for nameEnd < len(src) && isHTMLTagNameChar(src[nameEnd]) {
			nameEnd++
		}
		tagName := strings.ToLower(string(src[nameStart:nameEnd]))

		tagEnd := findHTMLTagEnd(src, nameEnd)
		if tagEnd < 0 {
			out.Write(src[i:])
			break
		}
		tagBytes := src[i : tagEnd+1]
		selfClosing := len(tagBytes) >= 2 && tagBytes[len(tagBytes)-2] == '/'

		rewriteHTMLTagAttrs(&out, tagBytes, nameEnd-i, prefix)
		if headEndPos < 0 && tagName == "head" && !selfClosing {
			headEndPos = out.Len()
		} else if htmlEndPos < 0 && tagName == "html" && !selfClosing {
			htmlEndPos = out.Len()
		}
		i = tagEnd + 1

		// Copy <script> and <style> bodies verbatim without rewriting JS/CSS literals.
		if !selfClosing && (tagName == "script" || tagName == "style") {
			closeIdx := findRawTextCloseTag(src, i, tagName)
			if closeIdx < 0 {
				out.Write(src[i:])
				break
			}
			out.Write(src[i:closeIdx])
			i = closeIdx
		}
	}

	body := out.Bytes()
	shim := buildPluginProxyShimScript(prefix)
	insertAt := 0
	switch {
	case headEndPos >= 0:
		insertAt = headEndPos
	case htmlEndPos >= 0:
		insertAt = htmlEndPos
	case doctypeEndPos >= 0:
		insertAt = doctypeEndPos
	}
	res := make([]byte, 0, len(body)+len(shim))
	res = append(res, body[:insertAt]...)
	res = append(res, shim...)
	res = append(res, body[insertAt:]...)
	return res
}

func isHTMLAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isHTMLTagNameChar(b byte) bool {
	return isHTMLAlpha(b) || (b >= '0' && b <= '9') || b == '-' || b == ':'
}

func isHTMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f'
}

func findHTMLTagEnd(src []byte, pos int) int {
	var quote byte
	for j := pos; j < len(src); j++ {
		c := src[j]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '>' {
			return j
		}
	}
	return -1
}

func findRawTextCloseTag(src []byte, start int, tagName string) int {
	closePrefix := "</" + tagName
	n := len(closePrefix)
	for j := start; j+n <= len(src); j++ {
		if src[j] != '<' || src[j+1] != '/' {
			continue
		}
		if !strings.EqualFold(string(src[j:j+n]), closePrefix) {
			continue
		}
		if j+n == len(src) {
			return j
		}
		next := src[j+n]
		if next == '>' || next == '/' || isHTMLSpace(next) {
			return j
		}
	}
	return -1
}

func isRewriteableURLAttr(lowerName string) bool {
	switch lowerName {
	case "href", "src", "action", "formaction":
		return true
	default:
		return false
	}
}

func rewriteHTMLTagAttrs(out *bytes.Buffer, tag []byte, pos int, prefix string) {
	out.Write(tag[:pos])
	n := len(tag)
	for pos < n {
		// Copy whitespace and closing delimiters verbatim.
		wsStart := pos
		for pos < n && isHTMLSpace(tag[pos]) {
			pos++
		}
		out.Write(tag[wsStart:pos])
		if pos >= n {
			break
		}
		if tag[pos] == '>' || tag[pos] == '/' {
			out.Write(tag[pos:])
			break
		}

		// Read attribute name.
		nameStart := pos
		for pos < n && !isHTMLSpace(tag[pos]) && tag[pos] != '=' && tag[pos] != '>' && tag[pos] != '/' {
			pos++
		}
		attrName := strings.ToLower(string(tag[nameStart:pos]))
		out.Write(tag[nameStart:pos])

		// Check for '='.
		eqStart := pos
		for pos < n && isHTMLSpace(tag[pos]) {
			pos++
		}
		if pos >= n || tag[pos] != '=' {
			out.Write(tag[eqStart:pos])
			continue
		}
		pos++ // consume '='
		for pos < n && isHTMLSpace(tag[pos]) {
			pos++
		}
		out.Write(tag[eqStart:pos])
		if pos >= n {
			break
		}

		// Quoted attribute value.
		if tag[pos] == '"' || tag[pos] == '\'' {
			q := tag[pos]
			out.WriteByte(q)
			pos++
			valStart := pos
			for pos < n && tag[pos] != q {
				pos++
			}
			val := string(tag[valStart:pos])
			if isRewriteableURLAttr(attrName) && shouldPrefixPluginPath(val, prefix) {
				out.WriteString(prefix)
			}
			out.Write(tag[valStart:pos])
			if pos < n && tag[pos] == q {
				out.WriteByte(q)
				pos++
			}
			continue
		}

		// Unquoted attribute value.
		valStart := pos
		for pos < n && !isHTMLSpace(tag[pos]) && tag[pos] != '>' {
			if tag[pos] == '/' && pos+1 < n && tag[pos+1] == '>' {
				break
			}
			pos++
		}
		val := string(tag[valStart:pos])
		if isRewriteableURLAttr(attrName) && shouldPrefixPluginPath(val, prefix) {
			out.WriteString(prefix)
		}
		out.Write(tag[valStart:pos])
	}
}

func isUpstreamUnavailableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return true
	}
	return false
}

func renderPluginProxyErrorHTML(id string, status int) string {
	title := "Plugin Unavailable"
	desc := "The local plugin web service is not running or could not be reached."
	if status == http.StatusBadGateway {
		title = "Plugin Bad Gateway"
		desc = "The local plugin returned an invalid upstream response."
	}
	safeID := html.EscapeString(id)
	return `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` + title + `</title><style>body{font-family:-apple-system,BlinkMacSystemFont,Segoe UI,Roboto,sans-serif;margin:0;padding:48px 20px;background:#faf9f6;color:#222}main{max-width:460px;margin:0 auto;padding:24px;border:1px solid #e5e2db;border-radius:12px;background:#fff}h1{font-size:18px;margin:0 0 8px}p{font-size:14px;line-height:1.5;color:#555;margin:0 0 12px}code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;background:#f3f1ec;padding:2px 6px;border-radius:4px}a{color:#2563eb;text-decoration:none}a:hover{text-decoration:underline}</style></head><body><main><h1>` + title + ` (` + strconv.Itoa(status) + `)</h1><p>Plugin <code>` + safeID + `</code>: ` + desc + `</p><p>Start or check the plugin in Calico Hub, then reload this page.</p><p><a href="/?native=1">Open native Calico Hub</a></p></main></body></html>`
}

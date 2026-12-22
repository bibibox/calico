package calico

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// isNonExternalIP reports whether ip is unsuitable for cross-device links
// (loopback, unspecified, link-local, multicast, broadcast, RFC 1122 0/8, or
// RFC 2544 198.18/15 local fake-IP TUN ranges).
func isNonExternalIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 0 || ip4.Equal(net.IPv4bcast) {
			return true
		}
		// RFC 2544 benchmark / local proxy fake-IP TUN range (198.18.0.0/15).
		if ip4[0] == 198 && ip4[1]&0xfe == 18 {
			return true
		}
	}
	return false
}

// isExternalHostname reports whether host (already stripped of port and IPv6
// brackets) can be reached from another device (e.g. a phone or laptop over
// LAN/VPN/reverse proxy).
func isExternalHostname(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" || strings.Contains(h, "%") {
		return false
	}
	lower := strings.ToLower(strings.TrimSuffix(h, "."))
	if lower == "" || lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		return !isNonExternalIP(ip)
	}
	return true
}

func parseHTTPBaseURL(raw string, allowBareHost bool) (*url.URL, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 512 {
		return nil, false
	}
	if allowBareHost && !strings.Contains(s, "://") {
		if strings.ContainsAny(s, " \t\r\n") {
			return nil, false
		}
		if ip := net.ParseIP(s); ip != nil {
			if ip.To4() == nil {
				s = "http://[" + ip.String() + "]"
			} else {
				s = "http://" + ip.String()
			}
		} else {
			hostPart := s
			if idx := strings.IndexAny(s, "/?#"); idx >= 0 {
				hostPart = s[:idx]
			}
			if strings.Contains(hostPart, ":") {
				_, p, err := net.SplitHostPort(hostPart)
				if err != nil || p == "" {
					return nil, false
				}
				for i := 0; i < len(p); i++ {
					if p[i] < '0' || p[i] > '9' {
						return nil, false
					}
				}
			}
			s = "http://" + s
		}
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, false
	}
	host := u.Hostname()
	if host == "" || strings.Contains(host, "%") {
		return nil, false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, false
		}
	}
	if strings.HasPrefix(u.Host, "[") {
		ip := net.ParseIP(host)
		if ip == nil || ip.To4() != nil {
			return nil, false
		}
	} else if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		return nil, false
	}
	return u, true
}

func normalizeParsedBaseURL(u *url.URL) string {
	cp := *u
	if cp.Path == "/" {
		cp.Path = ""
	} else {
		cp.Path = strings.TrimRight(cp.Path, "/")
	}
	cp.RawPath = ""
	return cp.String()
}

func externalWebBaseURL(raw string, allowBareHost bool) (string, bool) {
	u, ok := parseHTTPBaseURL(raw, allowBareHost)
	if !ok || !isExternalHostname(u.Hostname()) {
		return "", false
	}
	return normalizeParsedBaseURL(u), true
}

func isExternalWebBaseURL(raw string) bool {
	_, ok := externalWebBaseURL(raw, false)
	return ok
}

// buildCalicoJumpURL turns a resolved base URL (which may include a reverse
// proxy path prefix or query parameters) into an external-browser Feishu/Lark
// jump URL targeting #/calico.
func buildCalicoJumpURL(base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	u, ok := parseHTTPBaseURL(base, false)
	if !ok {
		return larkJumpURL(strings.TrimRight(base, "/") + "/#/calico")
	}
	if u.Path == "" {
		u.Path = "/"
	} else if !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	if u.Fragment == "" {
		u.Fragment = "/calico"
	}
	return larkJumpURL(u.String())
}

func firstExternalAddress(addrs []string) string {
	for _, a := range addrs {
		if norm, ok := externalWebBaseURL(a, false); ok {
			return norm
		}
	}
	return ""
}

// resolveExternalWebBaseURL resolves the best HTTP(S) base URL for cross-device
// open links (such as Feishu/Lark card "Open Calico" buttons).
//
// Resolution priority:
//  1. Explicit non-loopback URL configured via -url / CALICO_URL (publicURLs),
//     preserving scheme, host, port, and any reverse-proxy subpath.
//  2. Non-loopback browser origin last reported to /api/super/seen (seenURL).
//  3. Non-loopback caller-supplied fallbackBaseURL (e.g. peer handshake host).
//  4. Auto-detected reachable non-loopback address of the Hub's listener when
//     port > 0:
//     - If listenIP is strictly loopback (127.0.0.1 / ::1), the socket only
//     accepts loopback traffic so host LAN IPs would fail with connection
//     refused; return "" instead of fabricating an unreachable address or
//     leaking 127.0.0.1.
//     - If listenIP is a specific non-loopback routable IP (e.g. 10.1.2.3),
//     advertise that exact bound IP with the actual listening port.
//     - If listenIP is wildcard (nil / 0.0.0.0 / ::), pick the best non-loopback
//     interface address (preferring private IPv4 10/8, 192.168/16, 172.16/12,
//     then CGNAT 100.64/10, public IPv4, then IPv6 when dual-stack; excluding
//     loopback, link-local 169.254/16 and fe80::/10, down interfaces, and
//     container/VM virtual bridges), preserving the actual listening port and
//     any explicit subpath from a loopback/unspecified publicURL entry.
//  5. Returns "" when no externally reachable URL exists.
func resolveExternalWebBaseURL(publicURLs []string, seenURL, fallbackBaseURL string, listenIP net.IP, port int, ifaces []lanIface) string {
	var preservedPath string
	var preservedQuery string

	// 1. Explicit -url / CALICO_URL strictly wins whenever externally reachable.
	for _, raw := range publicURLs {
		u, ok := parseHTTPBaseURL(raw, true)
		if !ok {
			continue
		}
		if isExternalHostname(u.Hostname()) {
			return normalizeParsedBaseURL(u)
		}
		if preservedPath == "" {
			p := strings.TrimRight(u.Path, "/")
			if p != "" && p != "/" {
				preservedPath = p
				preservedQuery = u.RawQuery
			}
		}
	}

	// 2. Non-loopback browser origin from /api/super/seen.
	if norm, ok := externalWebBaseURL(seenURL, false); ok {
		return norm
	}

	// 3. Non-loopback caller-supplied fallback.
	if norm, ok := externalWebBaseURL(fallbackBaseURL, false); ok {
		return norm
	}

	// 4. Auto-detect reachable non-loopback address of the Hub's actual listener.
	if port <= 0 {
		return ""
	}
	portStr := strconv.Itoa(port)
	var detected string
	switch {
	case listenIP != nil && !listenIP.IsUnspecified():
		// Strictly loopback-bound (e.g. -addr 127.0.0.1:7788 or [::1]:7788)
		// with no external -url or reverse proxy: LAN IPs cannot reach this
		// socket and loopback URLs cannot open on remote devices.
		if isNonExternalIP(listenIP) {
			return ""
		}
		detected = "http://" + net.JoinHostPort(listenIP.String(), portStr)
	case listenIP != nil && listenIP.IsUnspecified() && listenIP.To4() != nil:
		// Strictly IPv4 wildcard (0.0.0.0): scan IPv4 only.
		detected = firstExternalAddress(lanAddressesFiltered(port, nil, ifaces, false))
	default:
		// Dual-stack wildcard (:: or unset): prefer IPv4, fall back to routable IPv6.
		detected = firstExternalAddress(lanAddressesFiltered(port, nil, ifaces, true))
	}
	if detected == "" {
		return ""
	}
	if preservedPath != "" {
		detected += preservedPath
		if preservedQuery != "" {
			detected += "?" + preservedQuery
		}
	}
	return detected
}

func (s *Server) externalWebBaseURL(seenURL, fallbackBaseURL string) string {
	if s == nil {
		return resolveExternalWebBaseURL(nil, seenURL, fallbackBaseURL, nil, 0, nil)
	}
	var ifaces []lanIface
	// Only probe OS interfaces if explicit/seen/fallback URLs didn't already resolve
	// and the listener is wildcard on a known port.
	if s.port > 0 && (s.listenIP == nil || s.listenIP.IsUnspecified()) {
		if base := resolveExternalWebBaseURL(s.publicURLs, seenURL, fallbackBaseURL, nil, 0, nil); base != "" {
			return base
		}
		ifaces = s.detectedLanIfaces()
	}
	return resolveExternalWebBaseURL(s.publicURLs, seenURL, fallbackBaseURL, s.listenIP, s.port, ifaces)
}

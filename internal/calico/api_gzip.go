package calico

import (
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
)

const (
	apiMinGzipBytes = 256
	apiGzipLevel    = gzip.DefaultCompression
)

var apiGzipWriterPool = sync.Pool{
	New: func() any {
		zw, err := gzip.NewWriterLevel(io.Discard, apiGzipLevel)
		if err != nil {
			return gzip.NewWriter(io.Discard)
		}
		return zw
	},
}

func isAPICompressibleContentType(ct string) (compressible bool, isSSE bool) {
	ct = strings.TrimSpace(ct)
	if ct == "" {
		return false, false
	}
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil {
		base, _, _ := strings.Cut(ct, ";")
		mt = strings.ToLower(strings.TrimSpace(base))
	}
	if mt == "" {
		return false, false
	}
	if mt == "text/event-stream" {
		return true, true
	}
	switch mt {
	case "application/x-ndjson",
		"application/ndjson",
		"application/jsonl",
		"application/json-seq",
		"application/stream+json":
		return false, false
	}
	if strings.HasPrefix(mt, "text/") {
		return true, false
	}
	switch mt {
	case "application/json",
		"application/javascript",
		"application/x-javascript",
		"application/ecmascript",
		"application/xml",
		"image/svg+xml":
		return true, false
	}
	if strings.HasPrefix(mt, "application/") && (strings.HasSuffix(mt, "+json") || strings.HasSuffix(mt, "+xml")) {
		return true, false
	}
	return false, false
}

// weakenStrongETag turns a strong ETag ("abc") into a weak ETag (W/"abc")
// before applying Content-Encoding: gzip, matching RFC 9110 §8.8.3.
func weakenStrongETag(h http.Header) {
	tag := strings.TrimSpace(h.Get("ETag"))
	if tag != "" && strings.HasPrefix(tag, `"`) && !strings.HasPrefix(tag, `W/`) {
		h.Set("ETag", "W/"+tag)
	}
}

type apiGzipState uint8

const (
	apiGzipPending apiGzipState = iota
	apiGzipBuffering
	apiGzipActive
	apiGzipPassthrough
)

type apiGzipResponseWriter struct {
	w      http.ResponseWriter
	state  apiGzipState
	status int
	isSSE  bool
	buf    []byte
	zw     *gzip.Writer
}

func newAPIGzipResponseWriter(w http.ResponseWriter) *apiGzipResponseWriter {
	return &apiGzipResponseWriter{w: w}
}

func (g *apiGzipResponseWriter) Header() http.Header {
	return g.w.Header()
}

func (g *apiGzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.w
}

func (g *apiGzipResponseWriter) WriteHeader(code int) {
	if g.state != apiGzipPending {
		return
	}
	if code >= 100 && code < 200 {
		if code == http.StatusSwitchingProtocols {
			g.state = apiGzipPassthrough
		}
		g.w.WriteHeader(code)
		return
	}
	g.status = code
	h := g.w.Header()
	if code == http.StatusNotModified {
		ensureVaryAcceptEncoding(h)
		g.state = apiGzipPassthrough
		g.w.WriteHeader(code)
		return
	}
	if !isPluginProxyCompressibleStatus(code) ||
		hasNonIdentityContentEncoding(h) ||
		hasCacheControlDirective(h.Values("Cache-Control"), "no-transform") {
		g.state = apiGzipPassthrough
		g.w.WriteHeader(code)
		return
	}
	compressible, isSSE := isAPICompressibleContentType(h.Get("Content-Type"))
	if !compressible {
		g.state = apiGzipPassthrough
		g.w.WriteHeader(code)
		return
	}
	if isSSE {
		g.isSSE = true
		g.startGzip()
		return
	}
	if strings.EqualFold(strings.TrimSpace(h.Get("X-Accel-Buffering")), "no") {
		g.state = apiGzipPassthrough
		g.w.WriteHeader(code)
		return
	}
	knownLen := parseKnownContentLength(h)
	if knownLen >= 0 && knownLen < apiMinGzipBytes {
		g.state = apiGzipPassthrough
		g.w.WriteHeader(code)
		return
	}
	if knownLen >= apiMinGzipBytes {
		g.startGzip()
		return
	}
	g.state = apiGzipBuffering
}

func (g *apiGzipResponseWriter) startGzip() {
	h := g.w.Header()
	h.Del("Content-Length")
	weakenStrongETag(h)
	h.Set("Content-Encoding", "gzip")
	ensureVaryAcceptEncoding(h)
	g.w.WriteHeader(g.status)
	zw := apiGzipWriterPool.Get().(*gzip.Writer)
	zw.Reset(g.w)
	g.zw = zw
	g.state = apiGzipActive
}

func (g *apiGzipResponseWriter) commitPassthrough() error {
	buffered := g.buf
	g.buf = nil
	g.state = apiGzipPassthrough
	ensureVaryAcceptEncoding(g.w.Header())
	g.w.WriteHeader(g.status)
	if len(buffered) > 0 {
		_, err := g.w.Write(buffered)
		return err
	}
	return nil
}

func (g *apiGzipResponseWriter) Write(p []byte) (int, error) {
	if g.state == apiGzipPending {
		g.WriteHeader(http.StatusOK)
	}
	switch g.state {
	case apiGzipPassthrough:
		return g.w.Write(p)
	case apiGzipActive:
		return g.zw.Write(p)
	case apiGzipBuffering:
		if len(p) == 0 {
			return 0, nil
		}
		if len(g.buf)+len(p) >= apiMinGzipBytes {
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

func (g *apiGzipResponseWriter) Flush() {
	switch g.state {
	case apiGzipBuffering:
		_ = g.commitPassthrough()
	case apiGzipActive:
		if g.zw != nil {
			_ = g.zw.Flush()
		}
	}
	if f, ok := g.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *apiGzipResponseWriter) Close() {
	switch g.state {
	case apiGzipBuffering:
		_ = g.commitPassthrough()
	case apiGzipActive:
		if g.zw != nil {
			_ = g.zw.Close()
			g.zw.Reset(io.Discard)
			apiGzipWriterPool.Put(g.zw)
			g.zw = nil
		}
		g.state = apiGzipPassthrough
	}
}

func (g *apiGzipResponseWriter) Abort() {
	g.buf = nil
	if g.zw != nil {
		g.zw.Reset(io.Discard)
		apiGzipWriterPool.Put(g.zw)
		g.zw = nil
	}
	g.state = apiGzipPassthrough
}

// apiGzip transparently compresses eligible /api/* responses (JSON, text, and
// SSE streams) when the client advertises Accept-Encoding: gzip. Static files
// (handled by Server.static), plugin reverse-proxy paths (/plugins/*), HEAD,
// Range, and protocol-upgrade requests pass through unmodified.
func apiGzip(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") ||
			r.URL.Path == "/api/node/connect" ||
			r.Method == http.MethodHead ||
			strings.TrimSpace(r.Header.Get("Upgrade")) != "" ||
			r.Header.Get("Range") != "" ||
			r.Header.Get("If-Range") != "" ||
			!acceptsGzip(r) {
			h.ServeHTTP(w, r)
			return
		}
		gw := newAPIGzipResponseWriter(w)
		completed := false
		defer func() {
			if !completed {
				gw.Abort()
				return
			}
			gw.Close()
		}()
		h.ServeHTTP(gw, r)
		completed = true
	})
}

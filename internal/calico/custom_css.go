package calico

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
)

const (
	customCSSFileName = "custom.css"
	maxCustomCSSBytes = 1 << 20 // 1 MiB
)

// hasCustomCSS: whether there is a stylesheet for index.html to link, which the first paint then waits for.
func (s *Server) hasCustomCSS() bool {
	dir := s.calicoDataDir()
	if dir == "" {
		return false
	}
	fi, err := os.Stat(filepath.Join(dir, customCSSFileName))
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

// customCSS serves the optional user stylesheet from <dataDir>/custom.css
// (default ~/.calico/custom.css). Missing files return 200 with an empty CSS
// body so unconfigured browsers stay free of 404 console errors; Cache-Control
// is always no-store so edits apply on page reload without restarting the hub.
func (s *Server) customCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	dir := s.calicoDataDir()
	if dir == "" {
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusOK)
		return
	}

	p := filepath.Join(dir, customCSSFileName)
	fi, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if !fi.Mode().IsRegular() {
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusOK)
		return
	}
	if fi.Size() > maxCustomCSSBytes {
		writeCustomCSSTooLarge(w, r)
		return
	}

	f, err := os.Open(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer f.Close()

	if fi2, err := f.Stat(); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	} else if !fi2.Mode().IsRegular() {
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusOK)
		return
	} else if fi2.Size() > maxCustomCSSBytes {
		writeCustomCSSTooLarge(w, r)
		return
	}

	data, err := io.ReadAll(io.LimitReader(f, maxCustomCSSBytes+1))
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if len(data) > maxCustomCSSBytes {
		writeCustomCSSTooLarge(w, r)
		return
	}

	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead && len(data) > 0 {
		_, _ = w.Write(data)
	}
}

func writeCustomCSSTooLarge(w http.ResponseWriter, r *http.Request) {
	const msg = "/* custom.css exceeds 1 MiB limit */\n"
	w.Header().Set("Content-Length", strconv.Itoa(len(msg)))
	w.WriteHeader(http.StatusRequestEntityTooLarge)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, msg)
	}
}

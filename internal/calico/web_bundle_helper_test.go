package calico

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/bibibox/calico/web"
)

// readWebBundleFile reads a repository file for tests, assembling modular
// web/js/*.js or web/css/*.css on demand whenever p targets web/app.js,
// web/app-panels.js, or web/app.css.
func readWebBundleFile(p string) ([]byte, error) {
	norm := filepath.ToSlash(filepath.Clean(p))
	switch {
	case norm == "web/app.js" || strings.HasSuffix(norm, "/web/app.js"):
		return web.AssembleAppJS(os.DirFS(filepath.Dir(p)))
	case norm == "web/app-panels.js" || strings.HasSuffix(norm, "/web/app-panels.js"):
		return web.AssembleAppPanelsJS(os.DirFS(filepath.Dir(p)))
	case norm == "web/app-thread.js" || strings.HasSuffix(norm, "/web/app-thread.js"):
		return web.AssembleAppThreadJS(os.DirFS(filepath.Dir(p)))
	case norm == "web/app-worker.js" || strings.HasSuffix(norm, "/web/app-worker.js"):
		return web.AssembleAppWorkerJS(os.DirFS(filepath.Dir(p)))
	case norm == "web/app-viewer.js" || strings.HasSuffix(norm, "/web/app-viewer.js"):
		return web.AssembleAppViewerJS(os.DirFS(filepath.Dir(p)))
	case norm == "web/app.css" || strings.HasSuffix(norm, "/web/app.css"):
		return web.AssembleAppCSS(os.DirFS(filepath.Dir(p)))
	default:
		return os.ReadFile(p)
	}
}

// readWebAllAppJS reads both app.js and lazy app-panels.js from either web/ or
// docs/demo/ so static source contract tests cover both chunks without forcing
// panels back into the first-screen bundle.
func readWebAllAppJS(dir string) ([]byte, error) {
	core, err := readWebBundleFile(filepath.Join(dir, "app.js"))
	if err != nil {
		return nil, err
	}
	panels, err := readWebBundleFile(filepath.Join(dir, "app-panels.js"))
	if err != nil {
		return nil, err
	}
	thread, err := readWebBundleFile(filepath.Join(dir, "app-thread.js"))
	if err != nil {
		return nil, err
	}
	worker, err := readWebBundleFile(filepath.Join(dir, "app-worker.js"))
	if err != nil {
		return nil, err
	}
	viewer, err := readWebBundleFile(filepath.Join(dir, "app-viewer.js"))
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(core)+1+len(panels)+1+len(thread)+1+len(worker)+1+len(viewer))
	out = append(out, core...)
	out = append(out, '\n')
	out = append(out, panels...)
	out = append(out, '\n')
	out = append(out, thread...)
	out = append(out, '\n')
	out = append(out, worker...)
	out = append(out, '\n')
	out = append(out, viewer...)
	return out, nil
}

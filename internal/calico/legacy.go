package calico

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/bibibox/calico/web"
)

// Use one historical namespace for existing data and pre-upgrade sessions.
const (
	legacyName      = web.LegacyName
	legacyDreamName = legacyName + "-dream"
	legacyDirName   = "." + legacyName
)

// checkDataDir refuses a data directory that is relative or that lies inside
// the pre-rename home directory.
func checkDataDir(dir string) error {
	base, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if !filepath.IsAbs(dir) || isPathWithinRoot(dir, filepath.Join(base, legacyDirName)) {
		return fmt.Errorf("CALICO_HOME must be an absolute path outside ~/%s", legacyDirName)
	}
	return nil
}

// currentHubSystemName returns the current name for a Hub-local Router or
// Dream session that herdr still reports under its pre-rename name, so a
// session that was running during the upgrade is adopted rather than started
// a second time. Other names and remote panes are returned unchanged.
func currentHubSystemName(name, pane string) string {
	if !isHubLocalPane(pane) {
		return name
	}
	switch name {
	case legacyName:
		return routerName
	case legacyDreamName:
		return dreamName
	}
	return name
}

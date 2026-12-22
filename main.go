// Calico — a quiet web console and super-agent for coding agents in herdr.
package main

import (
	"runtime/debug"

	"github.com/bibibox/calico/internal/calico"
)

// version is set for releases (-ldflags "-X main.version=vX.Y.Z"). Source
// builds report dev-<commit>, which never takes part in release updates.
var version string

func main() {
	if version == "" {
		version = "dev"
		if bi, ok := debug.ReadBuildInfo(); ok {
			for _, s := range bi.Settings {
				if s.Key == "vcs.revision" && len(s.Value) >= 7 {
					version = "dev-" + s.Value[:7]
				}
			}
		}
	}
	calico.Main(version)
}

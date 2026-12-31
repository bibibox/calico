package calico

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bibibox/calico/internal/gitforge"
)

// forgeIntegration is a code host among the integrations.
type forgeIntegration struct{ *gitforge.Adapter }

func newForgeIntegration(m *IntegrationManager, p gitforge.Provider) forgeIntegration {
	return forgeIntegration{gitforge.New(forgeHost{m}, p)}
}

func (f forgeIntegration) Run(ctx context.Context, cfg IntegrationConfig, sink EventSink) error {
	return f.Adapter.Run(ctx, cfg, sink)
}

type forgeHost struct{ *IntegrationManager }

func (h forgeHost) Redact(msg string) string           { return h.redact(msg) }
func (h forgeHost) RecordActivity(kind string)         { h.recordActivity(kind) }
func (h forgeHost) Subscribers(thread string) []string { return h.sp.activeThreadSubscribers(thread) }
func (h forgeHost) CLI() string                        { return h.sp.cliBin() }

// thisComputer runs a code host's commands in a process group of their own, without the Hub's secrets.
var thisComputer = gitforge.Computer{
	Prepare: func(cmd *exec.Cmd) {
		cmd.Dir = darwinSafeSubprocessDir("")
		cmd.Env = sanitizePluginBaseEnv(os.Environ())
		configureCLIProcGroup(cmd)
	},
	Show: func(path string) string {
		home, _ := os.UserHomeDir()
		return displayPathInHome(home, path)
	},
}

// DiscoverCLIProviders scans <calicoDir>/plugins/<id>/plugin.json (authoritative)
// and <calicoDir>/providers/*.json (legacy) and returns all valid CLIProvider
// instances. Missing directories or malformed files are ignored with a log line
// so a bad user plugin never prevents Calico from starting.
func DiscoverCLIProviders(calicoDir string) []*gitforge.CLIProvider {
	seen := map[string]bool{feishuKind: true, gitforge.GitHubKind: true}
	seenSource := map[string]string{}
	var out []*gitforge.CLIProvider
	plugProvs, disabledIDs := discoverPluginCLIProviders(calicoDir)
	for id := range disabledIDs {
		seen[id] = true
	}
	for _, p := range plugProvs {
		if seen[p.Name()] {
			log.Printf("skip duplicate plugin provider kind %q", p.Name())
			continue
		}
		seen[p.Name()] = true
		seenSource[p.Name()] = p.Source()
		out = append(out, p)
	}
	for _, p := range discoverLegacyCLIProviders(calicoDir) {
		if seen[p.Name()] {
			if disabledIDs[p.Name()] || sameLocalPluginFile(seenSource[p.Name()], p.Source()) {
				continue
			}
			log.Printf("skip duplicate legacy provider kind %q from %s (shadowed by plugins/)", p.Name(), p.Source())
			continue
		}
		seen[p.Name()] = true
		out = append(out, p)
	}
	return out
}

func discoverLegacyCLIProviders(calicoDir string) []*gitforge.CLIProvider {
	dir := filepath.Join(calicoDir, "providers")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	seen := map[string]bool{feishuKind: true, gitforge.GitHubKind: true}
	var out []*gitforge.CLIProvider
	for _, ent := range entries {
		if ent.IsDir() || strings.HasPrefix(ent.Name(), ".") || !strings.HasSuffix(strings.ToLower(ent.Name()), ".json") {
			continue
		}
		full := filepath.Join(dir, ent.Name())
		p, err := gitforge.LoadCLIProvider(full, thisComputer)
		if err != nil {
			log.Printf("skip provider %s: %v", full, err)
			continue
		}
		if seen[p.Name()] {
			log.Printf("skip duplicate provider kind %q from %s", p.Name(), full)
			continue
		}
		seen[p.Name()] = true
		out = append(out, p)
	}
	return out
}

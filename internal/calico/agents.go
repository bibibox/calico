package calico

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Which agents a computer has installed, by herdr kind. Each node detects its
// own and says so when it connects (X-Calico-Agents); the hub detects its own.
// Starting an agent checks again where it runs, so a stale list only greys
// out the wrong choices in the UI, it never starts a pane for nothing.

var agentKinds = []string{"claude", "codex", "agy", "doubao", "cursor", "pi", "omp", windowsCodexKind}

var agentNames = map[string]string{
	"claude":         "Claude Code",
	"codex":          "Codex",
	"agy":            "Antigravity",
	"doubao":         "Doubao",
	"cursor":         "Cursor",
	"pi":             "Pi",
	"omp":            "Oh My Pi",
	windowsCodexKind: "Windows Codex",
}

// agentBins maps a herdr kind to its CLI executable when the binary name
// differs from the kind name (avoids matching generic `agent` binaries).
var agentBins = map[string]string{
	"cursor":         "cursor-agent",
	windowsCodexKind: "codex.exe",
}

func binForKind(kind string) string {
	if b := agentBins[kind]; b != "" {
		return b
	}
	return kind
}

func detectAgents(home string) []string {
	out := []string{}
	for _, k := range agentKinds {
		if k == windowsCodexKind {
			if _, err := findWindowsCodex(home); err == nil {
				out = append(out, k)
			}
			continue
		}
		if findBin(binForKind(k), home) != "" {
			out = append(out, k)
		}
	}
	return out
}

// agentsHeader / parseAgentsHeader: "claude,codex", "-" for none; an older
// node sends nothing, and nil means "not known".
func agentsHeader(list []string) string {
	if len(list) == 0 {
		return "-"
	}
	return strings.Join(list, ",")
}

func parseAgentsHeader(v string) []string {
	if v == "" {
		return nil
	}
	out := []string{}
	for _, k := range strings.Split(v, ",") {
		if k = strings.TrimSpace(k); slices.Contains(agentKinds, k) {
			out = append(out, k)
		}
	}
	return out
}

// A miss looks through the login shell, which can take seconds, so this
// computer's list is kept for a minute and refreshed in the background.
var localAgentList struct {
	sync.Mutex
	list []string
	at   time.Time
	busy bool
}

// localAgents is this computer's list: nil until the first look ends, unless
// wait, which looks now if there is nothing fresh.
func localAgents(home string, wait bool) []string {
	c := &localAgentList
	c.Lock()
	stale := time.Since(c.at) > time.Minute
	if stale && wait {
		c.Unlock()
		l := detectAgents(home)
		c.Lock()
		c.list, c.at = l, time.Now()
		defer c.Unlock()
		return c.list
	}
	defer c.Unlock()
	if stale && !c.busy {
		c.busy = true
		go func() {
			l := detectAgents(home)
			c.Lock()
			c.list, c.at, c.busy = l, time.Now(), false
			c.Unlock()
		}()
	}
	return c.list
}

// agentMissing says why kind (herdr's built-in kinds or a local plugin id) can't
// start on machine, or nil. A list that isn't known yet lets it try.
func (s *Server) agentMissing(machine, kind string) error {
	name := agentNames[kind]
	if name == "" {
		if machine == "" {
			if p := s.localStandalonePlugin(kind); p != nil {
				if resolvePluginCommand(p.Command, s.home) != "" {
					return nil
				}
				return fmt.Errorf("这台电脑上没装 %s（找不到 %s 命令）", p.Label, p.Command)
			}
		}
		return nil
	}
	bin := binForKind(kind)
	if machine == "" {
		if kind == windowsCodexKind {
			_, err := findWindowsCodex(s.home)
			return err
		}
		if !isBridgeKind(kind) {
			if ov, _, ok := s.effectiveEngineOverride(kind); ok && strings.TrimSpace(ov.Command) != "" {
				if resolvePluginCommand(ov.Command, s.home) != "" {
					return nil
				}
				return fmt.Errorf("这台电脑上找不到 %s 的自定义启动命令（%s）", name, ov.Command)
			}
		}
		if findBin(bin, s.home) != "" {
			return nil
		}
		return fmt.Errorf("这台电脑上没装 %s（找不到 %s 命令）", name, bin)
	}
	// When a hub-wide Settings override is configured for this built-in kind,
	// let the remote shell resolve the override command directly.
	if !isBridgeKind(kind) {
		if ov, src, ok := s.effectiveEngineOverride(kind); ok && src == "settings" && strings.TrimSpace(ov.Command) != "" {
			return nil
		}
	}
	m, err := s.herdr.machine(machine)
	if err != nil || m.Agents == nil || slices.Contains(m.Agents, kind) {
		return nil
	}
	return fmt.Errorf("%s 上没装 %s（找不到 %s 命令）", m.Name, name, bin)
}

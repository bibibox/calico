package calico

import (
	"slices"
	"strings"
	"time"
)

// Quota display references index the pools and windows in the same response.
// Windows are ordered by severity so a client can skip a window after reset.
type quotaWindowRef struct {
	Pool   int `json:"pool"`
	Window int `json:"window"`
}

type quotaModelDisplay struct {
	Windows []quotaWindowRef `json:"windows"`
	Scoped  bool             `json:"scoped,omitempty"`
}

type quotaAgentDisplay struct {
	Default     []quotaWindowRef             `json:"default,omitempty"`
	ModelScoped bool                         `json:"model_scoped,omitempty"`
	Models      map[string]quotaModelDisplay `json:"models,omitempty"`
}

type quotaWorkerDisplay struct {
	Kind string `json:"kind"`
	quotaWindowRef
	WindowScoped bool `json:"window_scoped,omitempty"`
}

func quotaDisplayWindows(entries []quotaPoolEntry) []quotaWindowRef {
	ordered := slices.Clone(entries)
	slices.SortFunc(ordered, func(a, b quotaPoolEntry) int {
		if quotaEntryMoreSevere(a, b) {
			return -1
		}
		if quotaEntryMoreSevere(b, a) {
			return 1
		}
		return 0
	})
	var refs []quotaWindowRef
	for _, entry := range ordered {
		refs = append(refs, quotaWindowRef{Pool: entry.poolIdx, Window: entry.winIdx})
	}
	return refs
}

func defaultQuotaDisplayEntries(entries []quotaPoolEntry) []quotaPoolEntry {
	unscoped := unscopedQuotaEntries(entries)
	if len(unscoped) == 0 || !slices.ContainsFunc(entries, func(e quotaPoolEntry) bool { return e.poolIsScoped }) {
		return entries
	}
	// An account window is the default when separate model pools exist.
	// Keep exhausted windows visible in the agent-wide summary.
	for _, entry := range entries {
		if entry.over && len(entry.allScopes) > 0 {
			unscoped = append(unscoped, entry)
		}
	}
	return unscoped
}

func resolveWorkerQuotaEntry(ag *AgentQuota, entries []quotaPoolEntry, model string) *quotaPoolEntry {
	if best, _ := bindingQuotaEntry(entries, model, ""); best != nil {
		return best
	}
	if len(entries) == 0 {
		return nil
	}
	if strings.TrimSpace(model) != "" {
		if entries[0].poolIdx == entries[len(entries)-1].poolIdx {
			return bestQuotaEntry(entries)
		}
		return nil
	}

	// With no explicit model, prefer a healthy in-use pool over an idle or
	// exhausted sibling. Each pool is represented by its binding window.
	var best *quotaPoolEntry
	for len(entries) > 0 {
		end := 1
		for end < len(entries) && entries[end].poolIdx == entries[0].poolIdx {
			end++
		}
		candidate := bestQuotaEntry(entries[:end])
		if best == nil || preferDefaultWorkerPool(ag, *candidate, *best) {
			best = candidate
		}
		entries = entries[end:]
	}
	return best
}

func preferDefaultWorkerPool(ag *AgentQuota, a, b quotaPoolEntry) bool {
	aHealthy, bHealthy := a.effectivePct > 0, b.effectivePct > 0
	if aHealthy != bHealthy {
		return aHealthy
	}
	aUsed := aHealthy && a.effectivePct < 100 && !ag.Pools[a.poolIdx].CompactFull
	bUsed := bHealthy && b.effectivePct < 100 && !ag.Pools[b.poolIdx].CompactFull
	if aUsed != bUsed {
		return aUsed
	}
	return aUsed && a.effectivePct < b.effectivePct
}

func projectQuotaDisplay(snap *QuotaSnapshot, now time.Time, models []string) {
	if len(snap.Machines) == 0 {
		projectMachineQuotaDisplay(snap.Agents, snap.RecentWorkerUsage, "", now, models)
		return
	}
	for _, machine := range snap.Machines {
		if machine.Online {
			projectMachineQuotaDisplay(machine.Agents, snap.RecentWorkerUsage, machine.Machine, now, models)
		}
	}
}

func projectMachineQuotaDisplay(agents []AgentQuota, usage []QuotaWorkerUsage, machine string, now time.Time, models []string) {
	byAgent := make(map[*AgentQuota][]quotaPoolEntry, len(agents))
	for i := range agents {
		ag := &agents[i]
		entries := activeQuotaEntries(ag, now)
		if len(entries) == 0 {
			ag.Display = nil
			continue
		}
		byAgent[ag] = entries
		display := &quotaAgentDisplay{
			Default:     quotaDisplayWindows(defaultQuotaDisplayEntries(entries)),
			ModelScoped: slices.ContainsFunc(entries, func(e quotaPoolEntry) bool { return len(e.allScopes) > 0 }),
		}
		if display.ModelScoped && len(models) > 0 {
			display.Models = make(map[string]quotaModelDisplay, len(models))
			unmatched := display.Default
			if unscoped := unscopedQuotaEntries(entries); len(unscoped) > 0 {
				unmatched = quotaDisplayWindows(unscoped)
			}
			for _, model := range models {
				matched := matchingQuotaEntries(entries, model, "")
				selection := quotaModelDisplay{Windows: unmatched}
				if len(matched) > 0 {
					selection = quotaModelDisplay{Windows: quotaDisplayWindows(matched), Scoped: true}
				}
				display.Models[model] = selection
			}
		}
		ag.Display = display
	}
	for i := range usage {
		u := &usage[i]
		if u.Machine != machine {
			continue
		}
		ag := matchQuotaAgent(agents, u.QuotaKind)
		if ag == nil {
			ag = matchQuotaAgent(agents, u.Kind)
		}
		if ag == nil {
			continue
		}
		if selected := resolveWorkerQuotaEntry(ag, byAgent[ag], u.Model); selected != nil {
			u.Display = &quotaWorkerDisplay{
				Kind:           ag.Kind,
				quotaWindowRef: quotaWindowRef{Pool: selected.poolIdx, Window: selected.winIdx},
				WindowScoped:   selected.winIsScoped,
			}
		}
	}
}

package calico

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

const (
	dreamSkillSuggestionsKVKey = "dream_skill_suggestions"
	routineDreamSkills         = "dream_skills"
	dreamSkillsRef             = "routine:" + routineDreamSkills

	dreamSkillStatusPending  = "pending"
	dreamSkillStatusSurfaced = "surfaced"
	dreamSkillStatusResolved = "resolved"
)

type DreamSkillSuggestion struct {
	Key            string    `json:"key"`
	Raw            string    `json:"raw"`
	Source         string    `json:"source,omitempty"`
	Status         string    `json:"status"`
	SurfacedEntry  string    `json:"surfaced_entry,omitempty"`
	SurfacedTrig   string    `json:"surfaced_trigger,omitempty"`
	ResolvedAt     time.Time `json:"resolved_at,omitempty"`
	ResolvedReason string    `json:"resolved_reason,omitempty"`
}

type dreamSkillStore struct {
	Items []DreamSkillSuggestion `json:"items,omitempty"`
}

// The cached slice is immutable so a staged human write can share it.
func (sp *Super) loadDreamSkillStoreLocked() dreamSkillStore {
	if !sp.dreamSkillsLoaded {
		var store dreamSkillStore
		if json.Unmarshal([]byte(sp.st.routerKV[dreamSkillSuggestionsKVKey]), &store) == nil {
			sp.dreamSkills = store
		}
		sp.dreamSkillsLoaded = true
	}
	return sp.dreamSkills
}

func (sp *Super) saveDreamSkillStoreLocked(store dreamSkillStore) {
	const retainResolved = 200
	var resolved []DreamSkillSuggestion
	for _, it := range store.Items {
		if it.Status == dreamSkillStatusResolved {
			resolved = append(resolved, it)
		}
	}
	if len(resolved) > retainResolved {
		slices.SortStableFunc(resolved, func(a, b DreamSkillSuggestion) int { return a.ResolvedAt.Compare(b.ResolvedAt) })
		store.Items = slices.DeleteFunc(store.Items, func(it DreamSkillSuggestion) bool { return it.Status == dreamSkillStatusResolved })
		store.Items = append(store.Items, resolved[len(resolved)-retainResolved:]...)
	}
	raw, _ := json.Marshal(store)
	sp.dreamSkills, sp.dreamSkillsLoaded = store, true
	sp.setRouterKVLocked(dreamSkillSuggestionsKVKey, string(raw))
}

// String values submit proposals. A null resolves the exact key.
func (sp *Super) applyDreamSkillUpdates(raw []byte, source string, at time.Time) error {
	var updates map[string]*string
	if json.Unmarshal(raw, &updates) != nil || updates == nil {
		return errors.New("expected a JSON object of skill updates")
	}
	for key, detail := range updates {
		kind, name, _ := strings.Cut(key, ":")
		if (kind != "create" && kind != "fix") || strings.TrimSpace(name) == "" || key != oneLine(key) || (detail != nil && strings.TrimSpace(*detail) == "") {
			return errors.New("expected create:name or fix:name keys with nonempty strings or null")
		}
	}
	if len(updates) == 0 {
		return nil
	}
	sp.mu.Lock()
	store := sp.loadDreamSkillStoreLocked()
	store.Items = slices.Clone(store.Items)
	for i := range store.Items {
		it := &store.Items[i]
		detail, found := updates[it.Key]
		delete(updates, it.Key)
		if !found || it.Status == dreamSkillStatusResolved {
			continue
		}
		if detail == nil {
			it.resolve("dream_landed", at)
			it.Source = source
		} else {
			it.Raw, it.Source = *detail, source
		}
	}
	for _, key := range slices.Sorted(maps.Keys(updates)) {
		if detail := updates[key]; detail != nil {
			store.Items = append(store.Items, DreamSkillSuggestion{
				Key: key, Raw: *detail, Source: source, Status: dreamSkillStatusPending,
			})
		}
	}
	sp.saveDreamSkillStoreLocked(store)
	sp.mu.Unlock()
	return sp.flushErr()
}

func (it *DreamSkillSuggestion) resolve(reason string, at time.Time) {
	it.Status, it.ResolvedReason, it.ResolvedAt = dreamSkillStatusResolved, reason, at
}

func (sp *Super) updateDreamSkillsLocked(status string, update func(*DreamSkillSuggestion) bool) int {
	store := sp.loadDreamSkillStoreLocked()
	count := 0
	for i, it := range store.Items {
		if it.Status != status || !update(&it) {
			continue
		}
		if count == 0 {
			store.Items = slices.Clone(store.Items)
		}
		store.Items[i] = it
		count++
	}
	if count > 0 {
		sp.saveDreamSkillStoreLocked(store)
	}
	return count
}

func (sp *Super) attributeDreamSkillsReplyLocked(rawReID, effReID string, e *Entry, now time.Time) {
	id := strings.TrimPrefix(effReID, "#")
	if id == "" && strings.TrimSpace(rawReID) == "" && len(sp.routerTurnTriggers) == 1 {
		id = sp.routerTurnTriggers[0]
	}
	if id == "" {
		return
	}
	sp.updateDreamSkillsLocked(dreamSkillStatusSurfaced, func(it *DreamSkillSuggestion) bool {
		if it.SurfacedTrig != id {
			return false
		}
		it.SurfacedEntry = e.ID
		if len(e.Options) == 0 && !e.Check {
			it.resolve("router_handled", now)
		}
		return true
	})
}

func (sp *Super) settleDreamSkillsTriggerLocked(id, status string, now time.Time) {
	if status != timerRunStatusSilent && status != timerRunStatusFailed {
		return
	}
	sp.updateDreamSkillsLocked(dreamSkillStatusSurfaced, func(it *DreamSkillSuggestion) bool {
		if it.SurfacedTrig != id || it.SurfacedEntry != "" {
			return false
		}
		if status == timerRunStatusFailed {
			it.Status, it.SurfacedTrig = dreamSkillStatusPending, ""
		} else {
			it.resolve("router_silent", now)
		}
		return true
	})
}

// Pending-card handling records the receipt state as the resolution reason.
func classifyDreamSkillDecisionReason(state, _ string) string { return state }

func (sp *Super) resolveDreamSkillsForEntryLocked(entryID, reason string, now time.Time) int {
	if entryID == "" {
		return 0
	}
	return sp.updateDreamSkillsLocked(dreamSkillStatusSurfaced, func(it *DreamSkillSuggestion) bool {
		if it.SurfacedEntry != entryID {
			return false
		}
		it.resolve(reason, now)
		return true
	})
}

func (sp *Super) rebindDreamSkillsEntryLocked(oldEntryID, newEntryID string) {
	sp.updateDreamSkillsLocked(dreamSkillStatusSurfaced, func(it *DreamSkillSuggestion) bool {
		if it.SurfacedEntry != oldEntryID {
			return false
		}
		it.SurfacedEntry = newEntryID
		return true
	})
}

func (sp *Super) checkDreamSkillsAt(now time.Time, morningCfg *RoutineConfig) {
	clock := "09:30"
	if morningCfg != nil && morningCfg.Enabled {
		clock = normalizeRoutineClock(morningCfg.At, defaultMorningBriefAt)
	}
	if !routineDueAt(routineMorningBrief, &RoutineConfig{Enabled: true, At: clock}, now) {
		return
	}
	sp.mu.Lock()
	if sp.dream != nil {
		sp.mu.Unlock()
		return
	}
	store := sp.loadDreamSkillStoreLocked()
	var pending []DreamSkillSuggestion
	var keys []string
	for _, it := range store.Items {
		if it.Status == dreamSkillStatusPending {
			pending = append(pending, it)
			keys = append(keys, it.Key)
		}
	}
	if len(pending) == 0 {
		sp.mu.Unlock()
		return
	}
	slices.Sort(keys)
	digest := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	key := fmt.Sprintf("%s:%s:%x", dreamSkillsRef, now.Format("2006-01-02"), digest[:6])
	trig := sp.ingestLocked("system", mainThread, dreamSkillsRef, buildDreamSkillsPrompt(sp.cliBin(), now, pending), key, "", dreamSkillsRef)
	if trig == nil || trig.Status == "ignored" {
		sp.mu.Unlock()
		return
	}
	sp.updateDreamSkillsLocked(dreamSkillStatusPending, func(it *DreamSkillSuggestion) bool {
		it.Status, it.SurfacedTrig = dreamSkillStatusSurfaced, trig.ID
		return true
	})
	sp.mu.Unlock()
	sp.flush()
}

func buildDreamSkillsPrompt(bin string, now time.Time, items []DreamSkillSuggestion) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[Dream Skill Suggestions] %s\n", now.Format("2006-01-02"))
	fmt.Fprintf(&b, "Verify proposals against installed skills and their source journals. If any need a decision, send one standalone card via %s reply --re <this trigger ID> with --opt choices and --topic set to Skill Updates in the human's language. Apply the approved choice. If none remain, end silently.\n\n", bin)
	for _, it := range items {
		fmt.Fprintf(&b, "- %s (%s): %s\n", it.Key, it.Source, it.Raw)
	}
	return b.String()
}

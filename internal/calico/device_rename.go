package calico

import (
	"net/http"
	"strings"
	"unicode/utf8"
)

// MaxDeviceAliasRunes is the longest custom display name accepted for a
// computer or a paired browser/phone. Empty input clears the alias and falls
// back to the reported hostname / UA-derived default name.
const MaxDeviceAliasRunes = 40

// NormalizeDeviceAlias trims a requested display name and rejects values
// longer than MaxDeviceAliasRunes counted in runes (so CJK characters count
// as one each). The returned string is the stored alias; "" means "default".
func NormalizeDeviceAlias(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if utf8.RuneCountInString(name) > MaxDeviceAliasRunes {
		return "", false
	}
	return name, true
}

type renameRequest struct {
	ID    string `json:"id"`
	Alias string `json:"alias"`
	// Name is accepted as an alias alias for clients that phrase the field
	// as a display name; Alias wins when both are present.
	Name string `json:"name"`
}

func (b renameRequest) aliasValue() string {
	if strings.TrimSpace(b.Alias) != "" {
		return b.Alias
	}
	return b.Name
}

// renameDevice handles POST /api/devices/{id}/rename for paired browser and
// phone devices. A machine-kind id is routed to the fleet alias store so the
// endpoint stays correct regardless of which surface calls it.
func (s *Server) renameDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body renameRequest
	if !decode(w, r, &body) {
		return
	}
	alias, ok := NormalizeDeviceAlias(body.aliasValue())
	if !ok {
		writeJSON(w, 400, map[string]any{"error": "alias_too_long", "max": MaxDeviceAliasRunes})
		return
	}
	d := s.auths.get(id)
	if d == nil {
		writeJSON(w, 404, map[string]any{"error": "not found"})
		return
	}
	if d.Kind == "machine" {
		s.herdr.SetMachineAlias(id, alias)
		writeJSON(w, 200, map[string]any{"ok": true, "id": id, "kind": d.Kind, "alias": alias})
		return
	}
	s.auths.saveMu.Lock()
	prev := s.auths.get(id)
	if prev == nil {
		s.auths.saveMu.Unlock()
		writeJSON(w, 404, map[string]any{"error": "not found"})
		return
	}
	updated := s.auths.rename(id, alias)
	if updated == nil {
		s.auths.saveMu.Unlock()
		writeJSON(w, 404, map[string]any{"error": "not found"})
		return
	}
	err := s.auths.saveLocked()
	if err != nil {
		s.auths.restoreAlias(id, prev.Alias)
	}
	s.auths.saveMu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "failed to persist device rename"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "id": updated.ID, "kind": updated.Kind, "alias": updated.Alias})
}

// renameMachine handles POST /api/machine/rename for the hub's own computer
// (id "") and every remote `calico node` (id = the paired machine Device.ID).
// Only the additive alias is stored; Machine.ID and the reported hostname
// (Machine.Name) are never changed, so routing, --machine dispatch and node
// reconnect are unaffected.
func (s *Server) renameMachine(w http.ResponseWriter, r *http.Request) {
	var body renameRequest
	if !decode(w, r, &body) {
		return
	}
	id := strings.TrimSpace(body.ID)
	alias, ok := NormalizeDeviceAlias(body.aliasValue())
	if !ok {
		writeJSON(w, 400, map[string]any{"error": "alias_too_long", "max": MaxDeviceAliasRunes})
		return
	}
	if id != "" {
		d := s.auths.get(id)
		if d == nil || d.Kind != "machine" {
			writeJSON(w, 404, map[string]any{"error": "machine not found"})
			return
		}
	}
	s.herdr.SetMachineAlias(id, alias)
	writeJSON(w, 200, map[string]any{"ok": true, "id": id, "alias": alias})
}

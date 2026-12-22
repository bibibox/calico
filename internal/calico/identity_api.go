package calico

// HTTP surface for the restrained custom assistant identity (#t17083):
//
//	GET  /api/identity  -> effective name + stored custom avatar + limits
//	POST /api/identity  -> {assistant_name?: string, assistant_avatar?: string}
//
// A present field replaces the stored value; an empty string clears it back to
// the built-in default (nickname -> "Calico", avatar -> default calico cat
// mark). The payload is small by construction: avatars are capped at 64 KiB
// decoded and the shared JSON decoder already bounds bodies at 1 MiB.
//
// The identity lives in dedicated kv rows (not the big Settings document) so
// the hot settings save path and parallel features stay untouched.

import (
	"net/http"
)

const (
	kvIdentityName   = "identity.assistant_name"
	kvIdentityAvatar = "identity.assistant_avatar"
)

// IdentityView is the client-facing identity. Name is always the effective
// display name (custom or DefaultAssistantName); AssistantName/Avatar carry
// the raw stored custom values ("" when the default is in use).
type IdentityView struct {
	Name            string `json:"name"`
	AssistantName   string `json:"assistant_name"`
	AssistantAvatar string `json:"assistant_avatar"`
	DefaultName     string `json:"default_name"`
	MaxNameRunes    int    `json:"max_name_runes"`
	MaxAvatarBytes  int    `json:"max_avatar_bytes"`
}

func (s *Server) identityView() IdentityView {
	v := IdentityView{
		Name:           DefaultAssistantName,
		DefaultName:    DefaultAssistantName,
		MaxNameRunes:   MaxAssistantNameRunes,
		MaxAvatarBytes: MaxAssistantAvatarBytes,
	}
	if !s.sup.hasDB() {
		return v
	}
	customName, _ := s.sup.loadKV(kvIdentityName)
	avatar, _ := s.sup.loadKV(kvIdentityAvatar)
	v.AssistantName = customName
	v.Name = EffectiveAssistantName(customName)
	// Defensive: every stored value was validated on write, but re-sanitize on
	// read so a hand-edited/old row can never inject SVG or an external URL.
	v.AssistantAvatar, _ = ValidateAssistantAvatar(avatar)
	return v
}

func (s *Server) getIdentity(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.identityView())
}

type identityRequest struct {
	// Pointers distinguish "field absent" (leave unchanged) from "field present
	// and empty" (clear to default).
	AssistantName   *string `json:"assistant_name"`
	AssistantAvatar *string `json:"assistant_avatar"`
	// Reset, when true, clears both fields to the built-in defaults before
	// applying any explicit fields.
	Reset bool `json:"reset"`
}

func (s *Server) saveIdentity(w http.ResponseWriter, r *http.Request) {
	var body identityRequest
	if !decode(w, r, &body) {
		return
	}
	sp := s.sup
	if !sp.hasDB() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "identity store unavailable"})
		return
	}

	cur := s.identityView()
	name := cur.AssistantName
	avatar := cur.AssistantAvatar
	if body.Reset {
		name = ""
		avatar = ""
	}
	if body.AssistantName != nil {
		n, err := NormalizeAssistantName(*body.AssistantName)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": "assistant_name_invalid", "message": err.Error(), "max": MaxAssistantNameRunes,
			})
			return
		}
		name = n
	}
	if body.AssistantAvatar != nil {
		a, err := ValidateAssistantAvatar(*body.AssistantAvatar)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": "assistant_avatar_invalid", "message": err.Error(), "max_bytes": MaxAssistantAvatarBytes,
			})
			return
		}
		avatar = a
	}

	// Single-connection SQLite (db.SetMaxOpenConns(1)); two upserts are atomic
	// enough for this low-frequency settings write and each is its own tx.
	if err := sp.saveKV(kvIdentityName, name); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "persist assistant name failed"})
		return
	}
	if err := sp.saveKV(kvIdentityAvatar, avatar); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "persist assistant avatar failed"})
		return
	}

	writeJSON(w, http.StatusOK, s.identityView())
}

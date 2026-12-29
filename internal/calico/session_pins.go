package calico

import (
	"encoding/json"
	"net/http"
	"slices"
)

const sessionPinsKey = "session_pins"

// Pins follow the native session across pane changes and history, never a
// reusable pane id. The ordered slice is immutable once published to readers.
func (sp *seenPanes) sessionPins() []sessionKey {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.pins
}

func (s *Server) setSessionPin(k sessionKey, pin bool) error {
	sp := &s.seen
	sp.pinMu.Lock()
	defer sp.pinMu.Unlock()
	old := sp.sessionPins()
	if slices.Contains(old, k) == pin {
		return nil
	}
	next := slices.DeleteFunc(slices.Clone(old), func(v sessionKey) bool { return v == k })
	if pin {
		next = append([]sessionKey{k}, next...)
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err = s.sup.saveKV(sessionPinsKey, string(raw)); err != nil {
		return err
	}
	sp.mu.Lock()
	sp.pins = next
	sp.mu.Unlock()
	s.wakeState()
	return nil
}

func (s *Server) superSessionPin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionRef
		Pinned *bool `json:"pinned"`
	}
	if !decode(w, r, &req) {
		return
	}
	ref := SessionRef{Kind: req.Kind, Machine: req.Machine, Session: req.Session}
	if req.Pinned == nil || !tidySessionRef(&ref) || s.partialCodexRef(ref) {
		writeJSON(w, 400, map[string]any{"error": "a full session and pinned true or false are required"})
		return
	}
	k := ref.key()
	if *req.Pinned {
		a, listed, _ := s.personalSession(r.Context(), k)
		if !listed {
			writeJSON(w, 404, map[string]any{"error": "没有找到这个个人会话"})
			return
		}
		if _, archived := s.archivedNow()[k]; archived {
			writeJSON(w, 409, map[string]any{"error": "请先恢复已归档会话"})
			return
		}
		// The terminal can disappear from the source list. Retain its display
		// hints under the same record used by a read-only session reference.
		if _, err := s.sup.sessionID(a.SessionRef); err != nil {
			fail(w, err)
			return
		}
	}
	if err := s.setSessionPin(k, *req.Pinned); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"session_pins": s.seen.sessionPins()})
}

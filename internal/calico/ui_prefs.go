package calico

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Whitelisted cross-device UI appearance & copy preferences stored on the Hub
// and broadcast over the existing /api/events + /api/super/events SSE stream.
//
// The compatibility endpoint accepts only the six non-privileged
// UI preference fields below. Permissions, engines, models, webhooks, tokens,
// and unknown keys are rejected outright (HTTP 400).

const (
	DefaultCoatID          = "border-calico"
	DefaultThinkingPackID  = "calico"
	MaxThinkingPhraseRunes = 48
	MaxThinkingPhraseLines = 60

	uiPrefsMaxBodyBytes = 64 << 10
)

var validCoatIDs = []string{
	"border-calico",
	"shiba",
	"husky",
	"russian-blue",
	"ragdoll",
	"black-cat",
}

var validThinkingPhrasePackIDs = []string{
	"calico",
	"minimal",
	"neko",
	"anime",
	"worker",
	"custom",
}

// ValidCoatIDs returns a fresh copy of the whitelisted coat theme identifiers.
func ValidCoatIDs() []string {
	return slices.Clone(validCoatIDs)
}

// ValidThinkingPhrasePackIDs returns a fresh copy of the whitelisted thinking
// phrase pack identifiers.
func ValidThinkingPhrasePackIDs() []string {
	return slices.Clone(validThinkingPhrasePackIDs)
}

// NormalizeCoat validates a coat palette ID against the strict whitelist.
func NormalizeCoat(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if slices.Contains(validCoatIDs, v) {
		return v, nil
	}
	return "", fmt.Errorf("invalid coat %q (allowed: %s)", raw, strings.Join(validCoatIDs, ", "))
}

// SanitizeCoat collapses any missing or invalid persisted coat ID to DefaultCoatID.
func SanitizeCoat(raw string) string {
	if v, err := NormalizeCoat(raw); err == nil {
		return v
	}
	return DefaultCoatID
}

// NormalizeThinkingPhrasePack validates a thinking phrase style ID against the
// strict whitelist.
func NormalizeThinkingPhrasePack(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if slices.Contains(validThinkingPhrasePackIDs, v) {
		return v, nil
	}
	return "", fmt.Errorf("invalid phrase_pack %q (allowed: %s)", raw, strings.Join(validThinkingPhrasePackIDs, ", "))
}

// SanitizeThinkingPhrasePack collapses any missing or invalid persisted pack ID
// to DefaultThinkingPackID.
func SanitizeThinkingPhrasePack(raw string) string {
	if v, err := NormalizeThinkingPhrasePack(raw); err == nil {
		return v
	}
	return DefaultThinkingPackID
}

// NormalizeThinkingPhraseCustom normalizes a newline-delimited custom thinking
// phrase list identically to the frontend parser:
//   - repairs invalid UTF-8 and normalizes CRLF/CR line endings
//   - replaces C0/DEL control characters with spaces and drops C1/format (Cf) chars
//   - trims each line and drops blank lines
//   - truncates each line to MaxThinkingPhraseRunes (48) Unicode code points
//   - keeps at most MaxThinkingPhraseLines (60) non-empty lines
func NormalizeThinkingPhraseCustom(raw string) string {
	if raw == "" {
		return ""
	}
	s := strings.ToValidUTF8(raw, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	items := make([]string, 0, min(len(lines), MaxThinkingPhraseLines))
	for _, line := range lines {
		var b strings.Builder
		b.Grow(len(line))
		for _, r := range line {
			switch {
			case r < 0x20 || r == 0x7f:
				b.WriteByte(' ')
			case (r >= 0x80 && r <= 0x9f) || unicode.Is(unicode.Cf, r):
				continue
			default:
				b.WriteRune(r)
			}
		}
		cleaned := strings.TrimSpace(b.String())
		if cleaned == "" {
			continue
		}
		if utf8.RuneCountInString(cleaned) > MaxThinkingPhraseRunes {
			runes := []rune(cleaned)
			cleaned = strings.TrimSpace(string(runes[:MaxThinkingPhraseRunes]))
			if cleaned == "" {
				continue
			}
		}
		items = append(items, cleaned)
		if len(items) >= MaxThinkingPhraseLines {
			break
		}
	}
	return strings.Join(items, "\n")
}

// UIPrefsView is the canonical JSON payload returned by GET/PATCH /api/ui-prefs
// and embedded in /api/super snapshots for real-time SSE synchronization.
type UIPrefsView struct {
	Coat                       string `json:"coat"`
	PhrasePack                 string `json:"phrase_pack"`
	PhraseCustom               string `json:"phrase_custom"`
	DelegateDecisionEnabled    bool   `json:"delegate_decision_enabled"`
	DelegateDecisionLabel      string `json:"delegate_decision_label"`
	ComposerDispatchBarEnabled bool   `json:"composer_dispatch_bar_enabled"`
	UpdatedAt                  int64  `json:"updated_at"`
}

func (s Settings) coat() string {
	return SanitizeCoat(s.Coat)
}

func (s Settings) phrasePack() string {
	return SanitizeThinkingPhrasePack(s.PhrasePack)
}

func (s Settings) phraseCustom() string {
	return NormalizeThinkingPhraseCustom(s.PhraseCustom)
}

func (s Settings) uiPrefsView() UIPrefsView {
	return UIPrefsView{
		Coat:                       s.coat(),
		PhrasePack:                 s.phrasePack(),
		PhraseCustom:               s.phraseCustom(),
		DelegateDecisionEnabled:    s.delegateDecisionEnabled(),
		DelegateDecisionLabel:      s.delegateDecisionLabel(),
		ComposerDispatchBarEnabled: s.ComposerDispatchBarEnabled,
		UpdatedAt:                  s.UIPrefsUpdatedAt,
	}
}

func (s *Settings) bumpUIPrefsUpdatedAt(now time.Time) {
	if s == nil {
		return
	}
	ts := now.UnixMilli()
	if ts <= 0 {
		ts = 1
	}
	if ts <= s.UIPrefsUpdatedAt {
		ts = s.UIPrefsUpdatedAt + 1
	}
	s.UIPrefsUpdatedAt = ts
}

func (s *Server) getUIPrefs(w http.ResponseWriter, r *http.Request) {
	sp := s.sup
	if sp == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "ui prefs unavailable"})
		return
	}
	sp.mu.Lock()
	view := sp.st.Settings.uiPrefsView()
	sp.mu.Unlock()
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, view)
}

func isUIPrefField(name string) bool {
	switch name {
	case "coat", "phrase_pack", "phrase_custom", "delegate_decision_enabled", "delegate_decision_label", "composer_dispatch_bar_enabled":
		return true
	default:
		return false
	}
}

func invalidUIPrefType(name string, typ reflect.Type) map[string]any {
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	want := "a string"
	if typ.Kind() == reflect.Bool {
		want = "a boolean"
	}
	return map[string]any{"error": name + " must be " + want, "code": name + "_invalid"}
}

func (p *settingsPatch) normalizeUIPrefs() map[string]any {
	if p.fields["coat"] {
		coat, err := NormalizeCoat(p.values.Coat)
		if err != nil {
			return map[string]any{"error": err.Error(), "code": "coat_invalid", "allowed": validCoatIDs}
		}
		p.values.Coat = coat
	}
	if p.fields["phrase_pack"] {
		pack, err := NormalizeThinkingPhrasePack(p.values.PhrasePack)
		if err != nil {
			return map[string]any{"error": err.Error(), "code": "phrase_pack_invalid", "allowed": validThinkingPhrasePackIDs}
		}
		p.values.PhrasePack = pack
	}
	if p.fields["phrase_custom"] {
		p.values.PhraseCustom = NormalizeThinkingPhraseCustom(p.values.PhraseCustom)
	}
	if p.fields["delegate_decision_label"] {
		label, err := NormalizeDelegateDecisionLabel(*p.values.DelegateDecisionLabel)
		if err != nil {
			return map[string]any{
				"error":   "delegate_decision_label_invalid",
				"code":    "delegate_decision_label_invalid",
				"message": err.Error(),
				"max":     MaxDelegateDecisionLabelRunes,
			}
		}
		p.values.DelegateDecisionLabel = newString(label)
	}
	return nil
}

func (s *Server) patchUIPrefs(w http.ResponseWriter, r *http.Request) {
	s.handleSettingsPatch(w, r, legacyPatchUIPrefs)
}

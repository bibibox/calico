package calico

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	localPluginMaxMessageActions   = 4
	localPluginMaxActionTitleRunes = 48
)

var (
	localPluginActionIDRe   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	localPluginActionPathRe = regexp.MustCompile(`^/[A-Za-z0-9_-]+(/[A-Za-z0-9_-]+)*$`)
)

func validatePluginActionTitle(field, title string, required bool) error {
	if required && title == "" {
		return fmt.Errorf("%s is required", field)
	}
	if !utf8.ValidString(title) || utf8.RuneCountInString(title) > localPluginMaxActionTitleRunes {
		return fmt.Errorf("invalid %s (max %d characters)", field, localPluginMaxActionTitleRunes)
	}
	for _, r := range title {
		if unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return fmt.Errorf("invalid %s (must be single-line without control characters)", field)
		}
	}
	if title != "" && strings.TrimSpace(title) == "" {
		return fmt.Errorf("invalid %s (must not be blank)", field)
	}
	return nil
}

func validatePluginMessageActions(actions []LocalPluginMessageAction) error {
	if len(actions) > localPluginMaxMessageActions {
		return fmt.Errorf("message_actions has too many entries (max %d)", localPluginMaxMessageActions)
	}
	seen := make(map[string]bool, len(actions))
	for i, action := range actions {
		field := fmt.Sprintf("message_actions[%d]", i)
		if !localPluginActionIDRe.MatchString(action.ID) || seen[action.ID] {
			return fmt.Errorf("invalid or duplicate %s.id", field)
		}
		seen[action.ID] = true
		if err := validatePluginActionTitle(field+".title", action.Title, true); err != nil {
			return err
		}
		if err := validatePluginActionTitle(field+".title_zh", action.TitleZH, false); err != nil {
			return err
		}
		if action.Icon != "" && !localPluginIcons[action.Icon] {
			return fmt.Errorf("invalid %s.icon", field)
		}
		if action.Scope != "topic" && action.Scope != "message" {
			return fmt.Errorf("invalid %s.scope (must be topic or message)", field)
		}
		if len(action.Path) > localPluginMaxWebURLLen || !localPluginActionPathRe.MatchString(action.Path) {
			return fmt.Errorf("invalid %s.path (must contain safe absolute path segments)", field)
		}
		if action.Scope != "topic" && action.Summary {
			return fmt.Errorf("%s.summary is only valid for topic scope", field)
		}
	}
	return nil
}

// An explicit invalid override clears actions rather than exposing stale manifest
// entries. RawMessage isolates malformed action types from the status state.
func sanitizeDynamicPluginMessageActions(raw json.RawMessage) []LocalPluginMessageAction {
	out := []LocalPluginMessageAction{}
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil || validatePluginMessageActions(out) != nil {
		return []LocalPluginMessageAction{}
	}
	return out
}

func (m *LocalPluginManager) effectiveMessageActions(it *discoveredLocalPlugin, probe cachedPluginProbe, webProxyURL string) []LocalPluginMessageAction {
	if it == nil || it.permError != "" || it.meta.Disabled || !probe.enabled || probe.state != "connected" {
		return nil
	}
	// buildView supplies the URL from the existing loopback proxy validation.
	if webProxyURL == "" {
		return nil
	}
	actions := it.manifest.MessageActions
	if probe.messageActions != nil {
		actions = probe.messageActions
	}
	if validatePluginMessageActions(actions) != nil {
		return nil
	}
	return slices.Clone(actions)
}

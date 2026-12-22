package calico

// Custom assistant identity (nickname + avatar), phase-1 restrained edition
// for #t17083 / #t17085.
//
// Security model for assistant_avatar:
//   - Only frontend-produced bitmap data URLs are accepted:
//     data:image/png;base64, / data:image/jpeg;base64, / data:image/webp;base64,
//   - SVG (image/svg+xml) is never accepted (stored XSS / script execution),
//     and neither are external http(s) URLs or any other scheme (SSRF /
//     tracking / mixed content).
//   - The base64 payload is decoded and the decoded bitmap size is capped at
//     MaxAssistantAvatarBytes (64 KiB).
//   - Magic-byte sniffing verifies the decoded bytes really match the
//     claimed MIME, so a renamed SVG/polyglot cannot slip through.
//
// An empty avatar/name means "restore the built-in default".

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// DefaultAssistantName is the built-in assistant display name used when the
	// user has not set a custom nickname (or cleared it).
	DefaultAssistantName = "Calico"

	// MaxAssistantNameRunes caps the custom nickname length in Unicode code
	// points (CJK/emoji count as one each).
	MaxAssistantNameRunes = 32

	// MaxAssistantAvatarBytes is the maximum DECODED bitmap payload size.
	// The frontend downscales to 128x128 and compresses to <=48 KiB before
	// upload; 64 KiB is the strict server-side ceiling.
	MaxAssistantAvatarBytes = 64 << 10

	// maxAssistantAvatarWireLen is a generous cap on the whole data-URL string
	// accepted by the identity endpoint (base64 expands ~4/3; 64 KiB decoded
	// -> ~87 KiB base64; 256 KiB leaves room for JSON framing and headers).
	maxAssistantAvatarWireLen = 256 << 10
)

// ErrAssistantAvatarRejected marks any avatar validation failure. Handlers map
// it to HTTP 400; protocol ingestion treats it as "field absent".
var ErrAssistantAvatarRejected = errors.New("invalid assistant avatar")

// allowedAvatarMIME maps the canonical lower-case media type to a short kind
// used for magic-byte verification.
var allowedAvatarMIME = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpeg",
	"image/webp": "webp",
}

// NormalizeAssistantName trims and validates a custom assistant nickname.
// An empty/whitespace-only input normalizes to "" which the storage layer
// interprets as "use DefaultAssistantName".
func NormalizeAssistantName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", nil
	}
	if utf8.RuneCountInString(name) > MaxAssistantNameRunes {
		return "", fmt.Errorf("assistant name must be at most %d characters", MaxAssistantNameRunes)
	}
	for _, r := range name {
		// Reject C0/C1 control characters (newlines, tabs, escapes, …).
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return "", errors.New("assistant name must not contain control characters")
		}
	}
	return name, nil
}

// EffectiveAssistantName returns the display name for a stored custom value:
// empty custom falls back to the built-in default.
func EffectiveAssistantName(custom string) string {
	if name := strings.TrimSpace(custom); name != "" {
		return name
	}
	return DefaultAssistantName
}

// ValidateAssistantAvatar validates a data-URL avatar submitted by the local
// web UI. Empty input is valid and means "reset to default". On success it
// returns the canonicalized data URL (lower-case MIME, compact standard
// base64 re-encoding of the verified bytes).
func ValidateAssistantAvatar(raw string) (string, error) {
	canonical, _, err := parseAssistantAvatar(raw)
	if err != nil {
		return "", err
	}
	return canonical, nil
}

// parseAssistantAvatar is the shared strict validator. It returns the
// canonical data URL and the decoded bitmap bytes (the latter is useful for
// tests and for any future content-addressed storage).
func parseAssistantAvatar(raw string) (string, []byte, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil, nil
	}
	if len(s) > maxAssistantAvatarWireLen {
		return "", nil, fmt.Errorf("%w: payload too large", ErrAssistantAvatarRejected)
	}
	// Only data: URLs are permitted. This explicitly rejects "http://…",
	// "https://…", protocol-relative "//host/…", root-relative "/avatars/…"
	// and any bare path.
	if !strings.HasPrefix(s, "data:") {
		return "", nil, fmt.Errorf("%w: only embedded bitmap data URLs are allowed", ErrAssistantAvatarRejected)
	}
	comma := strings.IndexByte(s, ',')
	if comma <= len("data:") {
		return "", nil, fmt.Errorf("%w: malformed data URL", ErrAssistantAvatarRejected)
	}
	meta := s[len("data:"):comma]
	payload := s[comma+1:]

	parts := strings.Split(meta, ";")
	mediaType := strings.ToLower(strings.TrimSpace(parts[0]))
	kind, ok := allowedAvatarMIME[mediaType]
	if !ok {
		// This is where image/svg+xml (and gif/… or arbitrary types) die.
		return "", nil, fmt.Errorf("%w: MIME type %q is not allowed (png/jpeg/webp only)", ErrAssistantAvatarRejected, mediaType)
	}
	base64Encoded := false
	for _, p := range parts[1:] {
		if strings.EqualFold(strings.TrimSpace(p), "base64") {
			base64Encoded = true
			break
		}
	}
	if !base64Encoded {
		return "", nil, fmt.Errorf("%w: avatar must be base64-encoded", ErrAssistantAvatarRejected)
	}
	if strings.TrimSpace(payload) == "" {
		return "", nil, fmt.Errorf("%w: empty avatar payload", ErrAssistantAvatarRejected)
	}

	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", nil, fmt.Errorf("%w: invalid base64 payload", ErrAssistantAvatarRejected)
	}
	if len(decoded) == 0 {
		return "", nil, fmt.Errorf("%w: empty avatar bytes", ErrAssistantAvatarRejected)
	}
	if len(decoded) > MaxAssistantAvatarBytes {
		return "", nil, fmt.Errorf("%w: decoded avatar is %d bytes, limit is %d", ErrAssistantAvatarRejected, len(decoded), MaxAssistantAvatarBytes)
	}
	if !avatarMagicMatches(kind, decoded) {
		return "", nil, fmt.Errorf("%w: decoded bytes do not match %s", ErrAssistantAvatarRejected, mediaType)
	}

	canonical := "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(decoded)
	return canonical, decoded, nil
}

// avatarMagicMatches verifies the container signature of the decoded bitmap.
func avatarMagicMatches(kind string, b []byte) bool {
	switch kind {
	case "png":
		return bytes.HasPrefix(b, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})
	case "jpeg":
		return len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF
	case "webp":
		// RIFF????WEBP
		return len(b) >= 12 && bytes.HasPrefix(b, []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP"))
	default:
		return false
	}
}

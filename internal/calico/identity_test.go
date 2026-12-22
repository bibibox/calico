package calico

import (
	"encoding/base64"
	"strings"
	"testing"
)

func dataURL(mime string, raw []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)
}

func pngBytes(pad int) []byte {
	b := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}
	return append(b, make([]byte, pad)...)
}

func jpegBytes(pad int) []byte {
	b := []byte{0xFF, 0xD8, 0xFF, 0xE0}
	return append(b, make([]byte, pad)...)
}

func webpBytes(pad int) []byte {
	b := []byte("RIFF")
	b = append(b, 0x10, 0x00, 0x00, 0x00) // chunk size placeholder
	b = append(b, []byte("WEBP")...)
	return append(b, make([]byte, pad)...)
}

func TestNormalizeAssistantName(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"empty means default", "", "", false},
		{"whitespace means default", "   \n\t ", "", false},
		{"trims surrounding space", "  芙芙  ", "芙芙", false},
		{"ascii nickname", "Good Dog", "Good Dog", false},
		{"emoji allowed", "🐕 队长", "🐕 队长", false},
		{"32 cjk runes ok", strings.Repeat("狗", MaxAssistantNameRunes), strings.Repeat("狗", MaxAssistantNameRunes), false},
		{"33 runes rejected", strings.Repeat("a", MaxAssistantNameRunes+1), "", true},
		{"33 cjk runes rejected", strings.Repeat("狗", MaxAssistantNameRunes+1), "", true},
		{"newline rejected", "Calico\nAdmin", "", true},
		{"tab rejected", "Calico\tX", "", true},
		{"del rejected", "Calico\x7fX", "", true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := NormalizeAssistantName(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("NormalizeAssistantName(%q) expected error, got %q", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeAssistantName(%q) unexpected error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("NormalizeAssistantName(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	if got := EffectiveAssistantName(""); got != DefaultAssistantName {
		t.Fatalf("EffectiveAssistantName(\"\") = %q, want %q", got, DefaultAssistantName)
	}
	if got := EffectiveAssistantName("  阿牧 "); got != "阿牧" {
		// Effective does not trim by contract? It does TrimSpace.
		t.Fatalf("EffectiveAssistantName = %q", got)
	}
	if got := EffectiveAssistantName("自定义"); got != "自定义" {
		t.Fatalf("EffectiveAssistantName(custom) = %q", got)
	}
}

func TestValidateAssistantAvatarAllowedBitmaps(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		kind string
		raw  []byte
	}{
		{"png 128", dataURL("image/png", pngBytes(128)), "image/png", pngBytes(128)},
		{"jpeg", dataURL("image/jpeg", jpegBytes(200)), "image/jpeg", jpegBytes(200)},
		{"webp", dataURL("image/webp", webpBytes(200)), "image/webp", webpBytes(200)},
		{"uppercase mime normalized", "data:IMAGE/PNG;BASE64," + base64.StdEncoding.EncodeToString(pngBytes(64)), "image/png", pngBytes(64)},
		{"empty resets default", "", "", nil},
		{"whitespace resets default", "   ", "", nil},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ValidateAssistantAvatar(tc.in)
			if err != nil {
				t.Fatalf("ValidateAssistantAvatar unexpected error: %v", err)
			}
			if tc.kind == "" {
				if got != "" {
					t.Fatalf("empty input should canonicalize to \"\", got %q", got)
				}
				return
			}
			wantPrefix := "data:" + tc.kind + ";base64,"
			if !strings.HasPrefix(got, wantPrefix) {
				t.Fatalf("canonical = %q, want prefix %q", got[:min(40, len(got))], wantPrefix)
			}
			// Canonical payload must decode back to the exact verified bytes.
			payload := strings.TrimPrefix(got, wantPrefix)
			decoded, derr := base64.StdEncoding.DecodeString(payload)
			if derr != nil {
				t.Fatalf("canonical base64 not decodable: %v", derr)
			}
			if !bytesEqual(decoded, tc.raw) {
				t.Fatalf("canonical bytes mismatch: got %d bytes want %d", len(decoded), len(tc.raw))
			}
		})
	}
}

func TestValidateAssistantAvatarRejectsDangerous(t *testing.T) {
	t.Parallel()

	svgPayload := []byte(`<?xml version="1.0" standalone="no"?><svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><script>alert(1)</script></svg>`)
	svgDataURL := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(svgPayload)

	cases := []struct {
		name string
		in   string
	}{
		{"svg data url", svgDataURL},
		{"svg utf8 data url", "data:image/svg+xml;utf8," + `%3Csvg xmlns='http://www.w3.org/2000/svg'%3E%3Cscript%3Ealert(1)%3C/script%3E%3C/svg%3E`},
		{"external https url", "https://evil.example.com/avatar.png"},
		{"external http url", "http://evil.example.com/avatar.svg"},
		{"protocol relative url", "//evil.example.com/avatar.png"},
		{"root relative path", "/avatars/cobalt.png"},
		{"bare relative path", "avatars/cobalt.png"},
		{"javascript uri", "javascript:alert(1)"},
		{"html data url", "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte("<script>alert(1)</script>"))},
		{"gif not whitelisted", dataURL("image/gif", pngBytes(16))},
		{"bmp not whitelisted", dataURL("image/bmp", pngBytes(16))},
		{"png mime with svg bytes (magic mismatch)", dataURL("image/png", svgPayload)},
		{"jpeg mime with png bytes (magic mismatch)", dataURL("image/jpeg", pngBytes(16))},
		{"webp mime with png bytes (magic mismatch)", dataURL("image/webp", pngBytes(16))},
		{"bad base64", "data:image/png;base64,!!!not-base64!!!"},
		{"missing base64 marker", "data:image/png," + base64.StdEncoding.EncodeToString(pngBytes(16))},
		{"malformed data url", "data:image/png;base64"},
		{"oversized decoded png", dataURL("image/png", pngBytes(MaxAssistantAvatarBytes+1))},
		{"oversized decoded jpeg", dataURL("image/jpeg", jpegBytes(MaxAssistantAvatarBytes+10))},
		{"oversized decoded webp (12-byte header plus pad)", dataURL("image/webp", webpBytes(MaxAssistantAvatarBytes))},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ValidateAssistantAvatar(tc.in)
			if err == nil {
				t.Fatalf("ValidateAssistantAvatar(%s) expected rejection, got canonical %q", tc.name, truncate(tc.in))
			}
			if got != "" {
				t.Fatalf("rejected input must return empty canonical, got %q", got)
			}
			if !strings.Contains(err.Error(), "assistant avatar") {
				t.Fatalf("error should wrap ErrAssistantAvatarRejected semantics, got: %v", err)
			}
		})
	}
}

func TestValidateAssistantAvatarAtLimitAccepted(t *testing.T) {
	t.Parallel()
	// pngBytes(n) yields 8 + n bytes; choose pad so total == MaxAssistantAvatarBytes.
	raw := pngBytes(MaxAssistantAvatarBytes - 8)
	if len(raw) != MaxAssistantAvatarBytes {
		t.Fatalf("fixture size = %d", len(raw))
	}
	got, err := ValidateAssistantAvatar(dataURL("image/png", raw))
	if err != nil {
		t.Fatalf("exactly-at-limit avatar should be accepted: %v", err)
	}
	if got == "" {
		t.Fatal("canonical url empty")
	}
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func truncate(s string) string {
	if len(s) > 80 {
		return s[:80] + "…"
	}
	return s
}

package calico

// HTTP-level contracts for the restrained custom assistant identity (#t17083):
// defaults + auth, name/avatar round-trip with kv persistence, *string
// presence semantics (absent = unchanged, present-empty = clear), reset,
// and the 400 error codes for the strict MIME/size/name validation.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func identityGetView(t *testing.T, h *testAPIHub) IdentityView {
	t.Helper()
	resp, raw := h.doOwner("GET", "/api/identity", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/identity status=%d body=%s", resp.StatusCode, raw)
	}
	var v IdentityView
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode IdentityView: %v raw=%s", err, raw)
	}
	return v
}

func identityPost(t *testing.T, h *testAPIHub, body map[string]any) (int, map[string]any, IdentityView) {
	t.Helper()
	resp, raw := h.doOwner("POST", "/api/identity", body)
	var decoded map[string]any
	_ = json.Unmarshal(raw, &decoded)
	var v IdentityView
	_ = json.Unmarshal(raw, &v)
	return resp.StatusCode, decoded, v
}

func TestIdentityAPIDefaultsAndAuth(t *testing.T) {
	t.Parallel()
	h := newTestAPIHub(t, "IdentityDefaults")

	// The owner surface requires the master token (or a paired device cookie).
	req, err := http.NewRequest(http.MethodGet, h.http.URL+"/api/identity", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatalf("unauthenticated GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/identity without token expected 401, got %d", resp.StatusCode)
	}

	v := identityGetView(t, h)
	if v.Name != DefaultAssistantName {
		t.Fatalf("default effective name = %q, want %q", v.Name, DefaultAssistantName)
	}
	if v.AssistantName != "" {
		t.Fatalf("default assistant_name must be empty (means default), got %q", v.AssistantName)
	}
	if v.AssistantAvatar != "" {
		t.Fatalf("default assistant_avatar must be empty (means border calico), got %q", v.AssistantAvatar)
	}
	if v.DefaultName != DefaultAssistantName || v.MaxNameRunes != MaxAssistantNameRunes || v.MaxAvatarBytes != MaxAssistantAvatarBytes {
		t.Fatalf("limits/defaults wrong: %+v", v)
	}
}

func TestIdentityAPISaveRoundTripPresenceClearAndReset(t *testing.T) {
	t.Parallel()
	h := newTestAPIHub(t, "IdentitySaveRoundTrip")

	validAvatar := dataURL("image/png", pngBytes(256))

	// 1) Save name (surrounding whitespace trimmed) + avatar together.
	code, errBody, v := identityPost(t, h, map[string]any{
		"assistant_name":   "  芙芙队长  ",
		"assistant_avatar": validAvatar,
	})
	if code != http.StatusOK {
		t.Fatalf("save name+avatar expected 200, got %d body=%v", code, errBody)
	}
	if v.AssistantName != "芙芙队长" || v.Name != "芙芙队长" {
		t.Fatalf("name not normalized/effective: view=%+v", v)
	}
	if !strings.HasPrefix(v.AssistantAvatar, "data:image/png;base64,") || v.AssistantAvatar == "" {
		t.Fatalf("avatar not canonical data URL: %.80q", v.AssistantAvatar)
	}
	canonAvatar := v.AssistantAvatar

	// Persisted in the dedicated kv rows.
	var storedName, storedAvatar string
	if err := h.sup.db.QueryRow(`SELECT v FROM kv WHERE k = ?`, kvIdentityName).Scan(&storedName); err != nil {
		t.Fatalf("read kv name: %v", err)
	}
	if err := h.sup.db.QueryRow(`SELECT v FROM kv WHERE k = ?`, kvIdentityAvatar).Scan(&storedAvatar); err != nil {
		t.Fatalf("read kv avatar: %v", err)
	}
	if storedName != "芙芙队长" || storedAvatar != canonAvatar {
		t.Fatalf("kv rows wrong: name=%q avatar-prefix=%.40q", storedName, storedAvatar)
	}

	// GET round-trips the same canonical view.
	if got := identityGetView(t, h); got.AssistantName != "芙芙队长" || got.Name != "芙芙队长" || got.AssistantAvatar != canonAvatar {
		t.Fatalf("GET after save mismatch: %+v", got)
	}

	// 2) Partial update: name only must leave the avatar untouched (pointer
	// presence semantics; absent field = unchanged).
	code, _, v = identityPost(t, h, map[string]any{"assistant_name": "阿牧"})
	if code != http.StatusOK {
		t.Fatalf("name-only save expected 200, got %d", code)
	}
	if v.Name != "阿牧" || v.AssistantName != "阿牧" || v.AssistantAvatar != canonAvatar {
		t.Fatalf("name-only update clobbered avatar: %+v", v)
	}

	// 3) Present-empty name clears the custom nickname back to "Calico" while
	// the avatar stays.
	code, _, v = identityPost(t, h, map[string]any{"assistant_name": ""})
	if code != http.StatusOK {
		t.Fatalf("clear name expected 200, got %d", code)
	}
	if v.AssistantName != "" || v.Name != DefaultAssistantName || v.AssistantAvatar != canonAvatar {
		t.Fatalf("clear name wrong: %+v", v)
	}

	// 4) Present-empty avatar clears back to the default border-calico mark.
	code, _, v = identityPost(t, h, map[string]any{"assistant_avatar": ""})
	if code != http.StatusOK {
		t.Fatalf("clear avatar expected 200, got %d", code)
	}
	if v.AssistantAvatar != "" || v.Name != DefaultAssistantName {
		t.Fatalf("clear avatar wrong: %+v", v)
	}

	// 5) Re-set both, then reset:true clears both in one call.
	code, _, _ = identityPost(t, h, map[string]any{
		"assistant_name":   "重置前昵称",
		"assistant_avatar": canonAvatar,
	})
	if code != http.StatusOK {
		t.Fatalf("re-set expected 200, got %d", code)
	}
	code, _, v = identityPost(t, h, map[string]any{"reset": true})
	if code != http.StatusOK {
		t.Fatalf("reset expected 200, got %d", code)
	}
	if v.AssistantName != "" || v.Name != DefaultAssistantName || v.AssistantAvatar != "" {
		t.Fatalf("reset did not clear both: %+v", v)
	}
	var kvName, kvAvatar string
	_ = h.sup.db.QueryRow(`SELECT v FROM kv WHERE k = ?`, kvIdentityName).Scan(&kvName)
	_ = h.sup.db.QueryRow(`SELECT v FROM kv WHERE k = ?`, kvIdentityAvatar).Scan(&kvAvatar)
	if kvName != "" || kvAvatar != "" {
		t.Fatalf("reset kv rows must be empty strings, got name=%q avatar=%q", kvName, kvAvatar)
	}

	// 6) reset runs first and explicit fields in the same body still apply.
	code, _, v = identityPost(t, h, map[string]any{"reset": true, "assistant_name": "重置后新名"})
	if code != http.StatusOK {
		t.Fatalf("reset+name expected 200, got %d", code)
	}
	if v.Name != "重置后新名" || v.AssistantAvatar != "" {
		t.Fatalf("reset+explicit name wrong: %+v", v)
	}
}

func TestIdentityAPIRejectsInvalidNameAndAvatarWithoutMutation(t *testing.T) {
	t.Parallel()
	h := newTestAPIHub(t, "IdentityValidation")

	goodAvatar := dataURL("image/webp", webpBytes(128))
	code, _, v := identityPost(t, h, map[string]any{
		"assistant_name":   "稳定昵称",
		"assistant_avatar": goodAvatar,
	})
	if code != http.StatusOK {
		t.Fatalf("seed valid identity: %d", code)
	}
	goodCanon := v.AssistantAvatar

	// Name: 33 runes (CJK counts runes) -> 400 assistant_name_invalid.
	code, errBody, _ := identityPost(t, h, map[string]any{"assistant_name": strings.Repeat("狗", MaxAssistantNameRunes+1)})
	if code != http.StatusBadRequest || errBody["error"] != "assistant_name_invalid" {
		t.Fatalf("overlong name expected 400 assistant_name_invalid, got code=%d body=%v", code, errBody)
	}
	// Control characters are rejected too.
	code, errBody, _ = identityPost(t, h, map[string]any{"assistant_name": "Calico\nAdmin"})
	if code != http.StatusBadRequest || errBody["error"] != "assistant_name_invalid" {
		t.Fatalf("control-char name expected 400 assistant_name_invalid, got code=%d body=%v", code, errBody)
	}

	evilSVG := `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><script>alert(2)</script></svg>`
	badAvatars := map[string]string{
		"svg data url":             dataURL("image/svg+xml", []byte(evilSVG)),
		"svg utf8 data":            "data:image/svg+xml;utf8," + evilSVG,
		"https url":                "https://evil.example.com/avatar.png",
		"http url":                 "http://127.0.0.1:9/avatar.png",
		"protocol relative":        "//evil.example.com/a.png",
		"root relative path":       "/avatars/evil.png",
		"bare path":                "avatars/evil.png",
		"javascript url":           "javascript:alert(1)",
		"html data url":            dataURL("text/html", []byte("<script>alert(1)</script>")),
		"gif mime":                 dataURL("image/gif", []byte("GIF89a\x01\x00\x01\x00")),
		"png mime with jpeg magic": dataURL("image/png", jpegBytes(128)),
		"jpeg mime with png magic": dataURL("image/jpeg", pngBytes(128)),
		"webp mime with png magic": dataURL("image/webp", pngBytes(128)),
		"oversized decoded":        dataURL("image/png", pngBytes(MaxAssistantAvatarBytes+1)),
		"bad base64":               "data:image/png;base64,!!!not-base64!!!",
		"missing base64 marker":    "data:image/png," + strings.Repeat("A", 32),
		"plain text":               "not a data url at all",
	}
	for label, bad := range badAvatars {
		label, bad := label, bad
		t.Run(label, func(t *testing.T) {
			code, errBody, _ := identityPost(t, h, map[string]any{"assistant_avatar": bad})
			if code != http.StatusBadRequest {
				t.Fatalf("bad avatar (%s) expected 400, got %d", label, code)
			}
			if errBody["error"] != "assistant_avatar_invalid" {
				t.Fatalf("bad avatar (%s) error code = %v, want assistant_avatar_invalid", label, errBody["error"])
			}
		})
	}

	// Every rejected write must leave the previously stored identity intact.
	got := identityGetView(t, h)
	if got.AssistantName != "稳定昵称" || got.AssistantAvatar != goodCanon {
		t.Fatalf("failed validation mutated stored identity: name=%q avatar=%.60q", got.AssistantName, got.AssistantAvatar)
	}

	// Exactly-at-cap decoded payload is accepted (8-byte signature + 65528 pad
	// = 65536 bytes).
	atCap := dataURL("image/png", pngBytes(MaxAssistantAvatarBytes-8))
	code, errBody, v = identityPost(t, h, map[string]any{"assistant_avatar": atCap})
	if code != http.StatusOK {
		t.Fatalf("avatar exactly at %d bytes must be accepted, got %d body=%v", MaxAssistantAvatarBytes, code, errBody)
	}
	if v.AssistantAvatar == "" {
		t.Fatal("at-cap avatar view empty")
	}
}

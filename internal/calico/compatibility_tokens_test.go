package calico

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// Compatibility guarantees across the rename: cookie names and webhook keys
// stay derived from the pre-rename salt, and legacy-prefixed environment
// variables never reach plugins. The legacy identifier is only referenced
// through legacyName.

func TestCompatLegacyNameConstant(t *testing.T) {
	if legacyName == "" || legacyName != strings.ToLower(legacyName) || strings.EqualFold(legacyName, "calico") {
		t.Fatalf("legacyName must be the lowercase pre-rename identifier, got %q", legacyName)
	}
}

func TestCompatCookieNameUsesLegacySalt(t *testing.T) {
	for _, master := range []string{"master-token", "0123456789abcdef0123456789abcdef"} {
		sum := sha256.Sum256([]byte(legacyName + "-cookie:" + master))
		want := "calico_token_" + hex.EncodeToString(sum[:4])
		if got := cookieNameForToken(master); got != want {
			t.Errorf("cookieNameForToken(%q) = %q, want %q; already-issued cookies would no longer match", master, got, want)
		}
	}
}

func TestCompatHookKeyUsesLegacySalt(t *testing.T) {
	for _, token := range []string{"server-token", "0123456789abcdef0123456789abcdef"} {
		h := sha256.Sum256([]byte(legacyName + "-hooks:" + token))
		want := hex.EncodeToString(h[:12])
		s := &Server{token: token}
		if got := s.hookKey(); got != want {
			t.Errorf("hookKey() with token %q = %q, want %q; already-registered webhooks would break", token, got, want)
		}
	}
}

func TestCompatLegacyEnvNeverReachesPlugins(t *testing.T) {
	prefix := strings.ToUpper(legacyName) + "_"
	for _, key := range []string{
		prefix + "TOKEN",
		prefix + "HOME",
		prefix + "AUTO_APPROVE_ALL",
		prefix + "SOMETHING_NEW",
		strings.ToLower(prefix) + "token",
	} {
		if !isCalicoSecretEnvKey(key) {
			t.Errorf("isCalicoSecretEnvKey(%q) = false, want true", key)
		}
		if !isHubSensitiveEnvKey(key) {
			t.Errorf("isHubSensitiveEnvKey(%q) = false, want true", key)
		}
	}
}

func TestCompatCalicoEnvForPlugins(t *testing.T) {
	if isCalicoSecretEnvKey("CALICO_HOME") {
		t.Error(`isCalicoSecretEnvKey("CALICO_HOME") = true, want false; plugins need it as the bridge`)
	}
	for _, key := range []string{"CALICO_TOKEN", "calico_token", "CALICO_AUTO_APPROVE_ALL"} {
		if !isCalicoSecretEnvKey(key) {
			t.Errorf("isCalicoSecretEnvKey(%q) = false, want true", key)
		}
	}
	if !isHubSensitiveEnvKey("CALICO_TOKEN") {
		t.Error(`isHubSensitiveEnvKey("CALICO_TOKEN") = false, want true`)
	}
}

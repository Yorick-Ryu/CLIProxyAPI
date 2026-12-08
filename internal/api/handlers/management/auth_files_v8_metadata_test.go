package management

import (
	"testing"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestExtractV8CredentialConfigFieldsExcludesSecrets(t *testing.T) {
	a := &coreauth.Auth{
		ID:       "codex-test.json",
		Provider: "codex",
		Metadata: map[string]any{
			"type":            "codex",
			"email":           "u@example.com",
			"account_id":      "acct-123",
			"plan_type":       "team",
			"proxy_url":       "socks5://172.18.0.1:11201",
			"websockets":      true,
			"disable_cooling": false,
			"priority":        10,
			"note":            "ok",
			"headers":         map[string]any{"User-Agent": "codex-cli/1.0"},
			"access_token":    "secret-at",
			"refresh_token":   "secret-rt",
			"id_token":        "secret-it",
		},
	}

	got := extractV8CredentialConfigFields(a)
	if got["account_id"] != "acct-123" || got["plan_type"] != "team" || got["proxy_url"] != "socks5://172.18.0.1:11201" {
		t.Fatalf("unexpected config fields: %#v", got)
	}
	if _, hasDisabled := got["disabled"]; hasDisabled {
		t.Fatalf("expected absent key 'disabled' to stay absent, got %#v", got)
	}
	for _, secretKey := range []string{"access_token", "refresh_token", "id_token", "type"} {
		if _, found := got[secretKey]; found {
			t.Fatalf("secret or non-config key %q must not be exposed", secretKey)
		}
	}
}

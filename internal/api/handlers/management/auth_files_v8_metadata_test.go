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
			"websockets":      true,
			"disable_cooling": false,
			"priority":        10,
			"note":            "ok",
			"access_token":    "secret-at",
			"refresh_token":   "secret-rt",
			"id_token":        "secret-it",
		},
	}

	got := extractV8CredentialConfigFields(a)
	if got["account_id"] != "acct-123" || got["plan_type"] != "team" {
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

func TestV8CredentialListProjectsProxyEndpointWithoutSecrets(t *testing.T) {
	for _, tt := range []struct {
		name, proxyURL, metadataKey, want string
	}{
		{name: "IPv4 with credentials", metadataKey: "proxy_url", proxyURL: "socks5://fixture:fixture@192.0.2.4:1080", want: "192.0.2.4:1080"},
		{name: "IPv6 with credentials", metadataKey: "proxy-url", proxyURL: "https://fixture:fixture@[2001:db8::1]:9443", want: "[2001:db8::1]:9443"},
		{name: "implicit HTTPS port", metadataKey: "proxy_url", proxyURL: "https://192.0.2.4", want: "192.0.2.4:443"},
		{name: "hostname", metadataKey: "proxy_url", proxyURL: "socks5://fixture:fixture@proxy.example:1080"},
		{name: "direct", metadataKey: "proxy_url", proxyURL: "direct"},
		{name: "invalid port", metadataKey: "proxy_url", proxyURL: "http://192.0.2.4:65536"},
		{name: "headers only"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			auth := &coreauth.Auth{
				ID: "test.json", Provider: "codex",
				Attributes: map[string]string{"path": t.TempDir() + "/test.json"},
				Metadata: map[string]any{
					"account_id": "account-fixture",
					"plan_type":  "team",
				},
			}
			if tt.metadataKey != "" {
				auth.Metadata[tt.metadataKey] = tt.proxyURL
			} else {
				auth.Metadata["headers"] = map[string]any{"Authorization": "fixture", "User-Agent": "fixture-cli"}
			}
			handler := &Handler{}
			got := handler.buildAuthFileEntry(auth, authFileQuotaContext{v8: true})
			if got["account_id"] != "account-fixture" || got["plan_type"] != "team" {
				t.Fatal("public summary fields were lost")
			}
			if endpoint, _ := got["proxy_endpoint"].(string); endpoint != tt.want {
				t.Fatalf("proxy_endpoint = %q, want %q", endpoint, tt.want)
			}
			for _, key := range []string{"headers", "proxy_url", "proxy-url", "config_fields"} {
				if _, found := got[key]; found {
					t.Errorf("list returned %s", key)
				}
			}
			if got := handler.buildAuthFileEntry(auth, authFileQuotaContext{}); got["proxy_endpoint"] != nil {
				t.Fatal("v0 list returned the v8 proxy summary")
			}
		})
	}
}

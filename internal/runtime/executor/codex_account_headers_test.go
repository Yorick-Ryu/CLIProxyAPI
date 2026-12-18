package executor

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func TestCodexCLIOriginatorAcrossTransports(t *testing.T) {
	const accountUA = "codex-tui/0.177.3 (Debian 12; x86_64) kitty (codex-tui; 0.177.3)"
	const execUA = "codex_exec/0.177.3 (Debian 12; x86_64) kitty (codex_exec; 0.177.3)"
	for _, transport := range []string{"http", "websocket"} {
		for _, stream := range []bool{false, true} {
			name := transport + map[bool]string{true: "/stream", false: "/execute"}[stream]
			t.Run(name, func(t *testing.T) {
				server, captured, _ := newCodexHostedImageTestServer(t, transport)
				auth := codexOAuthTestAuth(server.URL)
				auth.Attributes["header:User-Agent"] = accountUA
				auth.Attributes["header:Version"] = "0.177.3"
				auth.Attributes["header:Originator"] = "codex-tui"
				for _, tc := range []struct {
					client, want, ua string
					filter           bool
				}{
					{"codex_exec", "codex_exec", execUA, false},
					{"codex-tui", "codex-tui", accountUA, false},
					{"Codex Desktop", "codex-tui", accountUA, false},
					{"codex_exec", "codex-tui", accountUA, true},
				} {
					cfg := &config.Config{}
					if tc.filter {
						cfg.Payload.Filter = []config.PayloadFilterRule{{
							Models: []config.PayloadModelRule{{Name: "*"}}, Params: []string{"client_metadata.originator"},
						}}
					}
					ctx := t.Context()
					var executor cliproxyauth.ProviderExecutor = NewCodexExecutor(cfg)
					if transport == "websocket" {
						executor = NewCodexWebsocketsExecutor(cfg)
						ctx = cliproxyexecutor.WithDownstreamWebsocket(ctx)
					}
					req, opts := codexTestRequest()
					opts.Stream = stream
					opts.Headers = http.Header{
						"Originator": {tc.client},
						"User-Agent": {tc.client + "/0.179.0 (Mac OS 27; arm64) client-term (" + tc.client + "; 0.179.0)"},
					}
					req.Payload, _ = ojson.SetBytes(req.Payload, "client_metadata.originator", tc.client)
					if stream {
						result, err := executor.ExecuteStream(ctx, auth, req, opts)
						if err != nil {
							t.Fatal(err)
						}
						if _, err = drainChunks(result); err != nil {
							t.Fatal(err)
						}
					} else if _, err := executor.Execute(ctx, auth, req, opts); err != nil {
						t.Fatal(err)
					}
					got := <-captured
					if got.headers.Get("User-Agent") != tc.ua || got.headers.Get("Originator") != tc.want || got.headers.Get("Version") != "0.177.3" {
						t.Fatalf("%s filter=%t: unexpected UA %q, origin %q or version %q", tc.client, tc.filter, got.headers.Get("User-Agent"), got.headers.Get("Originator"), got.headers.Get("Version"))
					}
					meta := ojson.GetBytes(got.body, "client_metadata.originator")
					if tc.filter && meta.Exists() || !tc.filter && meta.String() != tc.client {
						t.Fatalf("%s filter=%t: unexpected body origin %q", tc.client, tc.filter, meta.String())
					}
					if auth.Attributes["header:User-Agent"] != accountUA || auth.Attributes["header:Originator"] != "codex-tui" || opts.Headers.Get("Originator") != tc.client {
						t.Fatal("mutated the account or the incoming request")
					}
				}
			})
		}
	}
}

func TestCodexDefaultLinuxTUIIdentity(t *testing.T) {
	cfg := &config.Config{}
	auth := &cliproxyauth.Auth{ID: "linux-default", Provider: "codex"}
	request, _ := http.NewRequest(http.MethodPost, "https://chatgpt.com/backend-api/codex/responses", nil)
	applyCodexHeadersFromSources(request, auth, "", true, cfg, nil)
	ws := applyCodexWebsocketHeaders(context.Background(), http.Header{}, auth, "", cfg, true, nil)
	for _, headers := range []http.Header{request.Header, ws} {
		if !strings.Contains(headers.Get("User-Agent"), "(Ubuntu 24.4.0; x86_64) xterm-256color") || headers.Get("Originator") != "codex-tui" {
			t.Fatalf("default identity %q / %q", headers.Get("User-Agent"), headers.Get("Originator"))
		}
	}
	cfg.CodexHeaderDefaults.UserAgent = "custom-client/1.0"
	applyCodexHeadersFromSources(request, auth, "", true, cfg, nil)
	if request.Header.Get("User-Agent") != "custom-client/1.0" {
		t.Fatal("explicit UA overridden by Linux default")
	}
}

func TestCodexPersistedAccountHeadersAcrossTransports(t *testing.T) {
	cfg := &config.Config{}
	cfg.CodexHeaderDefaults.UserAgent = "global/1"
	cfg.CodexHeaderDefaults.Version = "0.999.0"
	authA := &cliproxyauth.Auth{ID: "account-a", Provider: "codex", Attributes: map[string]string{
		"header:User-Agent": "codex-tui/0.163.0 (Debian 12.0.0; x86_64) kitty (codex-tui; 0.163.0)",
		"header:Version":    "0.163.0", "header:Originator": "codex-tui",
	}}
	authB := &cliproxyauth.Auth{ID: "account-b", Provider: "codex", Attributes: map[string]string{
		"header:User-Agent": "codex-tui/0.162.1 (Ubuntu 24.4.0; x86_64) Ghostty (codex-tui; 0.162.1)",
		"header:Version":    "0.162.1", "header:Originator": "account-b-origin",
	}}
	for _, auth := range []*cliproxyauth.Auth{authA, authB, authA} {
		for _, client := range []http.Header{nil, {"User-Agent": {"caller/2"}, "Version": {"0.888.0"}}} {
			request, _ := http.NewRequest(http.MethodPost, "https://chatgpt.com/backend-api/codex/responses", nil)
			applyCodexHeadersFromSources(request, auth, "", true, cfg, client)
			ws := applyCodexWebsocketHeaders(context.Background(), http.Header{}, auth, "", cfg, true, client)
			image, _ := http.NewRequest(http.MethodPost, "https://chatgpt.com/backend-api/codex/images/generations", nil)
			cfg.Codex.HTTPTLSProfile = "linux"
			applyCodexDirectImageHeaders(image, auth, "", true, cfg, client)
			applyCodexImageCompatibilityHeaders(image, auth, cfg, nil, client)
			for _, headers := range []http.Header{request.Header, ws, image.Header} {
				for _, name := range []string{"User-Agent", "Version", "Originator"} {
					if got, want := headers.Get(name), auth.Attributes["header:"+name]; got != want {
						t.Fatalf("%s = %q, want %q", name, got, want)
					}
				}
			}
		}
	}
}

package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestCodexResponsesContentEncodingMatchesBody(t *testing.T) {
	decoder, err := zstd.NewReader(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer decoder.Close()

	for _, compressed := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("compressed=%t/stream=%t", compressed, stream), func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, errRead := io.ReadAll(r.Body)
					if errRead != nil {
						t.Error(errRead)
					}
					var wantEncoding string
					if compressed {
						wantEncoding = "zstd"
						var errDecode error
						body, errDecode = decoder.DecodeAll(body, nil)
						if errDecode != nil {
							t.Error(errDecode)
						}
					}
					if got := r.Header.Get("Content-Encoding"); got != wantEncoding {
						t.Errorf("Content-Encoding = %q, want %q", got, wantEncoding)
					}
					if !json.Valid(body) {
						t.Error("upstream request body does not decode to JSON")
					}
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: "+codexCompletedEventBody+"\n\n")
				}))
				defer server.Close()

				auth := codexOAuthTestAuth(server.URL)
				auth.Attributes["header:Content-Encoding"] = "gzip"
				cfg := &config.Config{}
				cfg.Codex.RequestCompression.Enabled = compressed
				executor := NewCodexExecutor(cfg)
				req, opts := codexTestRequest()
				opts.Stream = stream
				if stream {
					result, err := executor.ExecuteStream(t.Context(), auth, req, opts)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := drainChunks(result); err != nil {
						t.Fatal(err)
					}
				} else if _, err := executor.Execute(t.Context(), auth, req, opts); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestCodexExecutorCacheHelper_RequestCompression(t *testing.T) {
	rawJSON := []byte(`{"model":"gpt-5-codex","input":"` + string(bytes.Repeat([]byte("compressible prompt "), 128)) + `"}`)
	req := cliproxyexecutor.Request{Model: "gpt-5-codex", Payload: rawJSON}
	oauth := &cliproxyauth.Auth{ID: "oauth-1", Provider: "codex"}

	tests := []struct {
		name           string
		headers        http.Header
		cfg            *config.Config
		auth           *cliproxyauth.Auth
		url            string
		wantCompressed bool
	}{
		{
			name: "disabled",
			cfg: &config.Config{Codex: config.CodexConfig{RequestCompression: config.CodexRequestCompressionConfig{
				Enabled:  false,
				MinBytes: 1,
			}}},
			auth: oauth,
		},
		{
			name: "oauth above threshold",
			cfg: &config.Config{Codex: config.CodexConfig{RequestCompression: config.CodexRequestCompressionConfig{
				Enabled:  true,
				MinBytes: 1,
			}}},
			auth:           oauth,
			wantCompressed: true,
		},
		{
			name: "api key",
			cfg: &config.Config{Codex: config.CodexConfig{RequestCompression: config.CodexRequestCompressionConfig{
				Enabled:  true,
				MinBytes: 1,
			}}},
			auth: &cliproxyauth.Auth{Provider: "codex", Attributes: map[string]string{"api_key": "test-key"}},
		},
		{
			name: "API key classified by attributes",
			cfg:  &config.Config{Codex: config.CodexConfig{RequestCompression: config.CodexRequestCompressionConfig{Enabled: true}}},
			auth: &cliproxyauth.Auth{Provider: "codex", Attributes: map[string]string{cliproxyauth.AttributeAuthKind: cliproxyauth.AuthKindAPIKey}},
		},
		{
			name: "API key classified by metadata",
			cfg:  &config.Config{Codex: config.CodexConfig{RequestCompression: config.CodexRequestCompressionConfig{Enabled: true}}},
			auth: &cliproxyauth.Auth{Provider: "codex", Metadata: map[string]any{cliproxyauth.AttributeAuthKind: cliproxyauth.AuthKindAPIKey}},
		},
		{
			name: "SIWC attributes",
			cfg:  &config.Config{Codex: config.CodexConfig{RequestCompression: config.CodexRequestCompressionConfig{Enabled: true}}},
			auth: &cliproxyauth.Auth{Provider: "codex", Attributes: map[string]string{"use_siwc": "true"}},
		},
		{
			name: "SIWC metadata",
			cfg:  &config.Config{Codex: config.CodexConfig{RequestCompression: config.CodexRequestCompressionConfig{Enabled: true}}},
			auth: &cliproxyauth.Auth{Provider: "codex", Metadata: map[string]any{"use_siwc": true}},
		},
		{
			name:           "Codex client bypasses SIWC and keeps native compression",
			cfg:            &config.Config{Codex: config.CodexConfig{RequestCompression: config.CodexRequestCompressionConfig{Enabled: true}}},
			auth:           &cliproxyauth.Auth{Provider: "codex", Metadata: map[string]any{"use_siwc": true}},
			headers:        http.Header{"User-Agent": {"codex-tui/0.162.0"}},
			wantCompressed: true,
		},
		{
			name:    "Other client retains SIWC without native compression",
			cfg:     &config.Config{Codex: config.CodexConfig{RequestCompression: config.CodexRequestCompressionConfig{Enabled: true}}},
			auth:    &cliproxyauth.Auth{Provider: "codex", Metadata: map[string]any{"use_siwc": true}},
			headers: http.Header{"User-Agent": {"curl/8.7.1"}},
		},
		{
			name: "legacy compact",
			cfg:  &config.Config{Codex: config.CodexConfig{RequestCompression: config.CodexRequestCompressionConfig{Enabled: true}}},
			auth: oauth,
			url:  "https://chatgpt.com/backend-api/codex/responses/compact",
		},
		{
			name: "below threshold",
			cfg: &config.Config{Codex: config.CodexConfig{RequestCompression: config.CodexRequestCompressionConfig{
				Enabled:  true,
				MinBytes: len(rawJSON) + 1,
			}}},
			auth: oauth,
		},
		{
			name: "zero threshold compresses every request like Codex",
			cfg: &config.Config{Codex: config.CodexConfig{RequestCompression: config.CodexRequestCompressionConfig{
				Enabled:  true,
				MinBytes: 0,
			}}},
			auth:           oauth,
			wantCompressed: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor := NewCodexExecutor(tt.cfg)
			url := tt.url
			if url == "" {
				url = "https://example.com/responses"
			}
			httpReq, upstreamBody, _, err := executor.cacheHelper(context.Background(), sdktranslator.FromString("openai-response"), url, tt.auth, req, req.Payload, rawJSON, tt.headers)
			if err != nil {
				t.Fatalf("cacheHelper error: %v", err)
			}
			wireBody, errRead := io.ReadAll(httpReq.Body)
			if errRead != nil {
				t.Fatalf("read request body: %v", errRead)
			}
			if !bytes.Equal(upstreamBody, rawJSON) {
				t.Fatalf("logged upstream body changed: got %d bytes, want %d", len(upstreamBody), len(rawJSON))
			}
			if got := httpReq.ContentLength; got != int64(len(wireBody)) {
				t.Fatalf("ContentLength = %d, want %d", got, len(wireBody))
			}

			if !tt.wantCompressed {
				if got := httpReq.Header.Get("Content-Encoding"); got != "" {
					t.Fatalf("Content-Encoding = %q, want empty", got)
				}
				if !bytes.Equal(wireBody, upstreamBody) {
					t.Fatalf("wire body differs without compression")
				}
				return
			}

			if got := httpReq.Header.Get("Content-Encoding"); got != "zstd" {
				t.Fatalf("Content-Encoding = %q, want zstd", got)
			}
			if bytes.Equal(wireBody, upstreamBody) {
				t.Fatalf("wire body was not compressed")
			}
			decoder, errDecoder := zstd.NewReader(bytes.NewReader(wireBody))
			if errDecoder != nil {
				t.Fatalf("create zstd decoder: %v", errDecoder)
			}
			decoded, errDecode := io.ReadAll(decoder)
			decoder.Close()
			if errDecode != nil {
				t.Fatalf("decode zstd request body: %v", errDecode)
			}
			if !bytes.Equal(decoded, upstreamBody) {
				t.Fatalf("decoded wire body differs from upstream body")
			}
		})
	}
}

func TestCodexExecutorCacheHelper_OpenAIChatCompletions_StablePromptCacheKeyFromAPIKey(t *testing.T) {
	recorder := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(recorder)
	ginCtx.Set("userApiKey", "test-api-key")

	ctx := context.WithValue(context.Background(), "gin", ginCtx)
	executor := &CodexExecutor{}
	rawJSON := []byte(`{"model":"gpt-5.3-codex","stream":true}`)
	req := cliproxyexecutor.Request{
		Model:   "gpt-5.3-codex",
		Payload: []byte(`{"model":"gpt-5.3-codex"}`),
	}
	url := "https://example.com/responses"

	httpReq, _, _, err := executor.cacheHelper(ctx, sdktranslator.FromString("openai"), url, nil, req, req.Payload, rawJSON)
	if err != nil {
		t.Fatalf("cacheHelper error: %v", err)
	}

	body, errRead := io.ReadAll(httpReq.Body)
	if errRead != nil {
		t.Fatalf("read request body: %v", errRead)
	}

	expectedKey := uuid.NewSHA1(uuid.NameSpaceOID, []byte("cli-proxy-api:codex:prompt-cache:test-api-key")).String()
	gotKey := ojson.GetBytes(body, "prompt_cache_key").String()
	if gotKey != expectedKey {
		t.Fatalf("prompt_cache_key = %q, want %q", gotKey, expectedKey)
	}
	if gotConversation := httpReq.Header.Get("Conversation_id"); gotConversation != "" {
		t.Fatalf("Conversation_id = %q, want empty", gotConversation)
	}
	if gotSession := httpReq.Header["Session-Id"]; len(gotSession) != 1 || gotSession[0] != expectedKey {
		t.Fatalf("Session-Id = %#v, want [%q]", gotSession, expectedKey)
	}
	if gotLegacySession := httpReq.Header.Get("Session_id"); gotLegacySession != "" {
		t.Fatalf("Session_id = %q, want empty", gotLegacySession)
	}

	httpReq2, _, _, err := executor.cacheHelper(ctx, sdktranslator.FromString("openai"), url, nil, req, req.Payload, rawJSON)
	if err != nil {
		t.Fatalf("cacheHelper error (second call): %v", err)
	}
	body2, errRead2 := io.ReadAll(httpReq2.Body)
	if errRead2 != nil {
		t.Fatalf("read request body (second call): %v", errRead2)
	}
	gotKey2 := ojson.GetBytes(body2, "prompt_cache_key").String()
	if gotKey2 != expectedKey {
		t.Fatalf("prompt_cache_key (second call) = %q, want %q", gotKey2, expectedKey)
	}
}

func TestCodexExecutorCacheHelper_UsesDerivedSessionUUID(t *testing.T) {
	t.Parallel()

	executor := &CodexExecutor{}
	req := cliproxyexecutor.Request{
		Model:    "gpt-5.4",
		Payload:  []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}]}`),
		Metadata: map[string]any{cliproxyexecutor.DerivedSessionIDMetadataKey: "ctx:v1:derived-root"},
	}
	expectedKey := helps.DerivedSessionUUID("codex", req.Metadata)

	httpReq, body, _, err := executor.cacheHelper(context.Background(), sdktranslator.FormatOpenAI, "https://example.com/responses", nil, req, req.Payload, []byte(`{"model":"gpt-5.4","stream":true}`))
	if err != nil {
		t.Fatalf("cacheHelper error: %v", err)
	}
	if got := ojson.GetBytes(body, "prompt_cache_key").String(); got != expectedKey {
		t.Fatalf("prompt_cache_key = %q, want %q", got, expectedKey)
	}
	if got := httpReq.Header.Get("Session-Id"); got != expectedKey {
		t.Fatalf("Session-Id = %q, want %q", got, expectedKey)
	}
	if _, errParse := uuid.Parse(expectedKey); errParse != nil {
		t.Fatalf("derived prompt cache key %q is not a UUID: %v", expectedKey, errParse)
	}
}

func TestCodexExecutorCacheHelper_ClaudeUsesClaudeCodeSessionID(t *testing.T) {
	executor := &CodexExecutor{}
	ctx := context.Background()
	url := "https://example.com/responses"
	rawJSON := []byte(`{"model":"gpt-5.4","stream":true}`)
	firstReq := cliproxyexecutor.Request{
		Model: "gpt-5.4-claude-cache-session",
		Payload: []byte(`{
			"model":"gpt-5.4",
			"metadata":{"user_id":"{\"device_id\":\"device-a\",\"account_uuid\":\"\",\"session_id\":\"cache-session-1\"}"},
			"messages":[{"role":"user","content":[{"type":"text","text":"first"}]}]
		}`),
	}
	secondReq := cliproxyexecutor.Request{
		Model: "gpt-5.4-claude-cache-session",
		Payload: []byte(`{
			"model":"gpt-5.4",
			"metadata":{"user_id":"{\"device_id\":\"device-b\",\"account_uuid\":\"\",\"session_id\":\"cache-session-1\"}"},
			"messages":[{"role":"user","content":[{"type":"text","text":"next"}]}]
		}`),
	}

	firstHTTPReq, _, _, err := executor.cacheHelper(ctx, sdktranslator.FromString("claude"), url, nil, firstReq, firstReq.Payload, rawJSON)
	if err != nil {
		t.Fatalf("cacheHelper first error: %v", err)
	}
	secondHTTPReq, _, _, err := executor.cacheHelper(ctx, sdktranslator.FromString("claude"), url, nil, secondReq, secondReq.Payload, rawJSON)
	if err != nil {
		t.Fatalf("cacheHelper second error: %v", err)
	}

	firstBody, errRead := io.ReadAll(firstHTTPReq.Body)
	if errRead != nil {
		t.Fatalf("read first request body: %v", errRead)
	}
	secondBody, errRead := io.ReadAll(secondHTTPReq.Body)
	if errRead != nil {
		t.Fatalf("read second request body: %v", errRead)
	}
	firstKey := ojson.GetBytes(firstBody, "prompt_cache_key").String()
	secondKey := ojson.GetBytes(secondBody, "prompt_cache_key").String()
	if firstKey == "" {
		t.Fatalf("first prompt_cache_key is empty; body=%s", string(firstBody))
	}
	if secondKey != firstKey {
		t.Fatalf("same Claude Code session_id produced different prompt_cache_key: first=%q second=%q", firstKey, secondKey)
	}
	if gotSession := firstHTTPReq.Header["Session-Id"]; len(gotSession) != 1 || gotSession[0] != firstKey {
		t.Fatalf("first Session-Id = %#v, want [%q]", gotSession, firstKey)
	}
	if gotSession := secondHTTPReq.Header["Session-Id"]; len(gotSession) != 1 || gotSession[0] != firstKey {
		t.Fatalf("second Session-Id = %#v, want [%q]", gotSession, firstKey)
	}
}

func TestCodexExecutorCacheHelper_ClaudeRejectsBareUserID(t *testing.T) {
	executor := &CodexExecutor{}
	req := cliproxyexecutor.Request{
		Model:   "gpt-5.4-claude-cache-bare-user",
		Payload: []byte(`{"model":"gpt-5.4","metadata":{"user_id":"same-user-across-chats"},"messages":[{"role":"user","content":[{"type":"text","text":"first"}]}]}`),
	}

	httpReq, _, _, err := executor.cacheHelper(context.Background(), sdktranslator.FromString("claude"), "https://example.com/responses", nil, req, req.Payload, []byte(`{"model":"gpt-5.4","stream":true}`))
	if err != nil {
		t.Fatalf("cacheHelper error: %v", err)
	}

	body, errRead := io.ReadAll(httpReq.Body)
	if errRead != nil {
		t.Fatalf("read request body: %v", errRead)
	}
	if got := ojson.GetBytes(body, "prompt_cache_key").String(); got != "" {
		t.Fatalf("bare metadata.user_id must not create prompt_cache_key, got %q; body=%s", got, string(body))
	}
	if got := httpReq.Header["Session-Id"]; len(got) != 0 {
		t.Fatalf("bare metadata.user_id must not create Session-Id, got %#v", got)
	}
	if got := httpReq.Header.Get("Session_id"); got != "" {
		t.Fatalf("bare metadata.user_id must not create Session_id, got %q", got)
	}
}

func TestApplyCodexHeadersUsesAccountHeaderForOAuth(t *testing.T) {
	httpReq := httptest.NewRequest("POST", "https://example.com/responses", nil)
	auth := &cliproxyauth.Auth{
		Provider: "codex",
		Metadata: map[string]any{"account_id": "acct-1"},
	}

	applyCodexHeaders(httpReq, auth, "oauth-token", true, nil)

	if got := httpReq.Header.Get("Chatgpt-Account-Id"); got != "acct-1" {
		t.Fatalf("Chatgpt-Account-Id = %q, want acct-1", got)
	}
}

func TestCodexExecutorCacheHelper_ClaudeUsesSessionHeader(t *testing.T) {
	executor := &CodexExecutor{}
	recorder := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(recorder)
	ginCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	ginCtx.Request.Header.Set(helps.ClaudeCodeSessionHeader, "cache-session-header")
	ctx := context.WithValue(context.Background(), "gin", ginCtx)

	firstReq := cliproxyexecutor.Request{
		Model:   "gpt-5.4-claude-cache-header",
		Payload: []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":[{"type":"text","text":"first"}]}]}`),
	}
	secondReq := cliproxyexecutor.Request{
		Model:   "gpt-5.4-claude-cache-header",
		Payload: []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":[{"type":"text","text":"next"}]}]}`),
	}
	rawJSON := []byte(`{"model":"gpt-5.4","stream":true}`)
	url := "https://example.com/responses"

	firstHTTPReq, _, _, err := executor.cacheHelper(ctx, sdktranslator.FromString("claude"), url, nil, firstReq, firstReq.Payload, rawJSON)
	if err != nil {
		t.Fatalf("cacheHelper first error: %v", err)
	}
	secondHTTPReq, _, _, err := executor.cacheHelper(ctx, sdktranslator.FromString("claude"), url, nil, secondReq, secondReq.Payload, rawJSON)
	if err != nil {
		t.Fatalf("cacheHelper second error: %v", err)
	}

	firstBody, errRead := io.ReadAll(firstHTTPReq.Body)
	if errRead != nil {
		t.Fatalf("read first request body: %v", errRead)
	}
	secondBody, errRead := io.ReadAll(secondHTTPReq.Body)
	if errRead != nil {
		t.Fatalf("read second request body: %v", errRead)
	}
	firstKey := ojson.GetBytes(firstBody, "prompt_cache_key").String()
	secondKey := ojson.GetBytes(secondBody, "prompt_cache_key").String()
	if firstKey == "" {
		t.Fatalf("first prompt_cache_key is empty; body=%s", string(firstBody))
	}
	if secondKey != firstKey {
		t.Fatalf("same Claude Code session header produced different prompt_cache_key: first=%q second=%q", firstKey, secondKey)
	}
}

func TestCodexExecutorCacheHelper_ClaudeAgentScopeUsesResolvedModelAcrossHTTPAndWebsocket(t *testing.T) {
	executor := &CodexExecutor{}
	url := "https://example.com/responses"
	req := cliproxyexecutor.Request{
		Model:   "requested-alias-high",
		Payload: []byte(`{"model":"requested-alias","messages":[{"role":"user","content":"hello"}]}`),
	}
	rootHeaders := http.Header{}
	rootHeaders.Set(helps.ClaudeCodeSessionHeader, "resolved-model-session")
	childHeaders := rootHeaders.Clone()
	childHeaders.Set(helps.ClaudeCodeAgentHeader, "agent-a")
	rawJSON := []byte(`{"model":"gpt-5.4","stream":true}`)

	rootRequest, _, _, errRoot := executor.cacheHelper(context.Background(), sdktranslator.FromString("claude"), url, nil, req, req.Payload, rawJSON, rootHeaders)
	if errRoot != nil {
		t.Fatalf("root cacheHelper error: %v", errRoot)
	}
	rootBody, errReadRoot := io.ReadAll(rootRequest.Body)
	if errReadRoot != nil {
		t.Fatalf("read root body: %v", errReadRoot)
	}
	rootKey := ojson.GetBytes(rootBody, "prompt_cache_key").String()

	childRequest, _, _, errChild := executor.cacheHelper(context.Background(), sdktranslator.FromString("claude"), url, nil, req, req.Payload, rawJSON, childHeaders)
	if errChild != nil {
		t.Fatalf("child cacheHelper error: %v", errChild)
	}
	childBody, errReadChild := io.ReadAll(childRequest.Body)
	if errReadChild != nil {
		t.Fatalf("read child body: %v", errReadChild)
	}
	childKey := ojson.GetBytes(childBody, "prompt_cache_key").String()
	if rootKey == "" || childKey == "" || rootKey == childKey {
		t.Fatalf("agent prompt keys are not isolated: root=%q child=%q", rootKey, childKey)
	}

	aliasReq := req
	aliasReq.Model = "another-local-alias-low"
	aliasRequest, _, _, errAlias := executor.cacheHelper(context.Background(), sdktranslator.FromString("claude"), url, nil, aliasReq, aliasReq.Payload, rawJSON, childHeaders)
	if errAlias != nil {
		t.Fatalf("alias cacheHelper error: %v", errAlias)
	}
	aliasBody, errReadAlias := io.ReadAll(aliasRequest.Body)
	if errReadAlias != nil {
		t.Fatalf("read alias body: %v", errReadAlias)
	}
	if aliasKey := ojson.GetBytes(aliasBody, "prompt_cache_key").String(); aliasKey != childKey {
		t.Fatalf("resolved model key fragmented by request alias: first=%q alias=%q", childKey, aliasKey)
	}

	websocketBody, _, errWebsocket := applyCodexPromptCacheHeadersWithContext(context.Background(), sdktranslator.FromString("claude"), aliasReq, rawJSON, childHeaders)
	if errWebsocket != nil {
		t.Fatalf("websocket prompt cache error: %v", errWebsocket)
	}
	if websocketKey := ojson.GetBytes(websocketBody, "prompt_cache_key").String(); websocketKey != childKey {
		t.Fatalf("HTTP/WebSocket prompt keys differ: http=%q websocket=%q", childKey, websocketKey)
	}
}

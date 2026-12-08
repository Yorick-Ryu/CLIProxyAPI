package executor

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const codexAccountIdentityNamespaceVersion = "v2"

// codexAccountIdentityState carries only an irreversible namespace. It never
// depends on the downstream API key or retains the upstream access token.
type codexAccountIdentityState struct {
	enabled                   bool
	namespace                 string
	originalPromptCacheKey    string
	promptCacheKey            string
	promptCacheKeyWasRemapped bool
}

func codexCredentialIdentitySource(auth *cliproxyauth.Auth) string {
	if auth == nil {
		return ""
	}
	if auth.Metadata != nil {
		accountID, _ := auth.Metadata["account_id"].(string)
		accountID = strings.TrimSpace(accountID)
		if accountID == "" {
			accountID, _ = auth.Metadata["chatgpt_account_id"].(string)
			accountID = strings.TrimSpace(accountID)
		}
		if accountID != "" {
			userID, _ := auth.Metadata["chatgpt_user_id"].(string)
			if userID = strings.TrimSpace(userID); userID != "" {
				return "account:" + accountID + ":user:" + userID
			}
			return "account:" + accountID
		}
	}
	if authID := strings.TrimSpace(auth.ID); authID != "" {
		return "auth:" + authID
	}
	return ""
}

func resolveCodexAccountIdentityState(auth *cliproxyauth.Auth) codexAccountIdentityState {
	if auth == nil || !strings.EqualFold(strings.TrimSpace(auth.Provider), "codex") || codexAuthUsesAPIKey(auth) {
		return codexAccountIdentityState{}
	}
	credentialSource := codexCredentialIdentitySource(auth)
	if credentialSource == "" {
		return codexAccountIdentityState{}
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{
		"cli-proxy-api",
		"codex-account-identity",
		codexAccountIdentityNamespaceVersion,
		"credential",
		credentialSource,
	}, ":")))
	return codexAccountIdentityState{
		enabled:   true,
		namespace: fmt.Sprintf("%x", sum[:16]),
	}
}

func codexAccountIdentityUUID(state codexAccountIdentityState, kind, raw string) string {
	raw = strings.TrimSpace(raw)
	if !state.enabled || state.namespace == "" || raw == "" {
		return raw
	}
	// Session and thread IDs can refer to the same CLI identity. Keep the
	// existing session namespace (and prompt cache keys) stable while preserving
	// equal input IDs across session, thread, and request metadata.
	if kind == "thread" {
		kind = "session"
	}
	// Codex window IDs encode the thread and context-window generation.
	// Scope the thread without discarding the generation or its wire format.
	if kind == "window" {
		if separator := strings.LastIndexByte(raw, ':'); separator > 0 && separator < len(raw)-1 {
			generation := raw[separator+1:]
			if strings.IndexFunc(generation, func(r rune) bool { return r < '0' || r > '9' }) == -1 {
				return codexAccountIdentityUUID(state, "thread", raw[:separator]) + ":" + generation
			}
		}
	}
	name := strings.Join([]string{
		"cli-proxy-api",
		"codex-account-identity",
		codexAccountIdentityNamespaceVersion,
		state.namespace,
		strings.TrimSpace(kind),
		raw,
	}, ":")
	return helps.CodexIdentityUUID(name, kind, raw)
}

var codexAccountIdentityBodyFields = []struct {
	path string
	kind string
}{
	{path: "client_metadata.installation_id", kind: "installation"},
	{path: "client_metadata.x-codex-installation-id", kind: "installation"},
	{path: "client_metadata.session_id", kind: "session"},
	{path: "client_metadata.session-id", kind: "session"},
	{path: "client_metadata.thread_id", kind: "thread"},
	{path: "client_metadata.thread-id", kind: "thread"},
	{path: "client_metadata.turn_id", kind: "turn"},
	{path: "client_metadata.turn-id", kind: "turn"},
	{path: "client_metadata.root_turn_id", kind: "turn"},
	{path: "client_metadata.parent_turn_id", kind: "turn"},
	{path: "client_metadata.parent_thread_id", kind: "thread"},
	{path: "client_metadata.x-codex-parent-thread-id", kind: "thread"},
	{path: "client_metadata.forked_from_thread_id", kind: "thread"},
	{path: "client_metadata.window_id", kind: "window"},
	{path: "client_metadata.context_window_id", kind: "context-window"},
	{path: "client_metadata.x-codex-window-id", kind: "window"},
	{path: "client_metadata.x-client-request-id", kind: "thread"},
}

var codexAccountIdentityTurnMetadataFields = []struct {
	path string
	kind string
}{
	{path: "installation_id", kind: "installation"},
	{path: "x-codex-installation-id", kind: "installation"},
	{path: "session_id", kind: "session"},
	{path: "session-id", kind: "session"},
	{path: "thread_id", kind: "thread"},
	{path: "thread-id", kind: "thread"},
	{path: "turn_id", kind: "turn"},
	{path: "turn-id", kind: "turn"},
	{path: "root_turn_id", kind: "turn"},
	{path: "parent_turn_id", kind: "turn"},
	{path: "parent_thread_id", kind: "thread"},
	{path: "x-codex-parent-thread-id", kind: "thread"},
	{path: "forked_from_thread_id", kind: "thread"},
	{path: "window_id", kind: "window"},
	{path: "context_window_id", kind: "context-window"},
	{path: "x-codex-window-id", kind: "window"},
	{path: "x-client-request-id", kind: "thread"},
}

func remapCodexAccountIdentityJSON(raw string, state codexAccountIdentityState) string {
	if !state.enabled || !ojson.Parse(raw).IsObject() {
		return raw
	}
	// Malformed metadata keeps the original sequential editor's behavior.
	if !ojson.Valid(raw) {
		for _, field := range codexAccountIdentityTurnMetadataFields {
			value := ojson.Get(raw, field.path)
			if value.Type != ojson.String || strings.TrimSpace(value.String()) == "" {
				continue
			}
			if updated, err := ojson.Set(raw, field.path, codexAccountIdentityUUID(state, field.kind, value.String())); err == nil {
				raw = updated
			}
		}
		return raw
	}
	var edits []helps.JSONValueReplacement
	for _, field := range codexAccountIdentityTurnMetadataFields {
		value := ojson.Get(raw, field.path)
		if value.Type != ojson.String || strings.TrimSpace(value.String()) == "" {
			continue
		}
		mapped := codexAccountIdentityUUID(state, field.kind, value.String())
		edits = append(edits, helps.JSONValueReplacement{Value: value, Raw: []byte(`"` + mapped + `"`)})
	}
	if len(edits) == 0 {
		return raw
	}
	updated, ok := helps.ReplaceJSONValues([]byte(raw), edits)
	if !ok {
		return raw
	}
	return string(updated)
}

// applyCodexAccountIdentityBody remaps existing client-owned identifiers into
// an account namespace. It preserves identity cardinality and does
// not synthesize fields that the client omitted.
func applyCodexAccountIdentityBody(ctx context.Context, auth *cliproxyauth.Auth, rawJSON []byte) ([]byte, codexAccountIdentityState) {
	state := resolveCodexAccountIdentityState(auth)
	if !state.enabled || len(rawJSON) == 0 || !util.ParseGJSONBytesNoCopy(rawJSON).IsObject() {
		return rawJSON, state
	}

	metadata := util.GetGJSONBytesNoCopy(rawJSON, "client_metadata")
	metadataJSON := metadata.Raw
	for _, field := range codexAccountIdentityBodyFields {
		path := strings.TrimPrefix(field.path, "client_metadata.")
		value := ojson.Get(metadataJSON, path)
		if value.Type != ojson.String || strings.TrimSpace(value.String()) == "" {
			continue
		}
		updated, err := ojson.Set(metadataJSON, path, codexAccountIdentityUUID(state, field.kind, value.String()))
		if err == nil {
			metadataJSON = updated
		}
	}

	if turnMetadata := strings.TrimSpace(ojson.Get(metadataJSON, "x-codex-turn-metadata").String()); turnMetadata != "" {
		metadataJSON, _ = ojson.Set(metadataJSON, "x-codex-turn-metadata", remapCodexAccountIdentityJSON(turnMetadata, state))
	}

	var edits []helps.JSONValueReplacement
	if metadataJSON != metadata.Raw {
		edits = append(edits, helps.JSONValueReplacement{Value: metadata, Raw: []byte(metadataJSON)})
	}
	cacheValue := util.GetGJSONBytesNoCopy(rawJSON, "prompt_cache_key")
	promptCacheKey := strings.TrimSpace(cacheValue.String())
	if promptCacheKey != "" {
		state.originalPromptCacheKey = strings.Clone(promptCacheKey)
		// Forks can inherit a parent's cache key while carrying their own session
		// identity. The mapping must not depend on the current request's session.
		state.promptCacheKey = codexAccountIdentityUUID(state, "session", promptCacheKey)
		if state.promptCacheKey != promptCacheKey {
			edits = append(edits, helps.JSONValueReplacement{Value: cacheValue, Raw: []byte(`"` + state.promptCacheKey + `"`)})
			state.promptCacheKeyWasRemapped = true
		}
	}
	// Collect history edits against the unchanged source, alongside metadata and
	// cache edits, so a long history does not copy the whole request per turn.
	if input := util.GetGJSONBytesNoCopy(rawJSON, "input"); input.IsArray() {
		input.ForEach(func(_, item ojson.Result) bool {
			value := item.Get("internal_chat_message_metadata_passthrough.turn_id")
			if value.Type == ojson.String && strings.TrimSpace(value.String()) != "" {
				mapped := codexAccountIdentityUUID(state, "turn", value.String())
				edits = append(edits, helps.JSONValueReplacement{Value: value, Raw: []byte(`"` + mapped + `"`)})
			}
			return true
		})
	}
	rawJSON, _ = helps.ReplaceJSONValues(rawJSON, edits)
	return rawJSON, state
}

// applyCodexAccountIdentityDoc remaps client-owned identifiers directly on doc
// without materializing an intermediate copy of the full request.
func applyCodexAccountIdentityDoc(ctx context.Context, auth *cliproxyauth.Auth, doc *ojson.Doc) codexAccountIdentityState {
	state := resolveCodexAccountIdentityState(auth)
	if !state.enabled || doc == nil || doc.Len() == 0 || !doc.Get("@this").IsObject() {
		return state
	}

	metadata := doc.Get("client_metadata")
	metadataJSON := metadata.Raw
	for _, field := range codexAccountIdentityBodyFields {
		path := strings.TrimPrefix(field.path, "client_metadata.")
		value := ojson.Get(metadataJSON, path)
		if value.Type != ojson.String || strings.TrimSpace(value.String()) == "" {
			continue
		}
		updated, err := ojson.Set(metadataJSON, path, codexAccountIdentityUUID(state, field.kind, value.String()))
		if err == nil {
			metadataJSON = updated
		}
	}

	if turnMetadata := strings.TrimSpace(ojson.Get(metadataJSON, "x-codex-turn-metadata").String()); turnMetadata != "" {
		metadataJSON, _ = ojson.Set(metadataJSON, "x-codex-turn-metadata", remapCodexAccountIdentityJSON(turnMetadata, state))
	}

	if metadataJSON != metadata.Raw {
		_ = doc.SetRawBytes("client_metadata", []byte(metadataJSON))
	}

	cacheValue := doc.Get("prompt_cache_key")
	promptCacheKey := strings.TrimSpace(cacheValue.String())
	if promptCacheKey != "" {
		state.originalPromptCacheKey = strings.Clone(promptCacheKey)
		state.promptCacheKey = codexAccountIdentityUUID(state, "session", promptCacheKey)
		if state.promptCacheKey != promptCacheKey {
			_ = doc.Set("prompt_cache_key", state.promptCacheKey)
			state.promptCacheKeyWasRemapped = true
		}
	}

	if input := doc.Get("input"); input.IsArray() {
		var idx int
		type turnEdit struct {
			idx    int
			mapped string
		}
		var turnEdits []turnEdit
		input.ForEach(func(_, item ojson.Result) bool {
			value := item.Get("internal_chat_message_metadata_passthrough.turn_id")
			if value.Type == ojson.String && strings.TrimSpace(value.String()) != "" {
				mapped := codexAccountIdentityUUID(state, "turn", value.String())
				if mapped != value.String() {
					turnEdits = append(turnEdits, turnEdit{idx: idx, mapped: mapped})
				}
			}
			idx++
			return true
		})
		for _, edit := range turnEdits {
			_ = doc.Set(fmt.Sprintf("input.%d.internal_chat_message_metadata_passthrough.turn_id", edit.idx), edit.mapped)
		}
	}
	return state
}

func codexAccountIdentitySessionValue(state codexAccountIdentityState, raw string) string {
	raw = strings.TrimSpace(raw)
	if state.promptCacheKeyWasRemapped && raw == state.originalPromptCacheKey {
		return state.promptCacheKey
	}
	return codexAccountIdentityUUID(state, "session", raw)
}

func applyCodexAccountIdentityHeaders(headers http.Header, state *codexAccountIdentityState) {
	if headers == nil || state == nil || !state.enabled {
		return
	}
	for _, field := range []struct {
		name string
		kind string
	}{
		{name: "X-Codex-Installation-Id", kind: "installation"},
		{name: "Thread-Id", kind: "thread"},
		{name: "X-Codex-Parent-Thread-Id", kind: "thread"},
		{name: "X-Codex-Window-Id", kind: "window"},
		// Native Codex uses its thread ID as the client request ID.
		{name: "X-Client-Request-Id", kind: "thread"},
	} {
		raw := strings.TrimSpace(headerValueCaseInsensitive(headers, field.name))
		if raw != "" {
			setHeaderCasePreserved(headers, field.name, codexAccountIdentityUUID(*state, field.kind, raw))
		}
	}
	if raw := codexSessionHeaderValue(headers); raw != "" {
		setCodexSessionHeaderCasePreserved(headers, "Session-Id", codexAccountIdentitySessionValue(*state, raw))
	}
	for _, name := range []string{"Conversation-Id", "Conversation_id"} {
		if raw := strings.TrimSpace(headerValueCaseInsensitive(headers, name)); raw != "" {
			setHeaderCasePreserved(headers, name, codexAccountIdentitySessionValue(*state, raw))
		}
	}
	if raw := strings.TrimSpace(headers.Get("X-Codex-Turn-Metadata")); raw != "" {
		headers.Set("X-Codex-Turn-Metadata", remapCodexAccountIdentityJSON(raw, *state))
	}
}

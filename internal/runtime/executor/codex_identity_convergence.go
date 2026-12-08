package executor

import (
	"net/http"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// codexIdentityConvergenceState contains one outbound Codex device + session
// identity snapshot. One snapshot is shared by body and header rewriting so a
// request cannot expose conflicting turn metadata.
type codexIdentityConvergenceState struct {
	enabled                    bool
	mode                       codexIdentityConvergenceMode
	installationID             string
	sessionID                  string
	threadID                   string
	turnID                     string
	windowID                   string
	windowOrdinal              string
	turnStartedAtUnixMs        int64
	originalBodySessionID      string
	promptCacheKeyWasConverged bool
}

type codexIdentityConvergenceMode string

const (
	codexIdentityConvergenceOff     codexIdentityConvergenceMode = "off"
	codexIdentityConvergenceDevice  codexIdentityConvergenceMode = "device"
	codexIdentityConvergenceSession codexIdentityConvergenceMode = "session"
	codexIdentityConvergenceFull    codexIdentityConvergenceMode = "full"
	codexIdentityConvergenceModeKey                              = "codex_fingerprint_mode"
)

func canonicalCodexIdentityConvergenceMode(raw string) codexIdentityConvergenceMode {
	switch codexIdentityConvergenceMode(strings.ToLower(strings.TrimSpace(raw))) {
	case codexIdentityConvergenceDevice, codexIdentityConvergenceSession, codexIdentityConvergenceFull:
		return codexIdentityConvergenceMode(strings.ToLower(strings.TrimSpace(raw)))
	default:
		return codexIdentityConvergenceOff
	}
}

func codexIdentityConvergenceAccountMode(auth *cliproxyauth.Auth) (codexIdentityConvergenceMode, bool) {
	if auth == nil {
		return codexIdentityConvergenceOff, false
	}
	if raw, ok := auth.Attributes[codexIdentityConvergenceModeKey]; ok {
		return canonicalCodexIdentityConvergenceMode(raw), true
	}
	if raw, ok := auth.Metadata[codexIdentityConvergenceModeKey].(string); ok {
		return canonicalCodexIdentityConvergenceMode(raw), true
	}
	return codexIdentityConvergenceOff, false
}

// codexIdentityConvergenceModeForAuth applies the account-level override first,
// then falls back to the provider-wide setting for native Codex OAuth only.
// The boolean provider-wide setting intentionally selects device mode: making
// session mode the implicit default collapses every client conversation on an
// OAuth credential into one upstream session. Operators can still opt an
// individual credential into session or full mode explicitly.
// API-key upstreams preserve their caller-provided identity.
func codexIdentityConvergenceModeForAuth(cfg *config.Config, auth *cliproxyauth.Auth) codexIdentityConvergenceMode {
	if auth == nil || strings.TrimSpace(auth.ID) == "" {
		return codexIdentityConvergenceOff
	}
	if !strings.EqualFold(strings.TrimSpace(auth.Provider), "codex") {
		return codexIdentityConvergenceOff
	}
	if codexAuthUsesAPIKey(auth) {
		return codexIdentityConvergenceOff
	}
	if mode, ok := codexIdentityConvergenceAccountMode(auth); ok {
		return mode
	}
	if cfg != nil && cfg.Codex.IdentityConvergence {
		return codexIdentityConvergenceDevice
	}
	return codexIdentityConvergenceOff
}

// codexIdentityConvergenceEnabled deliberately only applies to native Codex
// OAuth credentials. It is retained for callers that only need a boolean.
func codexIdentityConvergenceEnabled(cfg *config.Config, auth *cliproxyauth.Auth) bool {
	return codexIdentityConvergenceModeForAuth(cfg, auth) != codexIdentityConvergenceOff
}

func codexIdentityConvergenceUUID(identitySource string, kind string, source string) string {
	name := strings.Join([]string{
		"cli-proxy-api",
		"codex",
		"identity-convergence",
		strings.TrimSpace(kind),
		strings.TrimSpace(identitySource),
		strings.TrimSpace(source),
	}, ":")
	return helps.CodexIdentityUUID(name, kind, source)
}

func codexClientMetadataSessionID(payload []byte) string {
	if len(payload) == 0 {
		return ""
	}
	return strings.TrimSpace(ojson.GetBytes(payload, "client_metadata.session_id").String())
}

func resolveCodexIdentityConvergenceState(cfg *config.Config, auth *cliproxyauth.Auth, userPayload []byte, rawJSON []byte, clientHeaders http.Header) codexIdentityConvergenceState {
	mode := codexIdentityConvergenceModeForAuth(cfg, auth)
	if mode == codexIdentityConvergenceOff {
		return codexIdentityConvergenceState{}
	}

	originalBodySessionID := codexClientMetadataSessionID(userPayload)
	if originalBodySessionID == "" {
		originalBodySessionID = codexClientMetadataSessionID(rawJSON)
	}
	clientSessionID := originalBodySessionID
	if clientSessionID == "" {
		clientSessionID = codexSessionHeaderValue(clientHeaders)
	}

	credentialSource := codexCredentialIdentitySource(auth)
	installationID := codexIdentityConvergenceUUID(credentialSource, "installation", "")
	sessionID := codexIdentityConvergenceUUID(credentialSource, "session", "")
	threadID := sessionID
	if mode == codexIdentityConvergenceSession && clientSessionID != "" {
		threadID = codexIdentityConvergenceUUID(credentialSource, "thread", clientSessionID)
	}
	// Account mapping has already scoped client-owned turn identities. Keep them
	// stable across retries and consistent with parent/root references.
	turnID := uuid.Must(uuid.NewV7())
	nested := ojson.Parse(ojson.GetBytes(rawJSON, "client_metadata.x-codex-turn-metadata").String())
	for _, candidate := range []string{nested.Get("turn_id").String(), ojson.GetBytes(rawJSON, "client_metadata.turn_id").String()} {
		if existing, err := uuid.Parse(candidate); err == nil {
			turnID = existing
			break
		}
	}
	turnSeconds, turnNanos := turnID.Time().UnixTime()
	windowOrdinal := helps.CodexWindowOrdinal(rawJSON, clientHeaders)

	return codexIdentityConvergenceState{
		enabled:               true,
		mode:                  mode,
		installationID:        installationID,
		sessionID:             sessionID,
		threadID:              threadID,
		turnID:                turnID.String(),
		windowID:              threadID + ":" + windowOrdinal,
		windowOrdinal:         windowOrdinal,
		turnStartedAtUnixMs:   time.Unix(turnSeconds, turnNanos).UnixMilli(),
		originalBodySessionID: originalBodySessionID,
	}
}

// applyCodexIdentityConvergenceBody rewrites Codex client metadata to a stable
// device and session per OAuth auth. Threads remain client-session-specific so
// independent client sessions do not collapse into one upstream thread.
func applyCodexIdentityConvergenceBody(cfg *config.Config, auth *cliproxyauth.Auth, userPayload []byte, rawJSON []byte, clientHeaders http.Header) ([]byte, codexIdentityConvergenceState) {
	state := resolveCodexIdentityConvergenceState(cfg, auth, userPayload, rawJSON, clientHeaders)
	if !state.enabled || len(rawJSON) == 0 {
		return rawJSON, state
	}
	metadata := util.GetGJSONBytesNoCopy(rawJSON, "client_metadata")
	if !metadata.IsObject() || !ojson.Valid(metadata.Raw) {
		return applyCodexIdentityConvergenceBodyValues(rawJSON, state)
	}
	cache := util.GetGJSONBytesNoCopy(rawJSON, "prompt_cache_key")
	envelope := append([]byte(`{"client_metadata":`), metadata.Raw...)
	if cache.Exists() {
		envelope = append(envelope, `,"prompt_cache_key":`...)
		envelope = append(envelope, cache.Raw...)
	}
	envelope = append(envelope, '}')
	updated, state := applyCodexIdentityConvergenceBodyValues(envelope, state)
	var edits []helps.JSONValueReplacement
	for _, field := range []struct {
		path   string
		source ojson.Result
	}{
		{"client_metadata", metadata}, {"prompt_cache_key", cache},
	} {
		value := util.GetGJSONBytesNoCopy(updated, field.path)
		if field.source.Exists() && value.Raw != field.source.Raw {
			edits = append(edits, helps.JSONValueReplacement{Value: field.source, Raw: []byte(value.Raw)})
		}
	}
	result, ok := helps.ReplaceJSONValues(rawJSON, edits)
	if !ok {
		return applyCodexIdentityConvergenceBodyValues(rawJSON, state)
	}
	return result, state
}

// applyCodexIdentityConvergenceDoc rewrites Codex client metadata directly on
// doc by operating only on the small client_metadata/prompt_cache_key envelope.
func applyCodexIdentityConvergenceDoc(cfg *config.Config, auth *cliproxyauth.Auth, userPayload []byte, doc *ojson.Doc, clientHeaders http.Header, useDocAsSource bool) codexIdentityConvergenceState {
	if codexIdentityConvergenceModeForAuth(cfg, auth) == codexIdentityConvergenceOff || doc == nil || doc.Len() == 0 {
		return codexIdentityConvergenceState{}
	}
	metadata := doc.Get("client_metadata")
	cache := doc.Get("prompt_cache_key")
	var envelope []byte
	if metadata.IsObject() && ojson.Valid(metadata.Raw) {
		envelope = append([]byte(`{"client_metadata":`), metadata.Raw...)
		if cache.Exists() {
			envelope = append(envelope, `,"prompt_cache_key":`...)
			envelope = append(envelope, cache.Raw...)
		}
		envelope = append(envelope, '}')
	} else if cache.Exists() {
		envelope = append([]byte(`{"prompt_cache_key":`), cache.Raw...)
		envelope = append(envelope, '}')
	} else {
		envelope = []byte(`{}`)
	}
	sourcePayload := userPayload
	if useDocAsSource {
		sourcePayload = envelope
	}
	state := resolveCodexIdentityConvergenceState(cfg, auth, sourcePayload, envelope, clientHeaders)
	if !state.enabled {
		return state
	}
	updated, state := applyCodexIdentityConvergenceBodyValues(envelope, state)
	if updatedMeta := util.GetGJSONBytesNoCopy(updated, "client_metadata"); updatedMeta.Exists() && (!metadata.Exists() || updatedMeta.Raw != metadata.Raw) {
		_ = doc.SetRawBytes("client_metadata", []byte(updatedMeta.Raw))
	}
	if updatedCache := util.GetGJSONBytesNoCopy(updated, "prompt_cache_key"); cache.Exists() && updatedCache.Exists() && updatedCache.Raw != cache.Raw {
		_ = doc.SetRawBytes("prompt_cache_key", []byte(updatedCache.Raw))
	}
	return state
}

// Preserve field insertion order and malformed-value behavior while operating
// on the small metadata envelope rather than the full conversation.
func applyCodexIdentityConvergenceBodyValues(rawJSON []byte, state codexIdentityConvergenceState) ([]byte, codexIdentityConvergenceState) {
	rawJSON = setCodexIdentityConvergenceBodyValue(rawJSON, "client_metadata.x-codex-installation-id", state.installationID)
	if state.mode != codexIdentityConvergenceDevice {
		rawJSON = setCodexIdentityConvergenceBodyValue(rawJSON, "client_metadata.session_id", state.sessionID)
		rawJSON = setCodexIdentityConvergenceBodyValue(rawJSON, "client_metadata.thread_id", state.threadID)
		rawJSON = setCodexIdentityConvergenceBodyValue(rawJSON, "client_metadata.turn_id", state.turnID)
		rawJSON = setCodexIdentityConvergenceBodyValue(rawJSON, "client_metadata.x-codex-window-id", state.windowID)
		if ojson.GetBytes(rawJSON, "client_metadata.window_id").Exists() {
			rawJSON = setCodexIdentityConvergenceBodyValue(rawJSON, "client_metadata.window_id", state.windowID)
		}
		if ojson.GetBytes(rawJSON, "client_metadata.window_number").Type == ojson.String {
			rawJSON = setCodexIdentityConvergenceBodyValue(rawJSON, "client_metadata.window_number", state.windowOrdinal)
		} else if ojson.GetBytes(rawJSON, "client_metadata.window_number").Type == ojson.Number {
			rawJSON, _ = ojson.SetRawBytes(rawJSON, "client_metadata.window_number", []byte(state.windowOrdinal))
		}
	}

	if turnMetadata := strings.TrimSpace(ojson.GetBytes(rawJSON, "client_metadata.x-codex-turn-metadata").String()); turnMetadata != "" {
		rewrittenMetadata := rewriteCodexIdentityConvergenceTurnMetadata(turnMetadata, state)
		rawJSON = setCodexIdentityConvergenceBodyValue(rawJSON, "client_metadata.x-codex-turn-metadata", rewrittenMetadata)
	}

	promptCacheKey := strings.TrimSpace(ojson.GetBytes(rawJSON, "prompt_cache_key").String())
	if state.mode != codexIdentityConvergenceDevice && state.originalBodySessionID != "" && promptCacheKey == state.originalBodySessionID {
		rawJSON = setCodexIdentityConvergenceBodyValue(rawJSON, "prompt_cache_key", state.sessionID)
		state.promptCacheKeyWasConverged = true
	}

	return rawJSON, state
}

func setCodexIdentityConvergenceBodyValue(rawJSON []byte, path string, value any) []byte {
	updated, err := ojson.SetBytes(rawJSON, path, value)
	if err != nil {
		return rawJSON
	}
	return updated
}

func rewriteCodexIdentityConvergenceTurnMetadata(raw string, state codexIdentityConvergenceState) string {
	if !state.enabled {
		return raw
	}
	if !ojson.Parse(raw).IsObject() {
		raw = "{}"
	}
	// Native memory blobs deliberately omit thread/window/device identities.
	// Outer compatibility metadata remains independently scoped.
	if ojson.Get(raw, "request_kind").String() == "memory" {
		return raw
	}
	fields := map[string]any{"installation_id": state.installationID}
	if state.mode != codexIdentityConvergenceDevice {
		fields = map[string]any{
			"installation_id": state.installationID,
			"session_id":      state.sessionID,
			"thread_id":       state.threadID,
			"turn_id":         state.turnID,
			"window_id":       state.windowID,
		}
		if !ojson.Get(raw, "turn_started_at_unix_ms").Exists() {
			fields["turn_started_at_unix_ms"] = state.turnStartedAtUnixMs
		}
		if ojson.Get(raw, "window_number").Type == ojson.Number && state.windowOrdinal != "" {
			raw, _ = ojson.SetRaw(raw, "window_number", state.windowOrdinal)
		}
	}
	for path, value := range fields {
		updated, err := ojson.Set(raw, path, value)
		if err != nil {
			continue
		}
		raw = updated
	}
	return raw
}

func applyCodexIdentityConvergenceHeaders(headers http.Header, state *codexIdentityConvergenceState) {
	if headers == nil || state == nil || !state.enabled {
		return
	}

	// Keep explicit installation headers consistent without creating a header
	// that native Codex only sends inside client metadata.
	if headerValueCaseInsensitive(headers, "X-Codex-Installation-Id") != "" {
		setHeaderCasePreserved(headers, "X-Codex-Installation-Id", state.installationID)
	}
	if state.mode == codexIdentityConvergenceDevice {
		if rawTurnMetadata := strings.TrimSpace(headers.Get("X-Codex-Turn-Metadata")); rawTurnMetadata != "" {
			headers.Set("X-Codex-Turn-Metadata", rewriteCodexIdentityConvergenceTurnMetadata(rawTurnMetadata, *state))
		}
		return
	}
	setCodexSessionHeaderCasePreserved(headers, "Session-Id", state.sessionID)
	headers.Set("X-Client-Request-Id", state.threadID)
	headers.Set("Thread-Id", state.threadID)
	headers.Set("X-Codex-Window-Id", state.windowID)
	if rawTurnMetadata := strings.TrimSpace(headers.Get("X-Codex-Turn-Metadata")); rawTurnMetadata != "" {
		headers.Set("X-Codex-Turn-Metadata", rewriteCodexIdentityConvergenceTurnMetadata(rawTurnMetadata, *state))
	}
}

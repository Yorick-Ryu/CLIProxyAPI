package helps

import (
	"net/http"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func isCodexCLIMode(name string) bool {
	return name == "codex-tui" || name == "codex_exec"
}

// codexCLIProduct recognizes CLI products and locates the optional final
// product comment. Never replace mode-like text inside a terminal name.
func codexCLIProduct(ua string) (string, int) {
	product, rest, ok := strings.Cut(ua, "/")
	if !ok || !isCodexCLIMode(product) || rest == "" || rest[0] < '0' || rest[0] > '9' {
		return "", -1
	}
	if i := strings.LastIndex(ua, " ("); i >= 0 && strings.HasSuffix(ua, ")") {
		if !strings.HasPrefix(ua[i+2:], product+";") {
			return "", -1
		}
		return product, i + 2
	}
	return product, -1
}

// AlignCodexCLIOriginator selects only the CLI mode. The account owns the
// version, platform, terminal and any other user-agent details.
func AlignCodexCLIOriginator(headers, client http.Header, original, final []byte) {
	mode := client.Get("Originator")
	current := headers.Get("Originator")
	if !isCodexCLIMode(mode) || !isCodexCLIMode(current) {
		return
	}
	ua := headers.Get("User-Agent")
	product, suffix := codexCLIProduct(ua)
	if product == "" || (current == mode && product == mode) {
		return
	}
	incoming, _ := codexCLIProduct(client.Get("User-Agent"))
	if incoming != mode || len(client.Values("Originator")) != 1 || len(client.Values("User-Agent")) != 1 {
		return
	}
	// A payload rule may remove or override the metadata. Never recreate it
	// or let a rule alone opt in a desktop, third-party or older client.
	const path = "client_metadata.originator"
	if ojson.GetBytesNoCopy(original, path).String() != mode || ojson.GetBytesNoCopy(final, path).String() != mode {
		return
	}
	if product != mode {
		if suffix >= 0 {
			ua = ua[:suffix] + mode + ua[suffix+len(product):]
		}
		headers.Set("User-Agent", mode+ua[len(product):])
	}
	headers.Set("Originator", mode)
}

// IsNativeCodexRequest checks the client dialect for use inside Codex executors.
func IsNativeCodexRequest(body []byte, opts cliproxyexecutor.Options) bool {
	for _, format := range []sdktranslator.Format{opts.SourceFormat, cliproxyexecutor.ResponseFormatOrSource(opts)} {
		name := strings.TrimSpace(format.String())
		if !strings.EqualFold(name, sdktranslator.FormatCodex.String()) && !strings.EqualFold(name, sdktranslator.FormatOpenAIResponse.String()) {
			return false
		}
	}
	return util.IsCodexResponsesLiteRequest(body, opts.Headers)
}

// PreserveCodexInstructions recognizes native Responses clients independently of
// the Responses Lite output dialect. Empty native instructions are omitted on wire.
func PreserveCodexInstructions(body []byte, opts cliproxyexecutor.Options) bool {
	if IsNativeCodexRequest(body, opts) {
		return true
	}
	if opts.SourceFormat != sdktranslator.FormatCodex && opts.SourceFormat != sdktranslator.FormatOpenAIResponse {
		return false
	}
	return IsCodexUserAgent(opts.Headers)
}

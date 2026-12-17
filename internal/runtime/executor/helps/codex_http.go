package helps

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"golang.org/x/mod/semver"
)

// NewCodexHTTPClient negotiates response compression for the outgoing CLI version.
func NewCodexHTTPClient(ctx context.Context, cfg *config.Config, auth *cliproxyauth.Auth, timeout time.Duration) *http.Client {
	client := newUtlsHTTPClient(ctx, cfg, auth, timeout, true, true)
	client.Transport = &codexResponseTransport{next: client.Transport, negotiateEncoding: true, cookies: NewCodexCookieStore(ctx, cfg, auth)}
	return client
}

// NewCodexImageHTTPClient decodes image responses while preserving the selected
// transport's request headers and proxy settings.
func NewCodexImageHTTPClient(ctx context.Context, cfg *config.Config, auth *cliproxyauth.Auth, nativeOAuth bool) *http.Client {
	if nativeOAuth && cfg != nil && strings.EqualFold(strings.TrimSpace(cfg.Codex.HTTPTLSProfile), "linux") {
		return NewCodexHTTPClient(ctx, cfg, auth, 0)
	}
	client := NewProxyAwareHTTPClient(ctx, cfg, auth, 0)
	next := client.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	client.Transport = &codexResponseTransport{next: next}
	return client
}

var codexDefaultHTTPTransport = sync.OnceValue(func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true
	return transport
})

func withoutAutomaticCompression(transport http.RoundTripper) http.RoundTripper {
	switch value := transport.(type) {
	case *utlsRoundTripper:
		copy := *value
		copy.disableCompression = true
		return &copy
	case *http.Transport:
		if value == http.DefaultTransport {
			// Preserve connection pooling for standard non-ChatGPT upstreams.
			return codexDefaultHTTPTransport()
		}
		copy := value.Clone()
		copy.DisableCompression = true
		return copy
	default:
		// Custom transports supplied by embedders retain their own behavior.
		return transport
	}
}

type codexResponseTransport struct {
	next              http.RoundTripper
	negotiateEncoding bool
	cookies           *CodexCookieStore
}

func codexNegotiatesResponseCompression(headers http.Header) bool {
	for name := range headers {
		if strings.EqualFold(name, "Accept-Encoding") {
			return false
		}
	}
	version := getHeaderValueCaseInsensitive(headers, "Version")
	if version == "" {
		product, _, _ := strings.Cut(getHeaderValueCaseInsensitive(headers, "User-Agent"), " ")
		name, value, ok := strings.Cut(product, "/")
		if !ok || !strings.HasPrefix(name, "codex") {
			return false
		}
		version = value
	}
	// rust-v0.171.0-alpha.4 first enabled reqwest's zstd and gzip features.
	version = "v" + strings.TrimPrefix(version, "v")
	return semver.Compare(version, "v0.171.0-alpha.4") >= 0
}

func (t *codexResponseTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	negotiate := t.negotiateEncoding && codexNegotiatesResponseCompression(request.Header)
	if negotiate || t.cookies != nil {
		request = request.Clone(request.Context())
		if negotiate {
			request.Header.Set("Accept-Encoding", "zstd,gzip")
		}
		t.cookies.AddHeader(request.URL.String(), request.Header)
	}
	response, err := t.next.RoundTrip(request)
	t.cookies.StoreResponse(request.URL.String(), response)
	if err != nil || response == nil || response.Body == nil || response.Body == http.NoBody || request.Method == http.MethodHead {
		return response, err
	}
	encoding := strings.Join(response.Header.Values("Content-Encoding"), ",")
	// Only sniff complete representations that the underlying transport hasn't decoded.
	sniff := encoding == "" && !response.Uncompressed &&
		response.StatusCode != http.StatusPartialContent && response.StatusCode != http.StatusSwitchingProtocols
	if sniff || codexCanDecodeResponse(encoding) {
		response.Body = &codexCompressedBody{source: response.Body, encoding: encoding}
		// Headers can be copied before the first Read detects gzip or zstd.
		// The wire length is unsafe to forward even when compression is undeclared.
		response.Header.Del("Content-Encoding")
		response.Header.Del("Content-Length")
		response.ContentLength = -1
		response.Uncompressed = !sniff
	}
	return response, nil
}

func codexCanDecodeResponse(encoding string) bool {
	var compressed bool
	for part := range strings.SplitSeq(encoding, ",") {
		switch strings.ToLower(strings.TrimSpace(part)) {
		case "", "identity":
		case "gzip", "zstd", "br", "deflate":
			compressed = true
		default:
			return false
		}
	}
	return compressed
}

func (t *codexResponseTransport) CloseIdleConnections() {
	if closer, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

// Initialize lazily so response headers can be processed before stream data
// arrives. Closing an unread body still closes the upstream connection.
type codexCompressedBody struct {
	source   io.ReadCloser
	encoding string
	mu       sync.Mutex
	reader   io.ReadCloser
	err      error
}

func (b *codexCompressedBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reader == nil && b.err == nil {
		// Close owns the network body so it can interrupt an in-flight Read.
		b.reader, b.err = decodeResponseBody(io.NopCloser(b.source), b.encoding)
	}
	if b.err != nil {
		return 0, b.err
	}
	return b.reader.Read(p)
}

func (b *codexCompressedBody) Close() error {
	// Interrupt a network Read before waiting for exclusive access to its decoder.
	err := b.source.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reader != nil && b.err == nil {
		_ = b.reader.Close()
	}
	b.reader = nil
	b.err = http.ErrBodyReadAfterClose
	return err
}

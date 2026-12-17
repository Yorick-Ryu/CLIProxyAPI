package helps

import (
	"compress/gzip"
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
	client.Transport = &codexResponseTransport{next: client.Transport, cookies: NewCodexCookieStore(ctx, cfg, auth)}
	return client
}

// NewCodexImageHTTPClient opts native OAuth image paths into the existing Linux
// policy. Other profiles and credential types retain their previous transport.
func NewCodexImageHTTPClient(ctx context.Context, cfg *config.Config, auth *cliproxyauth.Auth, nativeOAuth bool) *http.Client {
	if nativeOAuth && cfg != nil && strings.EqualFold(strings.TrimSpace(cfg.Codex.HTTPTLSProfile), "linux") {
		return NewCodexHTTPClient(ctx, cfg, auth, 0)
	}
	return NewProxyAwareHTTPClient(ctx, cfg, auth, 0)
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
	next    http.RoundTripper
	cookies *CodexCookieStore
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
	negotiate := codexNegotiatesResponseCompression(request.Header)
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
	encoding := strings.ToLower(strings.TrimSpace(strings.Join(response.Header.Values("Content-Encoding"), ",")))
	if encoding == "gzip" || encoding == "zstd" {
		response.Body = &codexCompressedBody{source: response.Body, encoding: encoding}
		response.Header.Del("Content-Encoding")
		response.Header.Del("Content-Length")
		response.ContentLength = -1
		response.Uncompressed = true
	}
	return response, nil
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
		if b.encoding == "gzip" {
			b.reader, b.err = gzip.NewReader(b.source)
		} else {
			decoder, err := newResponseZstdReader(b.source)
			b.err = err
			if err == nil {
				b.reader = decoder.IOReadCloser()
			}
		}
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

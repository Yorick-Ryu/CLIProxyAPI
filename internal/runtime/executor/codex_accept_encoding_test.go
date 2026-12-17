package executor

import (
	"bytes"
	"compress/zlib"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

func TestCodexResponsesAcceptEncodingOnWire(t *testing.T) {
	sse := []byte("data: " + codexCompletedEventBody + "\n\n")
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	var brotliBody, deflateBody bytes.Buffer
	for _, w := range []io.WriteCloser{brotli.NewWriter(&brotliBody), zlib.NewWriter(&deflateBody)} {
		if _, err := w.Write(sse); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}
	responses := map[string][]byte{
		"": sse, "gzip": gzipBytes(t, sse), "zstd": encoder.EncodeAll(sse, nil),
		"br": brotliBody.Bytes(), "deflate": deflateBody.Bytes(),
	}

	for _, tc := range []struct {
		name             string
		clientVersion    string
		accountVersion   string
		accountAccept    string
		wantAccept       []string
		responseEncoding string
		stream           bool
	}{
		{"oauth-upgraded-account", "0.170.0", "0.171.0", "", []string{"zstd,gzip"}, "zstd", true},
		{"oauth-legacy-account", "0.171.0", "0.170.0", "", nil, "", false},
		{"api-key-upgraded-client", "0.171.0", "", "", []string{"zstd,gzip"}, "gzip", false},
		{"api-key-legacy-client", "0.170.0", "", "", nil, "", true},
		{"explicit-br", "0.178.0", "0.178.0", "br", []string{"br"}, "br", false},
		{"explicit-br-stream", "0.178.0", "0.178.0", "br", []string{"br"}, "br", true},
		{"explicit-deflate", "0.178.0", "0.178.0", "deflate", []string{"deflate"}, "deflate", false},
		{"explicit-deflate-stream", "0.178.0", "0.178.0", "deflate", []string{"deflate"}, "deflate", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/responses" {
					t.Errorf("upstream request = %s %s, want POST /responses", r.Method, r.URL.Path)
				}
				if got := r.Header.Values("Accept-Encoding"); !slices.Equal(got, tc.wantAccept) {
					t.Errorf("Accept-Encoding = %q, want %q", got, tc.wantAccept)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if tc.responseEncoding != "" {
					w.Header().Set("Content-Encoding", tc.responseEncoding)
				}
				if _, err := w.Write(responses[tc.responseEncoding]); err != nil {
					t.Errorf("write SSE response: %v", err)
				}
			}))
			defer server.Close()
			auth := codexAPIKeyTestAuth(server.URL)
			if tc.accountVersion != "" {
				auth = codexOAuthTestAuth(server.URL)
				auth.Attributes["header:Version"] = tc.accountVersion
			}
			if tc.accountAccept != "" {
				auth.Attributes["header:Accept-Encoding"] = tc.accountAccept
			}
			req, opts := codexTestRequest()
			opts.Stream = tc.stream
			opts.Headers = http.Header{"Version": {tc.clientVersion}}
			executor := NewCodexExecutor(&config.Config{})
			var payload string
			if tc.stream {
				result, err := executor.ExecuteStream(t.Context(), auth, req, opts)
				if err != nil {
					t.Fatal(err)
				}
				payload, err = drainChunks(result)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				result, err := executor.Execute(t.Context(), auth, req, opts)
				if err != nil {
					t.Fatal(err)
				}
				payload = string(result.Payload)
			}
			if !strings.Contains(payload, `"resp_1"`) {
				t.Errorf("completed response missing from decoded payload: %q", payload)
			}
		})
	}
}

package executor

import (
	"bytes"
	"io"
	"net/http"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
)

func TestCodexPrepareRequestAlignsContentEncoding(t *testing.T) {
	plain := []byte(" \n{}")
	zstdBody, err := helps.CompressCodexRequestBody(plain)
	if err != nil {
		t.Fatal(err)
	}
	executor := NewCodexExecutor(&config.Config{})
	for _, tc := range []struct {
		name, contentType, declared, want string
		wire                              []byte
		stream                            bool
	}{
		{"JSON", "application/json", "gzip", "", plain, false},
		{"multipart", "multipart/form-data; boundary=x", "gzip", "", []byte("--x--\r\n"), false},
		{"gzip", "application/json", "zstd", "gzip", gzipBytes(t, plain), false},
		{"zstd", "application/json", "gzip", "zstd", zstdBody, false},
		{"stacked", "application/json", "zstd, gzip", "zstd, gzip", gzipBytes(t, zstdBody), false},
		{"opaque", "application/octet-stream", "custom", "custom", []byte("opaque"), false},
		{"non-replayable", "application/json", "gzip", "gzip", plain, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body io.Reader = bytes.NewReader(tc.wire)
			if tc.stream {
				body = io.NopCloser(body) // No GetBody for a caller-supplied stream.
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://example.test/responses", body)
			if err != nil {
				t.Fatal(err)
			}
			defer req.Body.Close()
			req.Header.Set("Content-Type", tc.contentType)
			auth := codexAPIKeyTestAuth("")
			auth.Attributes["header:Content-Encoding"] = tc.declared
			if err := executor.PrepareRequest(req, auth); err != nil {
				t.Fatal(err)
			}
			if got := req.Header.Get("Content-Encoding"); got != tc.want {
				t.Errorf("Content-Encoding = %q, want %q", got, tc.want)
			}
			got, err := io.ReadAll(req.Body)
			if err != nil || !bytes.Equal(got, tc.wire) {
				t.Errorf("PrepareRequest consumed or changed the request body, read error = %v", err)
			}
		})
	}
}

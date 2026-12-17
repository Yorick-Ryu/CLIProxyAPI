package helps

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func TestCodexHTTPCompressionNegotiationAndDecode(t *testing.T) {
	for _, protocol := range []string{"h2", "http/1.1", ""} {
		for _, encoding := range []string{"", "gzip", "zstd", "br", "deflate", "gzip, br"} {
			t.Run(protocol+"/response="+encoding, func(t *testing.T) {
				payload := "data: {\"type\":\"response.completed\"}\n\n"
				wire := codexTestResponseBytes(t, encoding, payload)
				tlsConn, tracked, serverURL := newALPNTestConnection(t, protocol, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if got := r.Header.Get("Accept-Encoding"); got != "zstd,gzip" {
						t.Errorf("Accept-Encoding = %q, want zstd,gzip", got)
					}
					w.Header().Set("Content-Type", "text/event-stream")
					if encoding != "" {
						w.Header().Set("Content-Encoding", encoding)
					}
					_, _ = w.Write(wire)
				}))
				transport := &codexResponseTransport{negotiateEncoding: true, next: utlsClientRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					return roundTripUtlsConnection(req, tlsConn, true)
				})}
				req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, serverURL, strings.NewReader("{}"))
				req.Header.Set("Version", "0.178.0")
				resp, err := transport.RoundTrip(req)
				if err != nil {
					t.Fatal(err)
				}
				got, err := io.ReadAll(resp.Body)
				if err != nil || string(got) != payload {
					t.Fatalf("body=%q error=%v", got, err)
				}
				if resp.Header.Get("Content-Encoding") != "" || resp.Uncompressed != (encoding != "") {
					t.Fatal("decoded response metadata is inconsistent")
				}
				if err := resp.Body.Close(); err != nil {
					t.Fatal(err)
				}
				tracked.requireClosed(t)
			})
		}
	}
}

func TestCodexAcceptEncodingVersionSelection(t *testing.T) {
	for _, tc := range []struct {
		version, userAgent string
		want               bool
	}{
		{"0.171.0-alpha.3", "", false},
		{"0.171.0-alpha.4", "", true},
		{"0.171.0-alpha.10", "", true},
		{"", "codex-tui/0.171.0 (Linux)", true},
		{"", "codex_exec/0.170.0", false},
		{"0.170.0", "codex-tui/0.178.0", false},
		{"unknown", "codex-tui/0.178.0", false},
		{"", "other/1.0.0", false},
	} {
		headers := http.Header{"Version": {tc.version}, "User-Agent": {tc.userAgent}}
		if got := codexNegotiatesResponseCompression(headers); got != tc.want {
			t.Errorf("Version=%q UA=%q: got %t, want %t", tc.version, tc.userAgent, got, tc.want)
		}
	}
	for _, value := range [][]string{nil, {""}, {"identity"}, {"gzip"}} {
		headers := http.Header{"Version": {"0.178.0"}, "accept-encoding": value}
		if codexNegotiatesResponseCompression(headers) {
			t.Errorf("replaced explicit accept-encoding %q", value)
		}
	}
}

func TestCodexHTTPDefaultAndExplicitGzip(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			want := ""
			if explicit {
				want = "gzip"
			}
			if got := r.Header.Get("Accept-Encoding"); got != want {
				t.Errorf("Accept-Encoding=%q want %q", got, want)
			}
			w.Header().Set("Content-Encoding", "gzip")
			writer := gzip.NewWriter(w)
			_, _ = io.WriteString(writer, "decoded")
			_ = writer.Close()
		}))
		client := NewCodexHTTPClient(t.Context(), nil, nil, 0)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
		if explicit {
			req.Header.Set("Accept-Encoding", "gzip")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		client.CloseIdleConnections()
		server.Close()
		if err != nil || string(body) != "decoded" {
			t.Fatalf("decode: %q %v", body, err)
		}
	}
	if http.DefaultTransport.(*http.Transport).DisableCompression {
		t.Fatal("shared default transport was mutated")
	}
	generic := NewUtlsHTTPClient(t.Context(), nil, nil, 0).Transport.(*fallbackRoundTripper)
	if generic.chrome.(*utlsRoundTripper).disableCompression {
		t.Fatal("other providers lost default negotiation")
	}
}

func codexTestResponseBytes(t *testing.T, encoding, payload string) []byte {
	t.Helper()
	wire := []byte(payload)
	if encoding != "" {
		for part := range strings.SplitSeq(encoding, ",") {
			wire = encodeResponseDecodeTestBody(t, strings.TrimSpace(part), wire)
		}
	}
	return wire
}

func TestCodexEncodedBodyErrorsCloseAndCustomTransport(t *testing.T) {
	for _, encoding := range []string{"gzip", "zstd"} {
		for _, corrupt := range []bool{false, true} {
			wire := codexTestResponseBytes(t, encoding, "payload")
			if corrupt {
				wire = []byte("invalid compressed stream")
			}
			body := &trackedReadCloser{Reader: bytes.NewReader(wire)}
			ctx := context.WithValue(t.Context(), "cliproxy.roundtripper", utlsClientRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Encoding": {encoding}, "Content-Length": {"123"}}, Body: body, Request: req}, nil
			}))
			client := NewCodexHTTPClient(ctx, nil, nil, 0)
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://chatgpt.com/test", nil)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_, err = io.ReadAll(resp.Body)
			if (err != nil) != corrupt {
				t.Fatalf("encoding=%s corrupt=%v err=%v", encoding, corrupt, err)
			}
			_ = resp.Body.Close()
			if body.closeCount != 1 {
				t.Fatal("underlying body was not closed")
			}
			if resp.ContentLength != -1 || resp.Header.Get("Content-Length") != "" {
				t.Fatal("compressed length retained after decoding")
			}
		}
		body := &trackedReadCloser{Reader: strings.NewReader("")}
		_ = (&codexCompressedBody{source: body, encoding: encoding}).Close()
		if body.closeCount != 1 {
			t.Fatal("unread body was not closed")
		}
	}
}

func TestCodexStreamedZstdCanCloseBeforeFrameEnds(t *testing.T) {
	for _, encoding := range []string{"zstd", ""} {
		t.Run("encoding="+encoding, func(t *testing.T) {
			testCodexStreamedZstdClose(t, encoding)
		})
	}
}

func testCodexStreamedZstdClose(t *testing.T, encoding string) {
	const first = "data: first\n\n"
	releaseHeaders := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if encoding != "" {
			w.Header().Set("Content-Encoding", encoding)
		}
		w.(http.Flusher).Flush()
		select {
		case <-releaseHeaders:
		case <-r.Context().Done():
			return
		}
		encoder, err := zstd.NewWriter(w, zstd.WithEncoderConcurrency(1))
		if err != nil {
			t.Error(err)
			return
		}
		defer encoder.Close()
		if _, err = io.WriteString(encoder, first); err != nil {
			t.Error(err)
			return
		}
		if err = encoder.Flush(); err != nil {
			t.Error(err)
			return
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := NewCodexHTTPClient(ctx, nil, nil, 0).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	close(releaseHeaders)
	chunk := make([]byte, len(first))
	if _, err := io.ReadFull(resp.Body, chunk); err != nil || string(chunk) != first {
		t.Fatalf("first event %q, error %v", chunk, err)
	}
	nextRead := make(chan error, 1)
	go func() {
		_, err := resp.Body.Read(chunk)
		nextRead <- err
	}()
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-nextRead; err == nil || ctx.Err() != nil {
		t.Fatalf("closing did not end the read promptly: read=%v context=%v", err, ctx.Err())
	}
}

func TestCodexSkipsSniffingNonOriginalBodies(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       int
		uncompressed bool
	}{
		{"already decoded", http.StatusOK, true},
		{"byte range", http.StatusPartialContent, false},
		{"upgrade", http.StatusSwitchingProtocols, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := io.NopCloser(bytes.NewReader(codexTestResponseBytes(t, "gzip", "payload")))
			transport := &codexResponseTransport{next: utlsClientRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Uncompressed: tc.uncompressed, Body: body}, nil
			})}
			resp, err := transport.RoundTrip(httptest.NewRequest(http.MethodGet, "http://example.test/responses", nil))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.Body != body || resp.Uncompressed != tc.uncompressed {
				t.Fatal("unexpected second decoding or body replacement")
			}
		})
	}
}

func TestCodexResponseLeavesBodylessAndUnsupportedEncodingsAlone(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		header []string
		body   io.ReadCloser
	}{
		{"HEAD", http.MethodHead, []string{"gzip"}, http.NoBody},
		{"empty", http.MethodPost, []string{"zstd"}, http.NoBody},
		{"identity", http.MethodGet, []string{"identity"}, io.NopCloser(strings.NewReader("wire"))},
		{"unhandled", http.MethodGet, []string{"unknown"}, io.NopCloser(strings.NewReader("wire"))},
		{"partly supported", http.MethodGet, []string{"unknown", "gzip"}, io.NopCloser(strings.NewReader("wire"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &codexResponseTransport{next: utlsClientRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Encoding": tc.header}, Body: tc.body}, nil
			})}
			req := httptest.NewRequest(tc.method, "http://example.test/responses", nil)
			resp, err := transport.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.Body != tc.body || resp.Uncompressed || len(resp.Header.Values("Content-Encoding")) != len(tc.header) {
				t.Fatalf("changed response body or encoding for %s", tc.name)
			}
		})
	}
}

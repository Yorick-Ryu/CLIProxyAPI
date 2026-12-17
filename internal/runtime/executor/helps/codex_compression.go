package helps

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
	log "github.com/sirupsen/logrus"
)

var codexRequestEncoders sync.Pool

// CompressCodexRequestBody matches the framing of Codex's
// zstd::stream::encode_all(Cursor::new(body), 3), without changing the JSON.
func CompressCodexRequestBody(body []byte) ([]byte, error) {
	encoder, _ := codexRequestEncoders.Get().(*zstd.Encoder)
	if encoder == nil {
		var err error
		encoder, err = zstd.NewWriter(nil,
			zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(3)),
			zstd.WithEncoderConcurrency(1),
			zstd.WithWindowSize(2<<20),
			zstd.WithEncoderCRC(false),
			zstd.WithSingleSegment(false),
			zstd.WithZeroFrames(true),
		)
		if err != nil {
			return nil, fmt.Errorf("create Codex zstd request encoder: %w", err)
		}
	}
	defer codexRequestEncoders.Put(encoder)
	compressed := encoder.EncodeAll(body, nil)
	if len(body) == 0 {
		// Native zstd emits a single-segment frame with a zero content size.
		return compressed, nil
	}

	// EncodeAll knows the input length and may shrink its advertised window.
	// Native streaming zstd does neither. Replace only the frame header; the
	// blocks already use at most our configured 2 MiB window and no checksum.
	var header zstd.Header
	if err := header.Decode(compressed); err != nil {
		return nil, fmt.Errorf("read Codex zstd request frame: %w", err)
	}
	const nativeHeader = "\x28\xb5\x2f\xfd\x00\x58"
	remaining := copy(compressed[len(nativeHeader):], compressed[header.HeaderSize:])
	copy(compressed, nativeHeader)
	return compressed[:len(nativeHeader)+remaining], nil
}

// AlignCodexContentEncoding inspects a replay copy without consuming the live request body.
func AlignCodexContentEncoding(req *http.Request) {
	if req == nil || req.GetBody == nil {
		return
	}
	body, errGetBody := req.GetBody()
	if errGetBody != nil || body == nil {
		return
	}
	defer func() {
		if errClose := body.Close(); errClose != nil {
			log.Errorf("codex executor: close request body copy error: %v", errClose)
		}
	}()
	prefix, errRead := io.ReadAll(io.LimitReader(body, 512))
	if errRead != nil {
		return
	}
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	plain := bytes.TrimSpace(prefix)
	jsonPlaintext := len(plain) > 0 && (plain[0] == '{' || plain[0] == '[')
	multipartPlaintext := strings.HasPrefix(strings.ToLower(strings.TrimSpace(req.Header.Get("Content-Type"))), "multipart/") && bytes.HasPrefix(plain, []byte("--"))
	if jsonPlaintext || multipartPlaintext {
		req.Header.Del("Content-Encoding")
		return
	}
	encodingCount := 0
	for _, value := range req.Header.Values("Content-Encoding") {
		for _, token := range strings.Split(value, ",") {
			token = strings.TrimSpace(token)
			if token != "" && !strings.EqualFold(token, "identity") {
				encodingCount++
			}
		}
	}
	// Magic identifies only the outermost layer, so trust declared encoding chains.
	if encodingCount > 1 {
		return
	}
	switch {
	case bytes.HasPrefix(prefix, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		req.Header.Set("Content-Encoding", "zstd")
	case bytes.HasPrefix(prefix, []byte{0x1f, 0x8b}):
		req.Header.Set("Content-Encoding", "gzip")
	default:
		// Our zstd encoder always emits its magic; preserve opaque non-zstd encodings.
		var remaining []string
		removedZstd := false
		for _, value := range req.Header.Values("Content-Encoding") {
			for _, token := range strings.Split(value, ",") {
				token = strings.TrimSpace(token)
				if strings.EqualFold(token, "zstd") {
					removedZstd = true
				} else if token != "" {
					remaining = append(remaining, token)
				}
			}
		}
		if removedZstd {
			req.Header.Del("Content-Encoding")
			if len(remaining) > 0 {
				req.Header.Set("Content-Encoding", strings.Join(remaining, ", "))
			}
		}
	}
}

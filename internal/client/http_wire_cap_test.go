package client

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"strings"
	"testing"
)

func TestHTTPGzipWireBodyOverCapIsFlagged(t *testing.T) {
	// An uncompressed gzip member adds framing to an exactly-at-cap payload.
	var wire bytes.Buffer
	zw, err := gzip.NewWriterLevel(&wire, gzip.NoCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write(bytes.Repeat([]byte("x"), maxBodyBytes)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if wire.Len() <= maxBodyBytes {
		t.Fatalf("gzip fixture is %d bytes, want more than %d", wire.Len(), maxBodyBytes)
	}

	resp := sendCapTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(wire.Bytes())
	})
	if len(resp.Body) != maxBodyBytes || !strings.Contains(resp.StreamError, "exceeded") {
		t.Fatalf("body = %d bytes, StreamError = %q; want capped body and warning", len(resp.Body), resp.StreamError)
	}
}

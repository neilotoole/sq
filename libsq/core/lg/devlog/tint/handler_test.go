package tint_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg/devlog/tint"
)

// TestHandler_HTTPResponseMasksHeaders verifies that the handler's dump
// of a logged *http.Response masks credential-bearing and URL-valued
// headers, and leaves the response's own headers unchanged.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestHandler_HTTPResponseMasksHeaders(t *testing.T) {
	const secret = "S3CRET"

	resp := &http.Response{
		Status:     "200 OK",
		StatusCode: http.StatusOK,
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header: http.Header{
			"Content-Type":     []string{"text/csv"},
			"Content-Location": []string{"https://cdn.example.com/data.csv?sig=" + secret},
			"Set-Cookie":       []string{"session=" + secret},
		},
	}

	buf := &bytes.Buffer{}
	log := slog.New(tint.NewHandler(buf, &tint.Options{NoColor: true}))
	log.InfoContext(context.Background(), "HTTP request completed", "resp", resp)

	got := buf.String()
	require.Contains(t, got, "Content-Type: text/csv")
	require.Contains(t, got, "Content-Location: https://cdn.example.com")
	require.NotContains(t, got, secret)
	require.Equal(t, "session="+secret, resp.Header.Get("Set-Cookie"),
		"the response's own header must not change")
}

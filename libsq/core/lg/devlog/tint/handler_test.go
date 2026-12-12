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
		Status:     "200 See https://example.com/p?sig=" + secret,
		StatusCode: http.StatusOK,
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header: http.Header{
			"Content-Type":     []string{"text/csv"},
			"Content-Location": []string{"https://cdn.example.com/data.csv?sig=" + secret},
			"Set-Cookie":       []string{"session=" + secret},
		},
		TransferEncoding: []string{"chunked"},
		Trailer:          http.Header{"Set-Cookie": []string{"session=" + secret}},
	}

	buf := &bytes.Buffer{}
	log := slog.New(tint.NewHandler(buf, &tint.Options{NoColor: true}))
	log.InfoContext(context.Background(), "HTTP request completed", "resp", resp)

	// Also log it nested in a group, and in a logger's attrs, which the
	// handler formats as attrs, not as a dump.
	log.Info("nested", slog.Group("g", "resp", resp))
	log.With("resp", resp).Info("with")

	got := buf.String()
	require.Contains(t, got, "HTTP/1.1 200 OK")
	require.Contains(t, got, "Content-Type: text/csv")
	require.Contains(t, got, "Content-Location: https://cdn.example.com")
	require.NotContains(t, got, secret)
	require.Equal(t, "session="+secret, resp.Header.Get("Set-Cookie"),
		"the response's own header must not change")
}

// TestHandler_HTTPResponseDumpFailure verifies that a response the
// handler can't dump doesn't stop it dumping the next one.
func TestHandler_HTTPResponseDumpFailure(t *testing.T) {
	bad := &http.Response{
		StatusCode:       http.StatusOK,
		Proto:            "HTTP/1.1",
		ProtoMajor:       1,
		ProtoMinor:       1,
		TransferEncoding: []string{"chunked"},
		// DumpResponse rejects this trailer key.
		Trailer: http.Header{"Content-Length": []string{"1"}},
	}
	good := &http.Response{StatusCode: http.StatusCreated, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1}

	buf := &bytes.Buffer{}
	log := slog.New(tint.NewHandler(buf, &tint.Options{NoColor: true}))
	log.InfoContext(context.Background(), "responses", "bad", bad, "good", good)
	require.Contains(t, buf.String(), "HTTP/1.1 201 Created")
}

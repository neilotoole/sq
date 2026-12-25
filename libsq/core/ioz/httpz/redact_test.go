package httpz_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz/httpz"
)

// TestRedactURL verifies that RedactURL keeps only the scheme, host and
// port of a URL, and only the scheme of a URL whose authority may have
// ended early.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestRedactURL(t *testing.T) {
	const secret = "S3CRET"

	testCases := []struct {
		in   string
		want string
	}{
		{in: "https://example.com/data.csv", want: "https://example.com"},
		{in: "HTTPS://example.com:8443/data.csv", want: "https://example.com:8443"},
		{in: "https://example.com:999999999999999999999999/data.csv", want: "https://xxxxx"},
		{in: "https://[::1]:8443/data.csv", want: "https://[::1]:8443"},
		{in: "https://" + secret + "@example.com/data.csv", want: "https://example.com"},
		{in: "https://alice:" + secret + "@example.com:8443/data.csv", want: "https://example.com:8443"},
		{in: "https://alice:p@" + secret + "@example.com/data.csv", want: "https://example.com"},
		{in: "https://example.com/" + secret + "/data.csv", want: "https://example.com"},
		{in: "https://example.com/data.csv?X-Amz-Signature=" + secret, want: "https://example.com"},
		{in: "https://example.com/data.csv?" + secret + ";download=1", want: "https://example.com"},
		{in: "https://example.com/data.csv#" + secret, want: "https://example.com"},
		{in: "https://alice:1234#" + secret + "@example.com/data.csv", want: "https://xxxxx"},
		{in: "https://alice:1234?" + secret + "@example.com/data.csv", want: "https://xxxxx"},
		{in: "https://alice:1234/" + secret + "@example.com/data.csv", want: "https://xxxxx"},
		{in: "https://" + secret + ":1/x@example.com/data.csv", want: "https://xxxxx"},
		{in: "https://alice:p@Middle/" + secret + "@example.com/data.csv", want: "https://xxxxx"},
		{in: "http://Front%2F" + secret + ":***@127.0.0.1:1/x.csv", want: "http://127.0.0.1:1"},
		// As net/http writes the URL above in its error: the username decoded.
		{in: "http://Front/" + secret + ":***@127.0.0.1:1/x.csv", want: "http://xxxxx"},
		{in: "https:alice:" + secret + "@example.com/data.csv", want: "https://xxxxx"},
		{in: "https://alice:1234?rest%40example.com/" + secret, want: "https://xxxxx"},
		{in: "https://:8443/" + secret, want: "https://xxxxx"},
		{in: "alice:" + secret + "@tcp(localhost:3306)/db", want: "xxxxx"},
		{in: secret + ":alice@example.com/data.csv", want: "xxxxx"},
		{in: "/data/" + secret + ".csv", want: "xxxxx"},
		{in: "http://alice:" + secret + "@ho st/", want: "xxxxx"},
	}

	for _, tc := range testCases {
		t.Run(tc.want, func(t *testing.T) {
			got := httpz.RedactURLString(tc.in)
			require.Equal(t, tc.want, got)
			require.NotContains(t, got, secret)
		})
	}

	require.Empty(t, httpz.RedactURL(nil))
	require.Equal(t, "https://xxxxx", httpz.RedactURL(&url.URL{Scheme: "https", Host: "alice@example.com"}))

	u, err := url.Parse("https://alice:" + secret + "@example.com/x.csv?sig=" + secret)
	require.NoError(t, err)
	resp := &http.Response{
		Request:    &http.Request{Method: http.MethodGet, URL: u},
		Status:     "302 See https://example.com/p?sig=" + secret,
		StatusCode: http.StatusFound,
		Header: http.Header{
			"Location":         []string{"https://example.com/y.csv?sig=" + secret},
			"Content-Location": []string{"https://example.com/z.csv?sig=" + secret},
			"Link":             []string{"<https://example.com/next?sig=" + secret + ">; rel=next"},
			"Refresh":          []string{"0; url=https://example.com/next?sig=" + secret},
			"Set-Cookie":       []string{"session=" + secret},
		},
	}
	got := httpz.ResponseLogValue(resp).String()
	require.NotContains(t, got, secret)
	require.Contains(t, got, "status=302 Found")
	require.Contains(t, got, "Location=https://example.com")
	require.Equal(t, "https://example.com/y.csv?sig="+secret, resp.Header.Get("Location"),
		"the response's own header must not change")
}

// TestURLErrorReason verifies that URLErrorReason keeps the reason that a URL
// didn't parse, but none of the URL, and that it doesn't modify the error.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestURLErrorReason(t *testing.T) {
	const secret = "S3CRET"

	require.NoError(t, httpz.URLErrorReason(nil))

	plain := errors.New("plain")
	require.Equal(t, plain, httpz.URLErrorReason(plain))

	for _, tc := range []struct{ url, want string }{
		{"mysql://alice:" + secret + "@db:x/sakila", `invalid port "xxxxx" after host`},
		{"mysql://alice:" + secret + "/x@db/sakila", `invalid port "xxxxx" after host`},
		{"mysql://alice:%zz" + secret + "@db/sakila", `invalid URL escape "xxxxx"`},
		{"mysql://alice:" + secret + "@[::1/sakila", "missing ']' in host"},
		{"mysql://alice:" + secret + "@db/sakila\n", "net/url: invalid control character in URL"},
	} {
		_, err := url.Parse(tc.url)
		require.Error(t, err)
		before := err.Error()
		require.Contains(t, before, secret, "precondition: the error quotes the URL")

		require.EqualError(t, httpz.URLErrorReason(err), tc.want)
		require.EqualError(t, httpz.URLErrorReason(fmt.Errorf("wrapped: %w", err)), tc.want)
		require.Equal(t, before, err.Error(), "the error must not be modified")
	}

	// An error with no *url.Error is masked too.
	_, err := url.ParseQuery("password=%zz" + secret)
	require.EqualError(t, httpz.URLErrorReason(err), `invalid URL escape "xxxxx"`)
}

// TestRedactURLError verifies that RedactURLError masks the URL of a
// *url.Error, and the cause of a parse error, which can quote the URL.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestRedactURLError(t *testing.T) {
	const secret = "S3CRET"

	require.NoError(t, httpz.RedactURLError(nil))

	plain := errors.New("plain")
	require.Equal(t, plain, httpz.RedactURLError(plain))

	badURL := "https://alice:" + secret + "/x.csv"
	_, err := url.Parse(badURL) //nolint:staticcheck // Invalid on purpose.
	require.Error(t, err)
	require.Contains(t, err.Error(), secret, "precondition: cause quotes the port")
	require.NotContains(t, httpz.RedactURLError(err).Error(), secret)

	req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:1/x.csv?sig="+secret, nil)
	require.NoError(t, err)
	_, err = http.DefaultClient.Do(req)
	require.Error(t, err)
	require.Contains(t, err.Error(), secret, "precondition: net/http keeps the query")
	err = httpz.RedactURLError(err)
	require.NotContains(t, err.Error(), secret)
	require.Contains(t, err.Error(), `Get "http://127.0.0.1:1": dial tcp`)

	// A redirect whose Location header doesn't parse.
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://alice:"+secret+"@ho st/x.csv?sig="+secret)
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srvr.Close)
	req, err = http.NewRequest(http.MethodGet, srvr.URL+"/x.csv", nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err)
	require.Contains(t, err.Error(), secret, "precondition: net/http quotes the Location header")
	err = httpz.RedactURLError(err)
	require.NotContains(t, err.Error(), secret)
	require.Contains(t, err.Error(), `failed to parse Location header "xxxxx"`)

	// Response header lines that net/http can't parse, which its error
	// quotes.
	for _, line := range []string{
		"Location: http://127.0.0.1:1/x?sig=" + secret + "\x7f",
		"Location: /next?sig=" + secret + "\x7f",
		"Set-Cookie: session=" + secret + "\x7f",
	} {
		k, v, _ := strings.Cut(line, ": ")
		srvr2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(k, v)
			w.WriteHeader(http.StatusFound)
		}))
		req, err = http.NewRequest(http.MethodGet, srvr2.URL+"/x.csv", nil)
		require.NoError(t, err)
		resp, err = http.DefaultClient.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		srvr2.Close()
		require.Error(t, err)
		require.Contains(t, err.Error(), secret, "precondition: net/http quotes the header line")
		err = httpz.RedactURLError(err)
		require.NotContains(t, err.Error(), secret)
		require.Contains(t, err.Error(), `malformed MIME header line: "xxxxx"`)
	}

	// The masked cause still matches the original for errors.Is and a
	// timeout check.
	cause := &timeoutError{msg: "fetch https://example.com/x?sig=" + secret + " timed out"}
	c := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, cause
	})}
	req, err = http.NewRequest(http.MethodGet, "https://example.com/x.csv?sig="+secret, nil)
	require.NoError(t, err)
	_, err = c.Do(req)
	require.Error(t, err)
	err = httpz.RedactURLError(err)
	require.NotContains(t, err.Error(), secret)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	var netErr interface{ Timeout() bool }
	require.ErrorAs(t, err, &netErr)
	require.True(t, netErr.Timeout())

	// As with url.Error itself, only a timeout cause counts, not one that
	// wraps a timeout.
	wrapped := &url.Error{Op: "Get", URL: "https://example.com", Err: fmt.Errorf("x %q: %w", secret, cause)}
	require.False(t, wrapped.Timeout(), "precondition")
	err = httpz.RedactURLError(wrapped)
	require.NotContains(t, err.Error(), secret)
	require.False(t, wrapped.Timeout())
	require.ErrorIs(t, err, context.DeadlineExceeded)

	// The masked cause doesn't unwrap to the original, so nothing that
	// walks the chain, such as an error stack printer, formats its text.
	ue := &url.Error{}
	require.ErrorAs(t, err, &ue)
	require.NoError(t, errors.Unwrap(ue.Err))

	// A quote left after masking replaces the whole cause.
	for _, msg := range []string{`unterminated "` + secret, `stray " then "q` + secret + `"`} {
		err = httpz.RedactURLError(&url.Error{Op: "Get", URL: "https://example.com", Err: errors.New(msg)})
		require.Equal(t, `Get "https://example.com": request failed`, err.Error())
	}
}

// timeoutError is a timeout error that wraps context.DeadlineExceeded.
type timeoutError struct {
	msg string
}

func (e *timeoutError) Error() string { return e.msg }
func (e *timeoutError) Timeout() bool { return true }
func (e *timeoutError) Unwrap() error { return context.DeadlineExceeded }

// roundTripFunc adapts a func to http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

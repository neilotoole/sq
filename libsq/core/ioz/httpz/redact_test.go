package httpz_test

import (
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz/httpz"
)

// TestRedactURL verifies that RedactURL masks the userinfo and every
// query value, and drops the fragment.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestRedactURL(t *testing.T) {
	const secret = "S3CRET"

	testCases := []struct {
		in   string
		want string
	}{
		{in: "https://example.com/data.csv", want: "https://example.com/data.csv"},
		{in: "https://" + secret + "@example.com/data.csv", want: "https://xxxxx@example.com/data.csv"},
		{in: "https://alice:" + secret + "@example.com:8443/data.csv", want: "https://xxxxx@example.com:8443/data.csv"},
		{in: "https://alice:p@" + secret + "@example.com/data.csv", want: "https://xxxxx@example.com/data.csv"},
		{in: "https://alice:1/" + secret + "@example.com/data.csv", want: "https://alice:1/xxxxx"},
		{
			in:   "https://example.com/data.csv?X-Amz-Signature=" + secret + "&a=1&a=" + secret,
			want: "https://example.com/data.csv?X-Amz-Signature=xxxxx&a=xxxxx&a=xxxxx",
		},
		{in: "https://example.com/data.csv?" + secret, want: "https://example.com/data.csv?xxxxx"},
		{in: "https://example.com/data.csv?a=1;sig=" + secret, want: "https://example.com/data.csv?a=xxxxx"},
		{in: "https://alice:1?" + secret + "@example.com/data.csv", want: "https://alice:1?xxxxx"},
		{in: "https://example.com/data.csv#" + secret, want: "https://example.com/data.csv"},
		{in: "https:alice:" + secret + "@example.com/data.csv", want: "https:xxxxx"},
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

	u, err := url.Parse("https://alice:" + secret + "@example.com/x.csv?sig=" + secret)
	require.NoError(t, err)
	resp := &http.Response{Request: &http.Request{Method: http.MethodGet, URL: u}, Status: "200 OK"}
	require.NotContains(t, httpz.ResponseLogValue(resp).String(), secret)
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
	require.Contains(t, err.Error(), "127.0.0.1:1/x.csv?sig=xxxxx")
}

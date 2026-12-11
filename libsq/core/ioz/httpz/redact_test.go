package httpz_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz/httpz"
)

// TestRedactURL verifies that RedactURL masks the password and every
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
		{in: "https://alice@example.com/data.csv", want: "https://alice@example.com/data.csv"},
		{in: "https://alice:" + secret + "@example.com:8443/data.csv", want: "https://alice:xxxxx@example.com:8443/data.csv"},
		{
			in:   "https://example.com/data.csv?X-Amz-Signature=" + secret + "&a=1&a=" + secret,
			want: "https://example.com/data.csv?X-Amz-Signature=xxxxx&a=xxxxx&a=xxxxx",
		},
		{in: "https://example.com/data.csv#" + secret, want: "https://example.com/data.csv"},
	}

	for _, tc := range testCases {
		t.Run(tc.want, func(t *testing.T) {
			got := httpz.RedactURLString(tc.in)
			require.Equal(t, tc.want, got)
			require.NotContains(t, got, secret)
		})
	}

	require.Equal(t, "xxxxx", httpz.RedactURLString("http://alice:"+secret+"@ho st/"))
	require.Empty(t, httpz.RedactURL(nil))

	u, err := url.Parse("https://alice:" + secret + "@example.com/x.csv?sig=" + secret)
	require.NoError(t, err)
	resp := &http.Response{Request: &http.Request{Method: http.MethodGet, URL: u}, Status: "200 OK"}
	require.NotContains(t, httpz.ResponseLogValue(resp).String(), secret)
}

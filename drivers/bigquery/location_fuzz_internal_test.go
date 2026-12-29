package bigquery

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/location"
)

func TestConnParams_Classified(t *testing.T) {
	for key := range (&driveri{}).ConnParams() {
		require.NotEqual(t, location.ParamUnlisted, location.ClassifyParam(Type, key), key)
	}
}

// FuzzLocation_BigQuery checks that location.Loc reads a location as the driver does.
func FuzzLocation_BigQuery(f *testing.F) {
	for _, seed := range []string{
		"bigquery://p/d",
		"bigquery://example.com:p/d?billing_project=b&credentials_file=/k/a@b.json",
		"bigquery://p/d?credentials_file=C:%5Ck.json",
		"bigquery://p/d?billing_project=a%40b",
		"bigquery://p=1/d",
		"bigquery://${env:A}/${file:/b?c}?credentials_file=${d:e&f}",
		"bigquery://p/d?billing_project=${env:",
		"bigquery://p/d#x",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, text string) {
		info, err := parseLocation(text)
		// A location.Loc can't have a NUL, which is how its parsers mark a placeholder.
		if err != nil || strings.IndexByte(text, 0) >= 0 {
			return
		}

		loc := location.ParseLiteral(Type, text)
		require.NoError(t, loc.Err(), "%q", text)

		// All of it is masked if a part could be a mistyped login.
		if short := loc.Short(); short != "bigquery://xxxxx" {
			require.Equal(t, info.Project+"/"+info.Dataset, short, "%q", text)
		} else {
			require.True(t, strings.ContainsAny(text, "@=%:"), "%q", text)
		}
	})
}

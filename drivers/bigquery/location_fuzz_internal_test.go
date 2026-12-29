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
		"bigquery://p/alice:hunter2",
		"bigquery://p/d?credentials_file=/keys/env=prod/k.json",
		"bigquery://p\x00/d",
		"bigquery://${a://}/d",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, text string) {
		info, err := parseLocation(text)
		if err != nil {
			return
		}

		loc := location.ParseLiteral(Type, text)
		require.NoError(t, loc.Err(), "%q", text)

		if short := loc.Short(); short != "bigquery://xxxxx" {
			require.Equal(t, info.Project+"/"+info.Dataset, short, "%q", text)
			return
		}
		// All of it is masked only if a part could be a mistyped login or param. A "://" can be
		// in text that's shaped like a placeholder, which is literal in a resolved location.
		require.True(t,
			strings.Contains(info.Project+info.Dataset, "=") || strings.Contains(info.Dataset, ":") ||
				strings.Contains(info.Project+info.Dataset, "://") ||
				strings.Contains(text, "@") || strings.Contains(text, "%40"),
			"%q", text)
	})
}

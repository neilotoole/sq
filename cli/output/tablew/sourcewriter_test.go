package tablew_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// TestSourceWriter_Resolved verifies that the source writer
// masks a resolved location as literal text, as "sq ls --expand"
// renders it. Text shaped like a ${scheme:path} placeholder in a
// resolved location came from a secret value, so it must not be
// preserved as a template.
func TestSourceWriter_Resolved(t *testing.T) {
	const pw = "p_ssW0rd"
	tests := []struct {
		name    string
		src     *source.Source
		verbose bool
	}{
		{
			// The short form masks credential-shaped text in a file name.
			name: "short",
			src: &source.Source{
				Handle:   "@data",
				Type:     drivertype.CSV,
				Location: location.ParseLiteral(drivertype.CSV, "/data/${file:alice:"+pw+"@db}.csv"),
			},
		},
		{
			// The resolved password is literally "${env:p_ssW0rd}".
			name: "verbose",
			src: &source.Source{
				Handle:   "@app",
				Type:     drivertype.SQLite,
				Location: location.ParseLiteral(drivertype.SQLite, "sqlite3:///data/app.db?_auth_pass=${env:"+pw+"}"),
			},
			verbose: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			coll := &source.Collection{}
			require.NoError(t, coll.Add(tc.src))

			pr := newTestPrinting()
			pr.Verbose = tc.verbose

			buf := &bytes.Buffer{}
			w := tablew.NewSourceWriter(buf, pr)
			require.NoError(t, w.Collection(coll))
			require.NoError(t, w.Source(coll, tc.src))
			require.Contains(t, buf.String(), tc.src.Handle)
			require.NotContains(t, buf.String(), pw)
		})
	}
}

package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// TestSourceEditableText_RoundTrip verifies that the text sq config edit
// presents for a source parses back to the same source, apart from the edit
// the user makes. An empty catalog or schema is rendered commented out, and
// must stay empty when the user edits something else.
func TestSourceEditableText_RoundTrip(t *testing.T) {
	testCases := []struct {
		name    string
		catalog string
		schema  string
	}{
		{name: "empty"},
		{name: "catalog", catalog: "sakila"},
		{name: "schema", schema: "public"},
		{name: "both", catalog: "sakila", schema: "public"},
	}

	reg := &options.Registry{}
	RegisterDefaultOpts(reg)

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			src := &source.Source{
				Handle:   "@data",
				Type:     drivertype.TSV,
				Location: "/tmp/data.tsv",
				Catalog:  tc.catalog,
				Schema:   tc.schema,
			}

			srcReg := &options.Registry{}
			srcReg.Add(filterOptionsForSrc(src.Type, reg.Opts()...)...)

			text, err := sourceEditableText(context.Background(), src, srcReg, false)
			require.NoError(t, err)
			got := string(text)

			if tc.catalog == "" {
				require.Contains(t, got, "\n#catalog: \n")
			}
			if tc.schema == "" {
				require.Contains(t, got, "\n#schema: \n")
			}

			// Uncomment one option, as a user would in the editor.
			key := driver.OptIngestSampleSize.Key()
			commented := "  #" + key + ":"
			require.Contains(t, got, commented)
			lines := strings.Split(got, "\n")
			for i, line := range lines {
				if strings.HasPrefix(line, commented) {
					lines[i] = "  " + key + ": 100"
				}
			}

			src2 := &source.Source{}
			require.NoError(t, ioz.UnmarshallYAML([]byte(strings.Join(lines, "\n")), src2))
			require.Equal(t, src.Handle, src2.Handle)
			require.Equal(t, src.Type, src2.Type)
			require.Equal(t, src.Location, src2.Location)
			require.Equal(t, tc.catalog, src2.Catalog)
			require.Equal(t, tc.schema, src2.Schema)
			require.Equal(t, 100, driver.OptIngestSampleSize.Get(src2.Options))
		})
	}
}

package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// TestSourceEditableText_RoundTrip verifies that the text sq config edit
// presents for a source parses back to the same source, apart from the edit
// the user makes. An empty catalog or schema is rendered commented out, and
// must stay empty when the user edits something else. A catalog or schema of
// only whitespace, which earlier versions of sq config edit saved, parses as
// empty.
func TestSourceEditableText_RoundTrip(t *testing.T) {
	testCases := []struct {
		name        string
		catalog     string
		schema      string
		opts        options.Options
		verbose     bool
		wantCatalog string
		wantSchema  string
	}{
		{name: "empty"},
		{name: "catalog", catalog: "sakila", wantCatalog: "sakila"},
		{name: "schema", schema: "public", wantSchema: "public"},
		{name: "both", catalog: "sakila", schema: "public", wantCatalog: "sakila", wantSchema: "public"},
		{name: "verbose", verbose: true},
		{
			name: "existing_option",
			opts: options.Options{driver.OptIngestHeader.Key(): true},
		},
		{
			name:    "existing_option_verbose",
			opts:    options.Options{driver.OptIngestHeader.Key(): true},
			verbose: true,
		},
		{name: "blank", catalog: " ", schema: "  "},
		{
			name:        "padded",
			catalog:     " sales ",
			schema:      " analytics ",
			wantCatalog: " sales ",
			wantSchema:  " analytics ",
		},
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
				Options:  tc.opts.Clone(),
			}

			srcReg := &options.Registry{}
			srcReg.Add(filterOptionsForSrc(src.Type, reg.Opts()...)...)

			text, err := sourceEditableText(context.Background(), src, srcReg, tc.verbose)
			require.NoError(t, err)
			got := string(text)

			if tc.catalog == "" {
				require.Contains(t, got, "\n#catalog: \n")
			}
			if tc.schema == "" {
				require.Contains(t, got, "\n#schema: \n")
			}

			// Verbose mode shows each option's help.
			help := "  # " + strings.SplitN(driver.OptIngestSampleSize.Help(), "\n", 2)[0]
			if tc.verbose {
				require.Contains(t, got, help)
			} else {
				require.NotContains(t, got, help)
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

			src2, err := parseEditedSource([]byte(strings.Join(lines, "\n")))
			require.NoError(t, err)
			require.Equal(t, src.Handle, src2.Handle)
			require.Equal(t, src.Type, src2.Type)
			require.Equal(t, src.Location, src2.Location)
			require.Equal(t, tc.wantCatalog, src2.Catalog)
			require.Equal(t, tc.wantSchema, src2.Schema)

			// The source keeps its options, and gains only the edited one.
			require.Len(t, src2.Options, len(tc.opts)+1)
			require.Equal(t, 100, driver.OptIngestSampleSize.Get(src2.Options))
			for k, v := range tc.opts {
				require.Equal(t, v, src2.Options[k])
			}
		})
	}
}

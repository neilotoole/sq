package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/mysql"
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

// TestSourceEditableText_MisplacedOptions verifies that the text sq config
// edit presents for a source shows the options saved on it that don't apply
// to it, such as another driver's, so that saving an unrelated edit keeps
// them. See #2150.
func TestSourceEditableText_MisplacedOptions(t *testing.T) {
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)

	src := &source.Source{
		Handle:   "@data",
		Type:     drivertype.CSV,
		Location: "/tmp/data.csv",
		Options: options.Options{
			mysql.OptTinyint1As.Key():    "int",
			OptFormat.Key():              "json",
			driver.OptIngestHeader.Key(): true,
		},
	}

	srcReg := &options.Registry{}
	srcReg.Add(filterOptionsForSrc(src.Type, reg.Opts()...)...)

	text, err := sourceEditableText(context.Background(), src, srcReg, false)
	require.NoError(t, err)
	got := string(text)
	require.Contains(t, got, "\n  "+mysql.OptTinyint1As.Key()+": int\n")
	require.Contains(t, got, "\n  "+OptFormat.Key()+": json\n")
	require.Contains(t, got, "\n  "+driver.OptIngestHeader.Key()+": true\n")

	// Saving the text as is keeps every option.
	src2, err := parseEditedSource(text)
	require.NoError(t, err)
	require.Len(t, src2.Options, len(src.Options))
	require.NoError(t, checkEditedSourceOptions(reg, src, src2))
}

// TestCheckEditedSourceOptions verifies which option changes sq config edit
// accepts for a source: an option that doesn't apply to the source (a
// base-only option, or another driver's) is an error if the edit adds it or
// changes its value, but one already saved can be kept or deleted. See #2150.
func TestCheckEditedSourceOptions(t *testing.T) {
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)

	tinyint := mysql.OptTinyint1As.Key()
	testCases := []struct {
		name    string
		typ     drivertype.Type
		before  options.Options
		after   options.Options
		wantErr string
	}{
		{name: "add_applicable", typ: drivertype.CSV, after: options.Options{driver.OptIngestSampleSize.Key(): 100}},
		{name: "add_csv_opt_to_tsv", typ: drivertype.TSV, after: options.Options{"driver.csv.delim": "pipe"}},
		{
			name:    "add_other_driver",
			typ:     drivertype.CSV,
			after:   options.Options{tinyint: "int"},
			wantErr: "option {" + tinyint + "} does not apply to csv source @data",
		},
		{
			name:    "add_base_only",
			typ:     drivertype.CSV,
			after:   options.Options{OptFormat.Key(): "json"},
			wantErr: "option {" + OptFormat.Key() + "} does not apply to csv source @data",
		},
		{
			name:   "keep_misplaced",
			typ:    drivertype.CSV,
			before: options.Options{tinyint: "int"},
			after:  options.Options{tinyint: "int"},
		},
		{name: "delete_misplaced", typ: drivertype.CSV, before: options.Options{tinyint: "int"}},
		{
			name:    "change_misplaced",
			typ:     drivertype.CSV,
			before:  options.Options{tinyint: "int"},
			after:   options.Options{tinyint: "bool"},
			wantErr: "option {" + tinyint + "} does not apply to csv source @data",
		},
		{name: "unknown_key", typ: drivertype.CSV, after: options.Options{"no.such.option": 1}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			before := &source.Source{Handle: "@data", Type: tc.typ, Options: tc.before}
			after := &source.Source{Handle: "@data", Type: tc.typ, Options: tc.after}
			err := checkEditedSourceOptions(reg, before, after)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

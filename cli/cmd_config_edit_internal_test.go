package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/config/yamlstore"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/drivers/mysql"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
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
				Location: location.Parse(drivertype.TSV, "/tmp/data.tsv"),
				Catalog:  tc.catalog,
				Schema:   tc.schema,
				Options:  tc.opts.Clone(),
			}

			srcReg := &options.Registry{}
			srcReg.Add(filterOptionsForSrc(src.Type(), reg.Opts()...)...)

			text, err := sourceEditableText(context.Background(), src, srcReg, reg, tc.verbose)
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
			require.Equal(t, src.Type(), src2.Type())
			require.Equal(t, src.Location.Reveal(), src2.Location.Reveal())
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
// edit presents for a source shows the options saved on it that don't apply to
// it, such as another driver's, so that saving an unrelated edit keeps them,
// and that they parse back to the same values. Unknown keys and null values
// aren't shown: saving the config drops them anyway. See #2150.
func TestSourceEditableText_MisplacedOptions(t *testing.T) {
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)

	multiline := "a\nb\n\n"
	src := &source.Source{
		Handle:   "@data",
		Location: location.Parse(drivertype.CSV, "/tmp/data.csv"),
		Options: options.Options{
			mysql.OptTinyint1As.Key():    "int",
			OptFormat.Key():              "json",
			OptLogFile.Key():             multiline,
			driver.OptIngestHeader.Key(): true,
			OptDiffDataFormat.Key():      nil,
			"no.such.option":             1,
		},
	}

	for _, verbose := range []bool{false, true} {
		t.Run(tu.Name("verbose", verbose), func(t *testing.T) {
			srcReg := &options.Registry{}
			srcReg.Add(filterOptionsForSrc(src.Type(), reg.Opts()...)...)

			text, err := sourceEditableText(context.Background(), src, srcReg, reg, verbose)
			require.NoError(t, err)
			got := string(text)
			require.Contains(t, got, "\n  "+mysql.OptTinyint1As.Key()+": int\n")
			require.Contains(t, got, "\n  "+OptFormat.Key()+": json\n")
			require.NotContains(t, got, "no.such.option")
			require.NotContains(t, got, "\n\n\n", "no doubled blank line")

			// Saving the text as is keeps every option that was shown, with
			// the same value, and the check accepts it.
			src2, err := parseEditedSource(text)
			require.NoError(t, err)
			require.Equal(t, "int", src2.Options[mysql.OptTinyint1As.Key()])
			require.Equal(t, "json", src2.Options[OptFormat.Key()])
			require.Equal(t, multiline, src2.Options[OptLogFile.Key()])
			require.Equal(t, true, src2.Options[driver.OptIngestHeader.Key()])
			require.NotContains(t, src2.Options, "no.such.option")
			require.NoError(t, checkEditedSourceOptions(reg, src.Handle, src2, src2))
		})
	}
}

// TestCheckEditedSourceOptions verifies which option changes sq config edit
// accepts for a source: an option that doesn't apply to the source (a
// base-only option, or another driver's) is an error if the edit adds it or
// changes its value from what the editor showed, but one already shown can be
// kept or deleted. See #2150.
func TestCheckEditedSourceOptions(t *testing.T) {
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)

	tinyint := mysql.OptTinyint1As.Key()
	otherDriverErr := "option {" + tinyint + "} does not apply to csv source @data"
	testCases := []struct {
		name    string
		typ     drivertype.Type
		shown   options.Options
		after   options.Options
		wantErr string
	}{
		{name: "add_applicable", typ: drivertype.CSV, after: options.Options{driver.OptIngestSampleSize.Key(): 100}},
		{name: "add_csv_opt_to_tsv", typ: drivertype.TSV, after: options.Options{"driver.csv.delim": "pipe"}},
		{name: "add_other_driver", typ: drivertype.CSV, after: options.Options{tinyint: "int"}, wantErr: otherDriverErr},
		{
			name:    "add_base_only",
			typ:     drivertype.CSV,
			after:   options.Options{OptFormat.Key(): "json"},
			wantErr: "config option {" + OptFormat.Key() + "} does not apply to source config",
		},
		{
			name:  "keep_misplaced",
			typ:   drivertype.CSV,
			shown: options.Options{tinyint: "int"},
			after: options.Options{tinyint: "int"},
		},
		{name: "delete_misplaced", typ: drivertype.CSV, shown: options.Options{tinyint: "int"}},
		{
			name:    "change_misplaced",
			typ:     drivertype.CSV,
			shown:   options.Options{tinyint: "int"},
			after:   options.Options{tinyint: "bool"},
			wantErr: otherDriverErr,
		},
		{
			// fmt.Sprint would format both as "<nil>".
			name:    "null_to_string",
			typ:     drivertype.CSV,
			shown:   options.Options{tinyint: nil},
			after:   options.Options{tinyint: "<nil>"},
			wantErr: otherDriverErr,
		},
		{
			// fmt.Sprint would format both as "[a b]".
			name:    "list_to_string",
			typ:     drivertype.CSV,
			shown:   options.Options{tinyint: []any{"a", "b"}},
			after:   options.Options{tinyint: "[a b]"},
			wantErr: otherDriverErr,
		},
		{
			// An edit that changes only the driver keeps an option that no
			// longer applies: the edit didn't add or change it.
			name:  "driver_changed",
			typ:   drivertype.MySQL,
			shown: options.Options{"driver.csv.delim": "comma"},
			after: options.Options{"driver.csv.delim": "comma"},
		},
		{name: "unknown_key", typ: drivertype.CSV, after: options.Options{"no.such.option": 1}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			shown := &source.Source{
				Handle: "@data", Location: location.Parse(drivertype.CSV, ""), Options: tc.shown,
			}
			after := &source.Source{Handle: "@renamed", Location: location.Parse(tc.typ, ""), Options: tc.after}
			err := checkEditedSourceOptions(reg, "@data", shown, after)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// TestApplySourceEdit verifies the steps sq config edit takes after the
// editor exits, with a config store on disk: a valid edit is applied, and an
// invalid one, such as one that adds an option that doesn't apply to the
// source, is rejected, leaving the config unchanged. See #2150.
func TestApplySourceEdit(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)

	testCases := []struct {
		name    string
		edit    func(text string) string
		wantErr string
		check   func(t *testing.T, src *source.Source)
	}{
		{
			name: "valid",
			edit: func(text string) string {
				return strings.Replace(text, "  #"+driver.OptIngestSampleSize.Key()+":",
					"  "+driver.OptIngestSampleSize.Key()+": 100 #", 1)
			},
			check: func(t *testing.T, src *source.Source) {
				t.Helper()
				require.Equal(t, 100, driver.OptIngestSampleSize.Get(src.Options))
				require.Equal(t, "int", src.Options[mysql.OptTinyint1As.Key()], "misplaced option kept")
			},
		},
		{
			name: "add_other_driver",
			edit: func(text string) string {
				return strings.Replace(text, "options:\n", "options:\n  driver.databricks.ansi-mode: false\n", 1)
			},
			wantErr: "option {driver.databricks.ansi-mode} does not apply to csv source @data",
		},
		{
			name: "change_misplaced",
			edit: func(text string) string {
				return strings.Replace(text, mysql.OptTinyint1As.Key()+": int", mysql.OptTinyint1As.Key()+": bool", 1)
			},
			wantErr: "option {" + mysql.OptTinyint1As.Key() + "} does not apply to csv source @data",
		},
		{
			name: "rename to uppercase",
			edit: func(text string) string {
				return strings.Replace(text, "@data", "@Data", 1)
			},
			wantErr: `new name "Data" must be lowercase`,
		},
		{
			name: "unknown_option",
			edit: func(text string) string {
				return strings.Replace(text, "options:\n", "options:\n  ingest.sample-sise: 100\n", 1)
			},
			wantErr: "invalid config key: ingest.sample-sise",
		},
		{
			name: "unknown_field",
			edit: func(text string) string {
				return strings.Replace(text, "#catalog: ", "catalgo: x", 1)
			},
			wantErr: `unknown field "catalgo"`,
		},
		{
			name: "option_not_indented",
			edit: func(text string) string {
				return strings.Replace(text, "options:\n", "ingest.sample-size: 100\noptions:\n", 1)
			},
			wantErr: `unknown field "ingest.sample-size"`,
		},
		{
			name: "rename_with_empty_location",
			edit: func(text string) string {
				text = strings.Replace(text, "@data", "@data2", 1)
				return strings.Replace(text, "location: /tmp/data.csv", "location:", 1)
			},
			wantErr: "@data2: location is empty",
		},
		{
			name: "empty_driver",
			edit: func(text string) string {
				return strings.Replace(text, "driver: csv", "driver:", 1)
			},
			wantErr: "@data: driver type is empty or unknown",
		},
		{
			name: "rename_with_bad_value",
			edit: func(text string) string {
				text = strings.Replace(text, "@data", "@data2", 1)
				return strings.Replace(text, "options:\n", "options:\n  ingest.sample-size: many\n", 1)
			},
			wantErr: "ingest.sample-size",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfgPath := filepath.Join(tu.TempDir(t), "sq.yml")
			store := &yamlstore.Store{Path: cfgPath, OptionsRegistry: reg}
			cfg := config.New()
			src := &source.Source{
				Handle:   "@data",
				Location: location.Parse(drivertype.CSV, "/tmp/data.csv"),
				Options:  options.Options{mysql.OptTinyint1As.Key(): "int"},
			}
			require.NoError(t, cfg.Collection.Add(src))
			require.NoError(t, store.Save(ctx, cfg))
			saved, err := os.ReadFile(cfgPath)
			require.NoError(t, err)

			ru := &run.Run{Config: cfg, ConfigStore: store, OptionsRegistry: reg}
			srcReg := &options.Registry{}
			srcReg.Add(filterOptionsForSrc(src.Type(), reg.Opts()...)...)
			before, err := sourceEditableText(ctx, src, srcReg, reg, false)
			require.NoError(t, err)
			after := tc.edit(string(before))
			require.NotEqual(t, string(before), after, "the edit changes the text")

			err = applySourceEdit(ctx, ru, src, before, []byte(after))
			if tc.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.wantErr)
				require.NoError(t, store.Save(ctx, cfg))
				got, err := os.ReadFile(cfgPath)
				require.NoError(t, err)
				require.Equal(t, string(saved), string(got), "the config is unchanged")
				return
			}
			require.NoError(t, err)
			require.NoError(t, store.Save(ctx, cfg))

			cfg2, err := store.Load(ctx)
			require.NoError(t, err)
			src2, err := cfg2.Collection.Get("@data")
			require.NoError(t, err)
			tc.check(t, src2)
		})
	}
}

// TestParseEditedSource_TypeError verifies that the error for a field of the
// wrong type names the field as one of a Source, which is what the user edited.
func TestParseEditedSource_TypeError(t *testing.T) {
	_, err := parseEditedSource([]byte("handle: [x]\n"))
	require.ErrorContains(t, err, "into Go struct field Source.Handle of type string")
}

// TestApplySourceEdit_UppercaseHandle verifies that a source with an uppercase
// handle, which an older sq could save, can be edited without a rename.
func TestApplySourceEdit_UppercaseHandle(t *testing.T) {
	ctx := context.Background()
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)
	store := &yamlstore.Store{Path: filepath.Join(tu.TempDir(t), "sq.yml"), OptionsRegistry: reg}
	cfg := config.New()
	src := &source.Source{Handle: "@Data", Location: location.Parse(drivertype.CSV, "/tmp/data.csv")}
	require.NoError(t, cfg.Collection.Add(src))
	require.NoError(t, store.Save(ctx, cfg))

	srcReg := &options.Registry{}
	srcReg.Add(filterOptionsForSrc(src.Type(), reg.Opts()...)...)
	before, err := sourceEditableText(ctx, src, srcReg, reg, false)
	require.NoError(t, err)
	after := strings.Replace(string(before), "/tmp/data.csv", "/tmp/data2.csv", 1)
	require.NotEqual(t, string(before), after, "the edit changes the text")

	ru := &run.Run{Config: cfg, ConfigStore: store, OptionsRegistry: reg}
	require.NoError(t, applySourceEdit(ctx, ru, src, before, []byte(after)))
	require.NoError(t, store.Save(ctx, cfg))

	cfg2, err := store.Load(ctx)
	require.NoError(t, err)
	src2, err := cfg2.Collection.Get("@Data")
	require.NoError(t, err)
	require.Equal(t, "/tmp/data2.csv", src2.Location.Reveal())
}

// TestGetOptionsEditableText_Hidden checks that the text to edit has a hidden
// option only if it's set.
func TestGetOptionsEditableText_Hidden(t *testing.T) {
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)
	key := driver.OptJoinEngine.Key()
	for _, verbose := range []bool{false, true} {
		got := getOptionsEditableText(reg, options.Options{}, verbose)
		require.Contains(t, got, driver.OptIngestCache.Key())
		require.NotContains(t, got, key)

		got = getOptionsEditableText(reg, options.Options{key: driver.JoinEngineDuckDB}, verbose)
		require.Contains(t, got, key+": "+driver.JoinEngineDuckDB)
	}
}

// TestGetOptionsEditableText_RoundTrip checks that saving the text to edit
// without a change keeps the value of each option. A value that ends in line
// breaks must not absorb the blank line that follows it in the text.
func TestGetOptionsEditableText_RoundTrip(t *testing.T) {
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)
	for _, verbose := range []bool{false, true} {
		for _, val := range []string{"? %H", "a\tb", "a\n", "a\n\n", "a\n\n\n", "a    \n", "a\n  b"} {
			t.Run(fmt.Sprintf("verbose_%v/%q", verbose, val), func(t *testing.T) {
				want := options.Options{OptTimeFormat.Key(): val, OptDateFormat.Key(): "DateOnly"}
				text := getOptionsEditableText(reg, want, verbose)

				got := options.Options{}
				require.NoError(t, ioz.UnmarshallYAML([]byte(text), &got))
				require.Equal(t, want, got)
			})
		}
	}
}

package csv

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// ExecInsert is exported for testing.
var ExecInsert = execInsert

func Test_isCSV(t *testing.T) {
	t.Parallel()

	const (
		comma = ','
		tab   = '\t'
	)

	testCases := []struct {
		delim rune
		want  float32
		input string
	}{
		{delim: comma, input: "", want: scoreNo},
		{delim: comma, input: "a", want: scoreMaybe},
		{delim: comma, input: "a,b", want: scoreMaybe},
		{delim: comma, input: "a,b\n", want: scoreMaybe},
		{delim: comma, input: "a,b\na,b", want: scoreProbably},
		{delim: comma, input: "a,b\na,b\na,b", want: scoreTwoCols},
		{delim: comma, input: "a,b\na,b\na,b\na,b", want: scoreTwoCols},
		{delim: comma, input: "a,b,c\na,b,c\na,b,c", want: scoreYes},
		{delim: comma, input: "a,b\na,b,c", want: scoreNo}, // Fields per record not equal
		{delim: tab, input: "", want: scoreNo},
		{delim: tab, input: "a", want: scoreMaybe},
		{delim: tab, input: "a\tb", want: scoreMaybe},
		{delim: tab, input: "a\tb\n", want: scoreMaybe},
		{delim: tab, input: "a\tb\na\tb", want: scoreProbably},
		{delim: tab, input: "a\tb\na\tb\na\tb", want: scoreTwoCols},
		{delim: tab, input: "a\tb\tc\na\tb\tc\na\tb\tc", want: scoreYes},
		{delim: tab, input: "a\tb\na\tb\tc", want: scoreNo}, // Fields per record not equal
	}

	for i, tc := range testCases {
		t.Run(fmt.Sprintf("%d %s", i, tc.input), func(t *testing.T) {
			t.Parallel()

			cr := csv.NewReader(&crFilterReader{r: strings.NewReader(tc.input)})
			cr.Comma = tc.delim

			got := isCSV(context.Background(), cr, initialSampleRows)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestDetectCSVOrTSV_TwoColumns verifies that a consistent two-column CSV or
// TSV with at least three rows is detected (#2453), while shorter text, and
// irregular text that averages two fields per row or fewer, still score below
// the detection threshold.
func TestDetectCSVOrTSV_TwoColumns(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name      string
		input     string
		wantType  drivertype.Type
		wantScore float32
	}{
		{
			name:      "csv",
			input:     "name,score\nalice,90\nbob,85\n",
			wantType:  drivertype.CSV,
			wantScore: scoreTwoCols,
		},
		{
			name:      "tsv",
			input:     "name\tscore\nalice\t90\nbob\t85\n",
			wantType:  drivertype.TSV,
			wantScore: scoreTwoCols,
		},
		{
			// Every row has two fields with either delimiter. Commas are
			// common in text, and tabs aren't, so it's TSV.
			name:      "tsv_comma_in_every_row",
			input:     "alice\tOslo, NO\nbob\tParis, FR\ncarl\tRome, IT\n",
			wantType:  drivertype.TSV,
			wantScore: scoreTwoCols,
		},
		{
			// Comma gives the rows different numbers of fields.
			name:      "tsv_several_commas",
			input:     "name\tnote\nalice\tred, green, blue\nbob\tone, two, three\ncarl\tp, q, r\n",
			wantType:  drivertype.TSV,
			wantScore: scoreTwoCols,
		},
		{
			// As above, but every row has a comma. Only tabs get
			// scoreRaggedTabs, so it's still TSV.
			name:      "tsv_several_commas_every_row",
			input:     "alice\tred, green\nbob\tone, two, three\ncarl\tp, q, r\n",
			wantType:  drivertype.TSV,
			wantScore: scoreTwoCols,
		},
		{
			// Tab gives the rows different numbers of fields.
			name:      "csv_several_tabs",
			input:     "k,v\na,x\ty\tz\nb,p\tq\tr\n",
			wantType:  drivertype.CSV,
			wantScore: scoreTwoCols,
		},
		{
			// The delimiters tie until the last row, which is outside the
			// initial sample and has no tab.
			name:      "csv_tie_in_initial_sample",
			input:     strings.Repeat("1,East\tWing\n", initialSampleRows) + "2,Main Hall\n",
			wantType:  drivertype.CSV,
			wantScore: scoreTwoCols,
		},
		{
			// One row is short, so reading it as TSV gives an error. Reading it
			// as CSV would split every row at its one comma.
			name:      "tsv_short_row_comma_in_every_row",
			input:     "id\tname, first\tnote\n1\tSmith, Al\tok\n2\tJones, Bo\n3\tKing, Cy\tok\n",
			wantType:  drivertype.TSV,
			wantScore: scoreRaggedTabs,
		},
		{
			// As above, but the odd row is outside the initial sample.
			name:      "tsv_long_row_after_initial_sample",
			input:     strings.Repeat("1\tOslo, NO\n", initialSampleRows) + "2\tParis, FR\textra\n",
			wantType:  drivertype.TSV,
			wantScore: scoreRaggedTabs,
		},
		{
			// It scores as CSV, so the JSONA detector must score higher. See
			// TestFiles_DetectType_twoColumnContent.
			name:      "jsona",
			input:     "[1,2]\n[3,4]\n[5,6]\n",
			wantType:  drivertype.CSV,
			wantScore: scoreTwoCols,
		},
		{
			name:      "csv_two_rows",
			input:     "name,score\nalice,90\n",
			wantType:  drivertype.CSV,
			wantScore: scoreProbably,
		},
		{
			name:      "prose",
			input:     "Hello, world\nGoodbye\nThanks, friend, again\n",
			wantType:  drivertype.CSV,
			wantScore: scoreProbably,
		},
		{
			name: "log",
			input: "2026-12-29 10:00:00 INFO started\n" +
				"2026-12-29 10:00:01 INFO loaded, 3 rows\n" +
				"2026-12-29 10:00:02 ERROR failed\n",
			wantType:  drivertype.CSV,
			wantScore: scoreProbably,
		},
		{
			name:      "source_code",
			input:     "func main() {\n\tx, y := 1, 2\n\tprintln(x, y)\n}\n",
			wantType:  drivertype.CSV,
			wantScore: scoreProbably,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			newRdrFn := func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(tc.input)), nil
			}

			gotType, gotScore, err := DetectCSVOrTSV(context.Background(), newRdrFn)
			require.NoError(t, err)
			require.Equal(t, tc.wantType, gotType)
			require.Equal(t, tc.wantScore, gotScore)
		})
	}
}

func Test_detectColKinds(t *testing.T) {
	testCases := []struct {
		name      string
		recs      [][]string
		wantKinds []kind.Kind
		wantErr   bool
	}{
		{
			name:    "empty",
			recs:    [][]string{},
			wantErr: true,
		},
		{
			name: "basic",
			recs: [][]string{
				{"1", "true", "hello", "0.0"},
				{"2", "false", "world", "1"},
				{"3", "true", "", "7.7"},
				{"", "", "", ""},
			},
			wantKinds: []kind.Kind{kind.Int, kind.Bool, kind.Text, kind.Decimal},
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.name), func(t *testing.T) {
			gotKinds, _, _, gotErr := detectColKinds(t.Context(), tc.recs, nil, kind.DecimalRange{})
			if tc.wantErr {
				require.Error(t, gotErr)
				return
			}

			require.NoError(t, gotErr)
			require.Equal(t, stringz.Strings(tc.wantKinds), stringz.Strings(gotKinds))
		})
	}
}

func TestCRFilterReader(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"\r", "\n"},
		{"\r\n", "\r\n"},
		{"\r\r\n", "\n\r\n"},
		{"a\rb\rc", "a\nb\nc"},
		{" \r ", " \n "},
		{" \r\n\n", " \r\n\n"},
		{"\r \n", "\n \n"},
		{"abc\r", "abc\n"},
		{"abc\r\n\r", "abc\r\n\n"},
	}

	for _, tc := range testCases {
		filter := &crFilterReader{r: bytes.NewReader([]byte(tc.in))}
		actual, err := io.ReadAll(filter)
		require.Nil(t, err)
		require.Equal(t, tc.want, string(actual))
	}
}

func TestSkipBOM(t *testing.T) {
	t.Parallel()

	const bom = "\xef\xbb\xbf"

	testCases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"bom_only", bom, ""},
		{"partial_bom", "\xef\xbb", "\xef\xbb"},
		{"bom_data", bom + "a,b\n", "a,b\n"},
		{"no_bom", "a,b\n", "a,b\n"},
		{"double_bom", bom + bom + "a", bom + "a"},
		{"mid_file_bom", "a," + bom + "b", "a," + bom + "b"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := io.ReadAll(skipBOM(strings.NewReader(tc.in)))
			require.NoError(t, err)
			require.Equal(t, tc.want, string(got))
		})
	}
}

// TestDetectType_BOM verifies that type detection skips a leading UTF-8 BOM.
// A BOM before a quoted first field is a parse error for encoding/csv, so
// without the skip, detection fails for such a file when there's no file
// extension to go on, e.g. when reading from stdin.
func TestDetectType_BOM(t *testing.T) {
	t.Parallel()

	const bom = "\xef\xbb\xbf"

	testCases := []struct {
		name  string
		typ   drivertype.Type
		input string
	}{
		{"csv", drivertype.CSV, bom + "id,name,age\n1,alice,30\n2,bob,40\n"},
		{"csv_quoted_header", drivertype.CSV, bom + "\"id\",\"name\",\"age\"\n1,alice,30\n2,bob,40\n"},
		{"tsv", drivertype.TSV, bom + "id\tname\tage\n1\talice\t30\n2\tbob\t40\n"},
		{"tsv_quoted_header", drivertype.TSV, bom + "\"id\"\t\"name\"\t\"age\"\n1\talice\t30\n2\tbob\t40\n"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			newRdrFn := func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(tc.input)), nil
			}

			gotType, gotScore, err := detectType(context.Background(), tc.typ, newRdrFn, initialSampleRows)
			require.NoError(t, err)
			require.Equal(t, tc.typ, gotType)
			require.Equal(t, scoreYes, gotScore)
		})
	}
}

// TestDetectType_TSVWithCommas verifies that a TSV whose values contain
// commas is detected as TSV, not CSV (#1764). Comma splits the header into
// one field and the data rows into three, which must score below the
// consistent three fields per row that tab gives.
func TestDetectType_TSVWithCommas(t *testing.T) {
	t.Parallel()

	const input = "street\tcity\tzip\n" +
		"1 Main St, Apt 2\tSpringfield, IL\t62701\n" +
		"5 Oak Ave, Unit 3\tPortland, OR\t97201\n" +
		"9 Elm Rd, Suite 4\tAustin, TX\t73301\n"

	newRdrFn := func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(input)), nil
	}

	ctx := context.Background()
	_, csvScore, err := DetectCSV(ctx, newRdrFn)
	require.NoError(t, err)
	gotType, tsvScore, err := DetectTSV(ctx, newRdrFn)
	require.NoError(t, err)

	require.Equal(t, drivertype.TSV, gotType)
	require.Equal(t, scoreYes, tsvScore)
	require.Less(t, csvScore, tsvScore, "CSV must score below TSV")
}

// TestGetDelimiter verifies the delimiter used to read a source. A TSV source
// defaults to tab, including when driver.csv.delim is present in the source's
// options with a null value, as config ls --src reports it, or with a value
// that can't be converted to a string, such as a YAML list. See #2104.
func TestGetDelimiter(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		typ     drivertype.Type
		opts    options.Options
		want    rune
		wantErr bool
	}{
		{name: "csv_unset", typ: drivertype.CSV, want: ','},
		{name: "tsv_unset", typ: drivertype.TSV, want: '\t'},
		{name: "csv_null", typ: drivertype.CSV, opts: options.Options{OptDelim.Key(): nil}, want: ','},
		{name: "tsv_null", typ: drivertype.TSV, opts: options.Options{OptDelim.Key(): nil}, want: '\t'},
		{name: "csv_alias", typ: drivertype.CSV, opts: options.Options{OptDelim.Key(): "pipe"}, want: '|'},
		{name: "tsv_alias", typ: drivertype.TSV, opts: options.Options{OptDelim.Key(): "pipe"}, want: '|'},
		{name: "tsv_comma", typ: drivertype.TSV, opts: options.Options{OptDelim.Key(): "comma"}, want: ','},
		{name: "tsv_char", typ: drivertype.TSV, opts: options.Options{OptDelim.Key(): ";"}, want: ';'},
		{name: "csv_unknown", typ: drivertype.CSV, opts: options.Options{OptDelim.Key(): "nope"}, wantErr: true},
		{name: "csv_empty", typ: drivertype.CSV, opts: options.Options{OptDelim.Key(): ""}, wantErr: true},
		{name: "tsv_empty", typ: drivertype.TSV, opts: options.Options{OptDelim.Key(): ""}, wantErr: true},
		// A value that isn't a string or scalar, such as a YAML list, can't
		// be converted, so the default for the driver type applies.
		{name: "csv_list", typ: drivertype.CSV, opts: options.Options{OptDelim.Key(): []any{"a", "b"}}, want: ','},
		{name: "tsv_list", typ: drivertype.TSV, opts: options.Options{OptDelim.Key(): []any{"a", "b"}}, want: '\t'},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := &source.Source{Handle: "@data", Location: location.Parse(tc.typ, ""), Options: tc.opts}
			got, err := getDelimiter(src)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, string(tc.want), string(got))
		})
	}
}

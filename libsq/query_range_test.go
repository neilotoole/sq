package libsq_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestQuery_rowRange runs row ranges on each database, written with numbers and
// with query variables. The SQL and the records must be the same for both.
func TestQuery_rowRange(t *testing.T) {
	t.Parallel()

	// MySQL's rownum() uses a variable with a random name.
	rowNumVar := regexp.MustCompile(`@row_number_\w+`)

	const small = ` | .actor | where(.actor_id < 7) | .actor_id | order_by(.actor_id) | `
	testCases := []struct {
		name string
		// query is the query, with $a and $b for the variables.
		query   string
		a, b    string
		wantIDs []int64
	}{
		{name: "both", query: small + `.[$a:$b]`, a: "2", b: "4", wantIDs: []int64{3, 4}},
		{name: "start", query: small + `.[$a:]`, a: "4", wantIDs: []int64{5, 6}},
		{name: "end", query: small + `.[:$b]`, b: "2", wantIDs: []int64{1, 2}},
		{name: "single", query: small + `.[$a]`, a: "3", wantIDs: []int64{4}},
		{name: "past_end", query: small + `.[$a:$b]`, a: "5", b: "100", wantIDs: []int64{6}},
		{name: "empty", query: small + `.[$a:$b]`, a: "0", b: "0"},
		{name: "empty_offset", query: small + `.[$a:$b]`, a: "2", b: "2"},
		{name: "backwards", query: small + `.[$a:$b]`, a: "5", b: "2"},
		{name: "backwards_unique", query: ` | .actor | .actor_id | unique | .[$a:$b]`, a: "5", b: "2"},
		{name: "backwards_by_one", query: small + `.[$a:$b]`, a: "2", b: "1"},
		{name: "empty_count", query: small + `.[$a:$b] | count`, a: "5", b: "2", wantIDs: []int64{0}},
		{name: "then_where", query: small + `.[$a:$b] | where(.actor_id > 3)`, a: "2", b: "4", wantIDs: []int64{4}},
		{
			// The plan depends on whether the range skips rows.
			name: "then_rownum", query: small + `.[$a:$b] | rownum()`, a: "2", b: "4",
			wantIDs: []int64{1, 2},
		},
	}

	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			src := th.Source(handle)

			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					query := src.Handle + tc.query
					literalQuery := strings.NewReplacer("$a", tc.a, "$b", tc.b).Replace(query)
					newQC := func(args map[string]any) *libsq.QueryContext {
						return &libsq.QueryContext{
							Collection: th.NewCollection(src.Handle), Grips: th.Grips(), Args: args,
						}
					}
					args := map[string]any{"a": json.Number(tc.a), "b": json.Number(tc.b)}

					want, err := libsq.SLQ2SQL(th.Context, newQC(nil), literalQuery)
					require.NoError(t, err)
					got, err := libsq.SLQ2SQL(th.Context, newQC(args), query)
					require.NoError(t, err)
					require.Equal(t, rowNumVar.ReplaceAllString(want.SQL, ""), rowNumVar.ReplaceAllString(got.SQL, ""))

					sink, err := th.QuerySLQWithContext(query, newQC(args))
					require.NoError(t, err)
					require.Len(t, sink.Recs, len(tc.wantIDs))
					for i, id := range tc.wantIDs {
						assertSinkCellInt(i, 0, id)(t, sink)
					}
				})
			}
		})
	}
}

// TestQuery_rowRange_argValue checks which values a query variable in a row
// range can have.
func TestQuery_rowRange_argValue(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	const wantErr = "query variable $n in row range .[0:$n] must be a whole number of zero or more"
	testCases := []struct {
		name    string
		args    map[string]any
		want    int
		wantErr string
	}{
		{name: "zero", args: map[string]any{"n": json.Number("0")}},
		{name: "negative_zero", args: map[string]any{"n": json.Number("-0")}},
		{name: "int", args: map[string]any{"n": json.Number("20")}, want: 20},
		{name: "whole_decimal", args: map[string]any{"n": json.Number("20.0")}, want: 20},
		{name: "exponent", args: map[string]any{"n": json.Number("2e1")}, want: 20},
		{name: "over_int", args: map[string]any{"n": json.Number("99999999999999999999")}, want: sakila.TblActorCount},
		{name: "over_float", args: map[string]any{"n": json.Number("1e999")}, want: sakila.TblActorCount},
		{name: "small_exponent", args: map[string]any{"n": json.Number("2000e-2")}, want: 20},
		{name: "over_exponent", args: map[string]any{"n": json.Number("1e99999999999999999999")}, want: sakila.TblActorCount},
		{name: "zero_exponent", args: map[string]any{"n": json.Number("0.0e99999999999999999999")}},
		{name: "almost_whole", args: map[string]any{"n": json.Number("1.00000000000000001")}, wantErr: wantErr},
		{name: "almost_zero", args: map[string]any{"n": json.Number("1e-999")}, wantErr: wantErr},
		{name: "almost_zero_negative", args: map[string]any{"n": json.Number("-1e-999")}, wantErr: wantErr},
		{name: "under_exponent", args: map[string]any{"n": json.Number("1e-99999999999999999999")}, wantErr: wantErr},
		{name: "negative", args: map[string]any{"n": json.Number("-1")}, wantErr: wantErr},
		{name: "under_int", args: map[string]any{"n": json.Number("-99999999999999999999")}, wantErr: wantErr},
		{name: "fraction", args: map[string]any{"n": json.Number("1.5")}, wantErr: wantErr},
		{name: "string", args: map[string]any{"n": "5"}, wantErr: wantErr + ", but is a string"},
		{name: "bool", args: map[string]any{"n": true}, wantErr: wantErr + ", but is a boolean"},
		{name: "null", args: map[string]any{"n": nil}, wantErr: wantErr + ", but is null"},
		{name: "missing", wantErr: "no --arg or --argjson value found for query variable $n"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			sink, err := th.QuerySLQWithContext(src.Handle+` | .actor | .[0:$n]`, &libsq.QueryContext{
				Collection: th.NewCollection(src.Handle), Grips: th.Grips(), Args: tc.args,
			})
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Len(t, sink.Recs, tc.want)
		})
	}
}

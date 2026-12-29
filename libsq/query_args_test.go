package libsq_test

import (
	"encoding/json"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

//nolint:exhaustive
func TestQuery_args(t *testing.T) {
	t.Parallel()
	testCases := []queryTestCase{
		{
			name:    "arg_value_string",
			in:      `@sakila | .actor | where(.first_name == $first)`,
			args:    map[string]any{"first": "TOM"},
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" = 'TOM'`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` = 'TOM'",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` = 'TOM'",
			},
			wantRecCount: 2,
		},
		{
			name:    "arg_value_string_2",
			in:      `@sakila | .actor | where(.first_name == $first && .last_name == $last)`,
			args:    map[string]any{"first": "TOM", "last": "MIRANDA"},
			wantSQL: `SELECT * FROM "actor" WHERE "first_name" = 'TOM' AND "last_name" = 'MIRANDA'`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `first_name` = 'TOM' AND `last_name` = 'MIRANDA'",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `first_name` = 'TOM' AND `last_name` = 'MIRANDA'",
			},
			wantRecCount: 1,
		},
		{
			// SQLite doesn't convert a string to compare it with an expression.
			name:    "arg_value_number",
			in:      `@sakila | .actor | where(.actor_id + 1 == $n)`,
			args:    map[string]any{"n": json.Number("39")},
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id"+1 = 39`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id`+1 = 39",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id`+1 = 39",
			},
			wantRecCount: 1,
		},
		{
			name:    "arg_value_number_operand",
			in:      `@sakila | .actor | where(.actor_id + $n == 37)`,
			args:    map[string]any{"n": json.Number("-1")},
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id"+-1 = 37`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id`+-1 = 37",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id`+-1 = 37",
			},
			wantRecCount: 1,
		},
		{
			name:    "arg_value_decimal",
			in:      `@sakila | .actor | where(.actor_id < $n)`,
			args:    map[string]any{"n": json.Number("38.5")},
			wantSQL: `SELECT * FROM "actor" WHERE "actor_id" < 38.5`,
			override: driverMap{
				drivertype.MySQL:      "SELECT * FROM `actor` WHERE `actor_id` < 38.5",
				drivertype.ClickHouse: "SELECT * FROM `actor` WHERE `actor_id` < 38.5",
			},
			wantRecCount: 38,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			execQueryTestCase(t, tc)
		})
	}
}

// TestQuery_argSameAsLiteral checks that a query variable has the same meaning
// as the equivalent literal: the SQL is the same, and so are the records.
func TestQuery_argSameAsLiteral(t *testing.T) {
	t.Parallel()

	type argTestCase struct {
		name string
		// val is the value of $v.
		val any
		// query is the query, with $v for the value.
		query string
		// literal replaces $v.
		literal string
		// renderOnly is true if a database can't execute the query, which is
		// so for the literal too. Then only the SQL is checked.
		renderOnly bool
	}
	testCases := []argTestCase{
		{name: "null_right_eq", val: nil, literal: "null", query: `.rental | where(.return_date == $v) | count`},
		{name: "null_left_eq", val: nil, literal: "null", query: `.rental | where($v == .return_date) | count`},
		{name: "null_right_ne", val: nil, literal: "null", query: `.rental | where(.return_date != $v) | count`},
		{name: "null_left_ne", val: nil, literal: "null", query: `.rental | where($v != .return_date) | count`},
		{
			name: "null_right_parens", val: nil, literal: "null",
			query: `.rental | where(.return_date == ($v)) | count`,
		},
		{
			name: "null_left_parens", val: nil, literal: "null",
			query: `.rental | where((($v)) != .return_date) | count`,
		},
		{
			name: "null_in_or", val: nil, literal: "null",
			query: `.rental | where($v == .return_date || .rental_id < 3) | count`,
		},
		{name: "string", val: `O'B\`, literal: `"O'B\\"`, query: `.actor | where(.last_name != $v) | count`},
		{
			name: "negative", val: json.Number("-38"), literal: "-38",
			query: `.actor | where(.actor_id - $v > 100) | count`,
		},
		{
			name: "negated", val: json.Number("-38"), literal: "-38",
			query: `.actor | where(.actor_id > - $v) | count`, renderOnly: true,
		},
		{
			name: "negative_factor", val: json.Number("-2"), literal: "-2",
			query: `.actor | where(.actor_id * $v < -20) | count`, renderOnly: true,
		},
		{
			name: "exponent", val: json.Number("1e1"), literal: "1e1",
			query: `.actor | where(.actor_id < $v) | count`,
		},
		{
			name: "many_digits", val: json.Number("12345678901234567890.12345678"), literal: "12345678901234567890.12345678",
			query: `.actor | where(.actor_id < $v) | count`,
		},
		{
			name: "true", val: true, literal: "true",
			query: `.customer | where(.active == $v) | count`, renderOnly: true,
		},
		{
			name: "false", val: false, literal: "false",
			query: `.customer | where($v != .active) | count`, renderOnly: true,
		},
		{name: "null_both", val: nil, literal: "null", query: `.actor | where($v == $v) | count`, renderOnly: true},
	}

	// In all of these but like and ilike, the wildcards match only themselves.
	for _, fn := range []string{
		"contains", "startswith", "endswith", "like", "icontains", "istartswith", "iendswith", "ilike",
	} {
		query := `.actor | where(` + fn + `(.first_name, $v)) | count`
		for _, tc := range []struct{ name, val, literal string }{
			{"text", "AN", `"AN"`},
			{"empty", "", `""`},
			{"wildcards", "%A_", `"%A_"`},
			// In like, a backslash must be a valid escape on Databricks and BigQuery.
			{"escapes", `|[A]'"é\%`, `"|[A]'\"é\\%"`},
			{"number", "1", `"1"`},
		} {
			testCases = append(testCases, argTestCase{
				name: fn + "_" + tc.name, val: tc.val, literal: tc.literal, query: query,
			})
		}
	}

	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			src := th.Source(handle)

			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					query := src.Handle + tc.query
					literalQuery := strings.ReplaceAll(query, "$v", tc.literal)
					newQC := func(args map[string]any) *libsq.QueryContext {
						return &libsq.QueryContext{
							Collection: th.NewCollection(src.Handle), Grips: th.Grips(), Args: args,
						}
					}
					args := map[string]any{"v": tc.val}

					want, err := libsq.SLQ2SQL(th.Context, newQC(nil), literalQuery)
					require.NoError(t, err)
					got, err := libsq.SLQ2SQL(th.Context, newQC(args), query)
					require.NoError(t, err)
					require.Equal(t, want.SQL, got.SQL)
					if tc.renderOnly {
						return
					}

					wantSink, err := th.QuerySLQWithContext(literalQuery, newQC(nil))
					require.NoError(t, err)
					gotSink, err := th.QuerySLQWithContext(query, newQC(args))
					require.NoError(t, err)
					require.Len(t, gotSink.Recs, 1)
					require.Equal(t, wantSink.Recs, gotSink.Recs)
				})
			}
		})
	}
}

// TestQuery_argInvalid checks that a value that libsq.QueryContext.Args doesn't
// allow is an error that doesn't include the value.
func TestQuery_argInvalid(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	for _, val := range []any{
		json.Number(""),
		json.Number("1 OR 1=1"),
		json.Number(" 1"),
		json.Number("1\n"),
		json.Number("true"),
		json.Number("[1]"),
		json.Number(`"1"`),
		38,
		[]any{"canary"},
		map[string]any{"canary": true},
	} {
		_, err := libsq.SLQ2SQL(th.Context, &libsq.QueryContext{
			Collection: th.NewCollection(src.Handle),
			Grips:      th.Grips(),
			Args:       map[string]any{"v": val},
		}, src.Handle+`.actor | where(.actor_id == $v)`)
		require.ErrorContains(t, err, "query variable $v", "%T: %v", val, val)
		require.NotContains(t, err.Error(), "canary")
		require.NotContains(t, err.Error(), "OR")
	}
}

// TestQuery_argStringFunc checks that a query variable in contains and the
// similar functions must have a value, and that it must be a string.
func TestQuery_argStringFunc(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	testCases := []struct {
		args    map[string]any
		name    string
		wantErr string
	}{
		{name: "number", args: map[string]any{"v": json.Number("42")}, wantErr: "but is a number"},
		{name: "boolean", args: map[string]any{"v": true}, wantErr: "but is a boolean"},
		{name: "null", args: map[string]any{"v": nil}, wantErr: "but is null"},
		{name: "missing", wantErr: "no --arg or --argjson value found for query variable $v"},
	}

	for _, fn := range []string{
		"contains", "icontains", "startswith", "istartswith",
		"endswith", "iendswith", "like", "ilike",
	} {
		for _, tc := range testCases {
			_, err := libsq.SLQ2SQL(th.Context, &libsq.QueryContext{
				Collection: th.NewCollection(src.Handle), Grips: th.Grips(), Args: tc.args,
			}, src.Handle+`.actor | where(`+fn+`(.first_name, $v))`)
			require.ErrorContains(t, err, tc.wantErr, "%s: %s", fn, tc.name)
			if tc.args != nil {
				require.ErrorContains(t, err, "query variable $v in "+fn+"() must be a string")
				require.NotContains(t, err.Error(), "42")
			}
		}
	}
}

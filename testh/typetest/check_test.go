package typetest_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh/typetest"
)

func TestDiffMeta(t *testing.T) {
	cols := mustResolve(t, intCase("int"))
	want := cols[1] // col_int_n

	matching := func() *metadata.Column {
		return &metadata.Column{
			Name:       "col_int_n",
			BaseType:   "int",
			ColumnType: "int",
			Kind:       kind.Int,
			Nullable:   true,
		}
	}

	require.Empty(t, typetest.DiffMeta("TableMetadata", "v9.1.0", matching(), want))

	testCases := []struct {
		field  string
		mutate func(c *metadata.Column)
	}{
		{"base_type", func(c *metadata.Column) { c.BaseType = "bigint" }},
		{"column_type", func(c *metadata.Column) { c.ColumnType = "int(11)" }},
		{"kind", func(c *metadata.Column) { c.Kind = kind.Decimal }},
		{"nullable", func(c *metadata.Column) { c.Nullable = false }},
		{"default_value", func(c *metadata.Column) { c.DefaultValue = "0" }},
	}
	for _, tc := range testCases {
		t.Run(tc.field, func(t *testing.T) {
			got := matching()
			tc.mutate(got)
			msgs := typetest.DiffMeta("SourceMetadata", "v9.1.0", got, want)
			require.Len(t, msgs, 1)
			for _, s := range []string{"SourceMetadata", "col_int_n", "INT", "v9.1.0", tc.field} {
				require.Contains(t, msgs[0], s)
			}
		})
	}
}

func TestDiffMeta_Flags(t *testing.T) {
	base := func() *metadata.Column {
		return &metadata.Column{
			Name: "col_int", BaseType: "int", ColumnType: "int", Kind: kind.Int,
		}
	}
	testCases := []struct {
		name    string
		want    typetest.Want
		mutate  func(c *metadata.Column)
		wantMsg string // empty: no message
	}{
		{name: "identity", want: typetest.Want{Identity: typetest.Is(true)}, wantMsg: "identity: want true, got false"},
		{
			name: "auto_increment", want: typetest.Want{AutoIncrement: typetest.Is(true)},
			wantMsg: "auto_increment: want true, got false",
		},
		{name: "generated", want: typetest.Want{Generated: typetest.Is(true)}, wantMsg: "generated: want true, got false"},
		{
			name: "generated_false_positive", mutate: func(c *metadata.Column) { c.Generated = true },
			wantMsg: "generated: want false, got true",
		},
		{
			name: "generated_expr", want: typetest.Want{GeneratedExpr: typetest.Is("(row_id * 2)")},
			wantMsg: `generated_expr: want "(row_id * 2)", got ""`,
		},
		{name: "collation_unset", mutate: func(c *metadata.Column) { c.Collation = "C" }},
		{
			name: "collation_set", want: typetest.Want{Collation: typetest.Is("C")},
			wantMsg: `collation: want "C", got ""`,
		},
		{
			name: "collation_match", want: typetest.Want{Collation: typetest.Is("C")},
			mutate: func(c *metadata.Column) { c.Collation = "C" },
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cols := mustResolve(t, intCase("int").WithWant(tc.want))
			got := base()
			if tc.mutate != nil {
				tc.mutate(got)
			}
			msgs := typetest.DiffMeta("TableMetadata", "v9.1.0", got, cols[0])
			if tc.wantMsg == "" {
				require.Empty(t, msgs)
				return
			}
			require.Len(t, msgs, 1)
			require.Contains(t, msgs[0], tc.wantMsg)
		})
	}
}

func TestDiffMeta_KindByName(t *testing.T) {
	want := mustResolve(t, intCase("int"))[0]
	got := &metadata.Column{Name: "col_int", BaseType: "int", ColumnType: "int", Kind: kind.Decimal}
	msgs := typetest.DiffMeta("TableMetadata", "v9.1.0", got, want)
	require.Len(t, msgs, 1)
	require.Contains(t, msgs[0], "want int, got decimal")
}

func TestMatchQueryErr(t *testing.T) {
	c := intCase("x")
	c.PerVariant = typetest.PerVariant{Nullable: typetest.Want{QueryErr: typetest.Is("sql.Null[uint64]")}}
	col := mustResolve(t, c)[1]
	require.Equal(t, "col_x_n", col.Name)

	query := typetest.SelectColumn("t1", col)

	require.NoError(t, typetest.MatchQueryErr(
		errors.New("column 1 col_x_n: unknown type db(*sql.Null[uint64])"), col, query,
	))

	require.NoError(t, typetest.MatchQueryErr(
		errors.New("column 1 COL_X_N: unknown type db(*sql.Null[uint64])"), col, query,
	), "the column name matches regardless of case: Oracle reports names in upper case")

	require.Error(t, typetest.MatchQueryErr(nil, col, query), "no error at all")
	require.Error(t, typetest.MatchQueryErr(
		errors.New("column 1 col_y_n: unknown type db(*sql.Null[uint64])"), col, query,
	), "another column's error")
	require.Error(t, typetest.MatchQueryErr(errors.New("connection refused"), col, query), "unrelated error")

	// libsq.QuerySQL wraps an error from sending the query with the query
	// text, which contains the column name. That mention must not count.
	// The wrapped error carries the expected text, so only the column-name
	// rule can reject it.
	wrapped := errors.New("SQL query against @sakila_my failed: " + query + ": unknown type db(*sql.Null[uint64])")
	require.Error(t, typetest.MatchQueryErr(wrapped, col, query), "query-send error naming the column only via the query")
}

func TestMatchQueryErr_Unnamed(t *testing.T) {
	c := intCase("x")
	c.PerVariant = typetest.PerVariant{
		Nullable: typetest.Want{QueryErr: typetest.UnnamedQueryErr("invalid size for GetInt64")},
	}
	col := mustResolve(t, c)[1]
	require.Equal(t, "col_x_n", col.Name)

	query := typetest.SelectColumn("t1", col)

	require.NoError(t, typetest.MatchQueryErr(errors.New("invalid size for GetInt64: 12"), col, query),
		"the text matches without the column name")
	require.NoError(t, typetest.MatchQueryErr(
		errors.New("SQL query against @sakila_or failed: "+query+": invalid size for GetInt64: 14"), col, query,
	), "the column name appearing only via the query text doesn't matter")
	require.Error(t, typetest.MatchQueryErr(nil, col, query), "no error at all")
	require.Error(t, typetest.MatchQueryErr(
		errors.New("unsupported Scan, storing driver.Value type []float32"), col, query,
	), "a different error")
}

func TestResolve_UnnamedQueryErrEmpty(t *testing.T) {
	c := intCase("x")
	c.Want.QueryErr = typetest.UnnamedQueryErr("")
	_, err := typetest.Resolve([]typetest.Case{c}, "v1.0.0")
	require.Error(t, err)
	require.Contains(t, err.Error(), "QueryErr is set but empty")
}

func TestResolve_OverrideRestoresColumnNameCheck(t *testing.T) {
	c := intCase("x").
		WithWant(typetest.Want{QueryErr: typetest.UnnamedQueryErr("invalid size")}).
		WithVersionOverrides(typetest.Override{
			Before: "v2.0.0",
			Want:   typetest.Want{QueryErr: typetest.Is("invalid size")},
		})

	newerCols, err := typetest.Resolve([]typetest.Case{c}, "v2.0.0")
	require.NoError(t, err)
	olderCols, err := typetest.Resolve([]typetest.Case{c}, "v1.0.0")
	require.NoError(t, err)
	newer, older := newerCols[0], olderCols[0]
	unnamedErr := errors.New("invalid size for GetInt64: 12")

	require.NoError(t, typetest.MatchQueryErr(unnamedErr, newer, typetest.SelectColumn("t1", newer)))
	require.Error(t, typetest.MatchQueryErr(unnamedErr, older, typetest.SelectColumn("t1", older)),
		"an override set with Is requires the column name again")
}

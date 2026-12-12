package typetest

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// roundTripCases returns cases whose resolved columns cover every variant:
// "int" (NotNull, Nullable and Defaulted), "expr" (an expression default),
// "gen" (Generated) and "ident" (Identity, with a default of its own).
func roundTripCases() []Case {
	return []Case{
		NewCase("int", "INT", int64(0), int64(7), "int", "int", kind.Int).WithWantDefault("7"),
		NewExprCase("expr", "INT", "(1 + 6)", int64(7), "int", "int", kind.Int).WithWantDefault("(1 + 6)"),
		NewGeneratedCase("gen", "INT", "AS (row_id * 2)", [3]any{int64(2), int64(4), int64(6)}, "int", "int",
			kind.Int).WithWant(Want{GeneratedExpr: Is("(row_id * 2)")}),
		NewIdentityCase("ident", "INT DEFAULT nextval('{table}_seq')", "int", "int", kind.Int).
			WithWant(Want{Default: Is("nextval('" + TableToken + "_seq')")}),
	}
}

// metaTable returns a table named tbl whose columns report the given
// default_value, by column name, in order.
func metaTable(tbl string, defaults ...[2]string) *metadata.Table {
	t := &metadata.Table{Name: tbl}
	for _, d := range defaults {
		t.Columns = append(t.Columns, &metadata.Column{Name: d[0], DefaultValue: d[1]})
	}
	return t
}

func TestRoundTripColumns(t *testing.T) {
	cols, err := Resolve(roundTripCases(), "v9.1.0")
	require.NoError(t, err)
	id := func(s string) string { return s }

	// Only the Defaulted columns are redeclared, with the default_value they
	// report, which needn't be the expected one: the round trip is of what
	// the driver reports. The Identity column isn't, although it reports a
	// default. The other columns are declared as before, so a default can
	// refer to them.
	tbl := metaTable("t1",
		[2]string{"row_id", ""},
		[2]string{"col_int", ""},
		[2]string{"col_int_n", ""},
		[2]string{"col_int_d", "((7))"},
		[2]string{"col_expr_d", "((1)+(6))"},
		[2]string{"col_gen_g", ""},
		[2]string{"col_ident_i", "nextval('t1_seq')"},
	)
	mainCols, _ := splitTables(cols)
	rtCols, checks, msgs := roundTripColumns("v9.1.0", tbl, mainCols, id)
	require.Empty(t, msgs)
	require.Len(t, checks, 2)
	require.Equal(t, "col_int_d", checks[0].Name)
	require.Equal(t, "((7))", checks[0].DefaultExpr)
	require.Equal(t, "col_expr_d", checks[1].Name)
	require.Equal(t, "((1)+(6))", checks[1].DefaultExpr)
	require.Len(t, rtCols, len(mainCols))
	for i, col := range rtCols {
		require.Equal(t, mainCols[i].Name, col.Name)
	}
	require.Equal(t, "AS (row_id * 2)", rtCols[4].GenClause)

	// The resolved columns are unchanged.
	for _, col := range mainCols {
		if col.Name == "col_int_d" {
			require.Empty(t, col.DefaultExpr)
		}
	}

	// A Defaulted column that reports no default, or that's missing, is
	// reported and left out. Names are looked up folded.
	require.NoError(t, ResolveDefaultExprs(Config{}, mainCols))
	tbl = metaTable("T1", [2]string{"COL_INT_D", ""})
	rtCols, checks, msgs = roundTripColumns("v9.1.0", tbl, mainCols, strings.ToUpper)
	require.Empty(t, checks)
	require.Len(t, rtCols, len(mainCols))
	require.Equal(t, "7", rtCols[2].DefaultExpr, "keeps its declared default")
	require.Equal(t, "(1 + 6)", rtCols[3].DefaultExpr, "keeps its declared default")
	require.Len(t, msgs, 2)
	require.Contains(t, msgs[0], "column col_int_d (INT) on server v9.1.0")
	require.Contains(t, msgs[0], "reports no default_value")
	require.Contains(t, msgs[1], "column col_expr_d (INT) on server v9.1.0")
	require.Contains(t, msgs[1], "not found in table T1")
}

func TestDiffDefaultRoundTrip(t *testing.T) {
	cols, err := Resolve(roundTripCases(), "v9.1.0")
	require.NoError(t, err)
	id := func(s string) string { return s }
	_, checks, msgs := roundTripColumns("v9.1.0", metaTable("t1",
		[2]string{"col_int_d", "((7))"},
		[2]string{"col_expr_d", "((1)+(6))"},
	), cols, id)
	require.Empty(t, msgs)

	// The same default_value read back passes.
	got := metaTable("rt", [2]string{"row_id", ""}, [2]string{"col_int_d", "((7))"},
		[2]string{"col_expr_d", "((1)+(6))"})
	require.Empty(t, diffDefaultRoundTrip("TableMetadata", "v9.1.0", got, checks, DefaultColumnDecl, id))

	// A different one names the path, the column, its declaration, and both
	// default_values. A missing column is reported too.
	got = metaTable("rt", [2]string{"col_int_d", "(((7)))"})
	msgs = diffDefaultRoundTrip("SourceMetadata", "v9.1.0", got, checks, DefaultColumnDecl, id)
	require.Equal(t, []string{
		`SourceMetadata: column col_int_d (INT) on server v9.1.0: default_value doesn't round-trip: ` +
			`declared col_int_d INT DEFAULT ((7)) NOT NULL: reported "((7))", round-tripped "(((7)))"`,
		`SourceMetadata: column col_expr_d (INT) on server v9.1.0: default round trip: column not found ` +
			`in table rt`,
	}, msgs)

	// A default dropped on the way back is a mismatch too.
	got = metaTable("rt", [2]string{"col_int_d", ""}, [2]string{"col_expr_d", "((1)+(6))"})
	msgs = diffDefaultRoundTrip("TableMetadata", "v9.1.0", got, checks, DefaultColumnDecl, id)
	require.Len(t, msgs, 1)
	require.Contains(t, msgs[0], `reported "((7))", round-tripped ""`)
}

func TestRoundTripColumns_VersionGated(t *testing.T) {
	// A case gated by MinVer, or whose override leaves out Defaulted, has no
	// Defaulted column on an older server, so nothing is redeclared for it.
	cases := []Case{
		NewCase("new", "INT", int64(0), int64(7), "int", "int", kind.Int).WithWantDefault("7").
			WithMinVer("v9.0.0"),
		NewCase("old", "INT", int64(0), int64(7), "int", "int", kind.Int).WithWantDefault("7").
			WithVersionOverrides(Override{Before: "v9.0.0", Variants: []Variant{NotNull, Nullable}}),
	}
	tbl := metaTable("t1", [2]string{"col_new_d", "7"}, [2]string{"col_old_d", "7"})
	id := func(s string) string { return s }

	cols, err := Resolve(cases, "v8.0.0")
	require.NoError(t, err)
	_, checks, msgs := roundTripColumns("v8.0.0", tbl, cols, id)
	require.Empty(t, msgs)
	require.Empty(t, checks)

	cols, err = Resolve(cases, "v9.0.0")
	require.NoError(t, err)
	_, checks, msgs = roundTripColumns("v9.0.0", tbl, cols, id)
	require.Empty(t, msgs)
	require.Len(t, checks, 2)
}

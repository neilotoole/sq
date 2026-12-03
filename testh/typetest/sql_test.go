package typetest_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/testh/typetest"
)

// qmarkPlaceholders mimics a "?" dialect, e.g. MySQL. Only numRows=1 is
// needed here.
func qmarkPlaceholders(numCols, _ int) string {
	return "(" + strings.TrimSuffix(strings.Repeat("?, ", numCols), ", ") + ")"
}

// dollarPlaceholders mimics a "$n" dialect, e.g. Postgres.
func dollarPlaceholders(numCols, _ int) string {
	toks := make([]string, numCols)
	for i := range toks {
		toks[i] = fmt.Sprintf("$%d", i+1)
	}
	return "(" + strings.Join(toks, ", ") + ")"
}

func mustResolve(t *testing.T, cases ...typetest.Case) []typetest.Column {
	t.Helper()
	cols, err := typetest.Resolve(cases, "v9.1.0")
	require.NoError(t, err)
	return cols
}

// geomCase is a case whose inputs are SQL expressions.
func geomCase() typetest.Case {
	const expr = typetest.SQL("ST_GeomFromText('POINT(1 1)')")
	return typetest.Case{
		Name:     "g",
		Decl:     "GEOMETRY",
		Variants: []typetest.Variant{typetest.NotNull, typetest.Nullable},
		Zero:     expr,
		Val:      expr,
		Want: typetest.Want{
			BaseType:   typetest.Is("geometry"),
			ColumnType: typetest.Is("geometry"),
			Kind:       typetest.Is(kind.Bytes),
			Zero:       typetest.Is[any]("g0"),
			Val:        typetest.Is[any]("g1"),
		},
	}
}

func TestDefaultColumnDecl(t *testing.T) {
	require.Equal(t, "TIMESTAMP NOT NULL", typetest.DefaultColumnDecl("TIMESTAMP", typetest.NotNull, ""))
	require.Equal(t, "TIMESTAMP NULL", typetest.DefaultColumnDecl("TIMESTAMP", typetest.Nullable, ""))
}

func TestCreateTable(t *testing.T) {
	cols := mustResolve(t, intCase("int"))
	got := typetest.CreateTable("t1", "INT NOT NULL PRIMARY KEY", cols, typetest.DefaultColumnDecl, "")
	require.Equal(t,
		"CREATE TABLE t1 (row_id INT NOT NULL PRIMARY KEY, col_int INT NOT NULL, col_int_n INT NULL)",
		got)
}

func TestCreateTable_Suffix(t *testing.T) {
	cols := mustResolve(t, intCase("int"))
	got := typetest.CreateTable("t1", "Int32", cols, typetest.DefaultColumnDecl, "ENGINE = MergeTree() ORDER BY row_id")
	require.Equal(t,
		"CREATE TABLE t1 (row_id Int32, col_int INT NOT NULL, col_int_n INT NULL) ENGINE = MergeTree() ORDER BY row_id",
		got)
}

func TestInsert_QmarkPlaceholders(t *testing.T) {
	cols := mustResolve(t, intCase("int"), geomCase())

	query, args := typetest.Insert("t1", cols, 1, qmarkPlaceholders)
	require.Equal(t,
		"INSERT INTO t1 (row_id, col_int, col_int_n, col_g, col_g_n) VALUES "+
			"(?, ?, ?, ST_GeomFromText('POINT(1 1)'), ST_GeomFromText('POINT(1 1)'))",
		query)
	require.Equal(t, []any{2, int64(7), int64(7)}, args)
}

func TestInsert_DollarPlaceholders(t *testing.T) {
	cols := mustResolve(t, intCase("int"), geomCase())

	query, args := typetest.Insert("t1", cols, 1, dollarPlaceholders)
	require.Equal(t,
		"INSERT INTO t1 (row_id, col_int, col_int_n, col_g, col_g_n) VALUES "+
			"($1, $2, $3, ST_GeomFromText('POINT(1 1)'), ST_GeomFromText('POINT(1 1)'))",
		query)
	require.Equal(t, []any{2, int64(7), int64(7)}, args)

	// Row 3: the nullable columns get NULL, bound as a nil arg, including the
	// column whose other inputs are SQL expressions.
	query, args = typetest.Insert("t1", cols, 2, dollarPlaceholders)
	require.Equal(t,
		"INSERT INTO t1 (row_id, col_int, col_int_n, col_g, col_g_n) VALUES "+
			"($1, $2, $3, ST_GeomFromText('POINT(1 1)'), $4)",
		query)
	require.Equal(t, []any{3, int64(7), nil, nil}, args)
}

func TestSelectColumn(t *testing.T) {
	cols := mustResolve(t, intCase("int"))
	require.Equal(t, "SELECT row_id, col_int_n FROM t1 ORDER BY row_id", typetest.SelectColumn("t1", cols[1]))
}

func TestSelectAll(t *testing.T) {
	cols := mustResolve(t, intCase("int"), intCase("x"))
	require.Equal(t, "SELECT * FROM t1 ORDER BY row_id", typetest.SelectAll("t1", cols))

	c := intCase("int")
	c.PerVariant = typetest.PerVariant{Nullable: typetest.Want{QueryErr: typetest.Is("boom")}}
	cols = mustResolve(t, c, intCase("x"))
	require.Equal(t, "SELECT row_id, col_int, col_x, col_x_n FROM t1 ORDER BY row_id",
		typetest.SelectAll("t1", cols))
}

func TestSelectAll_Generated(t *testing.T) {
	gen := typetest.NewGeneratedCase("gen", "INT", "AS (row_id * 2)", [3]any{int64(2), int64(4), int64(6)},
		"int", "int", kind.Int).WithWant(typetest.Want{GeneratedExpr: typetest.Is("(row_id * 2)")})
	cols := mustResolve(t, intCase("a").WithVariants(typetest.NotNull), gen)
	require.Equal(t, "SELECT row_id, col_a, col_gen_g FROM t1 ORDER BY row_id", typetest.SelectAll("t1", cols))
}

func TestDefaultColumnDecl_Generated(t *testing.T) {
	require.Equal(t, "INTEGER AS (row_id * 2)",
		typetest.DefaultColumnDecl("INTEGER", typetest.Generated, "AS (row_id * 2)"))
	require.Equal(t, "AS (row_id * 2)", typetest.DefaultColumnDecl("", typetest.Generated, "AS (row_id * 2)"))
}

func TestDefaultColumnDecl_Identity(t *testing.T) {
	require.Equal(t, "INT IDENTITY(1,1) NOT NULL", typetest.DefaultColumnDecl("INT IDENTITY(1,1)", typetest.Identity, ""))
}

func TestSelectAllNames(t *testing.T) {
	c := intCase("int")
	c.PerVariant = typetest.PerVariant{Nullable: typetest.Want{QueryErr: typetest.Is("boom")}}
	cols := mustResolve(t, c, intCase("x"))
	require.Equal(t, []string{"row_id", "col_int", "col_x", "col_x_n"}, typetest.SelectAllNames(cols))
}

func TestDefaultColumnDecl_Defaulted(t *testing.T) {
	require.Equal(t, "INT DEFAULT 7 NOT NULL", typetest.DefaultColumnDecl("INT", typetest.Defaulted, "7"))
	require.Equal(t, "INT NOT NULL", typetest.DefaultColumnDecl("INT", typetest.NotNull, ""))
	require.Equal(t, "INT NULL", typetest.DefaultColumnDecl("INT", typetest.Nullable, ""))
}

func TestInsert_OmitsDefaulted(t *testing.T) {
	cols := mustResolve(t,
		intCase("a").WithVariants(typetest.NotNull, typetest.Defaulted, typetest.Nullable).WithWantDefault("7"),
		intCase("b"))
	query, args := typetest.Insert("t1", cols, 1, qmarkPlaceholders)
	require.Equal(t, "INSERT INTO t1 (row_id, col_a, col_a_n, col_b, col_b_n) VALUES (?, ?, ?, ?, ?)", query)
	require.Equal(t, []any{2, int64(7), int64(7), int64(7), int64(7)}, args)
}

func TestCreateTable_Defaulted(t *testing.T) {
	cols := mustResolve(t, intCase("a").WithVariants(typetest.Defaulted).WithWantDefault("7"))
	cols[0].DefaultExpr = "7"
	require.Equal(t, "CREATE TABLE t1 (row_id INT, col_a_d INT DEFAULT 7 NOT NULL)",
		typetest.CreateTable("t1", "INT", cols, typetest.DefaultColumnDecl, ""))
}

func TestCreateTable_ResolveDefaultExprs(t *testing.T) {
	// A caller outside Run builds the statement as Run does: Resolve, then
	// ResolveDefaultExprs, then CreateTable.
	cfg := typetest.Config{Cases: []typetest.Case{
		intCase("a").WithVariants(typetest.NotNull, typetest.Defaulted).WithWantDefault("7"),
	}}
	cols, err := typetest.Resolve(cfg.Cases, "v9.1.0")
	require.NoError(t, err)
	require.NoError(t, typetest.ResolveDefaultExprs(cfg, cols))
	require.Equal(t, "CREATE TABLE t1 (row_id INT, col_a INT NOT NULL, col_a_d INT DEFAULT 7 NOT NULL)",
		typetest.CreateTable("t1", "INT", cols, typetest.DefaultColumnDecl, ""))
}

func TestDefaultColumnDecl_NoType(t *testing.T) {
	// SQLite accepts a column declared with no type: the declaration then has
	// no leading space, so the column name is followed by one space, not two.
	require.Equal(t, "NOT NULL", typetest.DefaultColumnDecl("", typetest.NotNull, ""))
	require.Equal(t, "NULL", typetest.DefaultColumnDecl("", typetest.Nullable, ""))
	require.Equal(t, "DEFAULT 'seven' NOT NULL", typetest.DefaultColumnDecl("", typetest.Defaulted, "'seven'"))
}

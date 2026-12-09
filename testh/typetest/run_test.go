package typetest_test

import (
	"math"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/typetest"
)

// duckCases is a small case table that exercises the harness end to end
// against DuckDB, including a SQL-expression input. It is not DuckDB's
// column-type test; that belongs in the duckdb package.
var duckCases = []typetest.Case{
	{
		Name: "integer",
		Decl: "INTEGER",
		Zero: int64(0),
		Val:  int64(math.MaxInt32),
		Want: typetest.Want{
			BaseType:   typetest.Is("INTEGER"),
			ColumnType: typetest.Is("INTEGER"),
			Kind:       typetest.Is(kind.Int),
		},
		PerVariant: typetest.PerVariant{Defaulted: typetest.Want{Default: typetest.Is("2147483647")}},
	},
	{
		Name: "varchar",
		Decl: "VARCHAR",
		Zero: "",
		Val:  "alfa",
		Want: typetest.Want{
			BaseType:   typetest.Is("VARCHAR"),
			ColumnType: typetest.Is("VARCHAR"),
			Kind:       typetest.Is(kind.Text),
		},
		PerVariant: typetest.PerVariant{Defaulted: typetest.Want{Default: typetest.Is("'alfa'")}},
	},
	{
		Name: "decimal_5_2",
		Decl: "DECIMAL(5,2)",
		Zero: decimal.RequireFromString("0"),
		Val:  decimal.RequireFromString("999.99"),
		Want: typetest.Want{
			BaseType:   typetest.Is("DECIMAL(5,2)"),
			ColumnType: typetest.Is("DECIMAL(5,2)"),
			Kind:       typetest.Is(kind.Decimal),
		},
		PerVariant: typetest.PerVariant{Defaulted: typetest.Want{Default: typetest.Is("999.99")}},
	},
	{
		Name: "sql_input",
		Decl: "VARCHAR",
		Zero: typetest.SQL("'x' || 'y'"),
		Val:  "alfa",
		Want: typetest.Want{
			BaseType:   typetest.Is("VARCHAR"),
			ColumnType: typetest.Is("VARCHAR"),
			Kind:       typetest.Is(kind.Text),
			Zero:       typetest.Is[any]("xy"),
		},
		PerVariant: typetest.PerVariant{Defaulted: typetest.Want{Default: typetest.Is("'alfa'")}},
	},
	// Expression defaults: one that gives a new value each row, and one that
	// always gives the same value.
	typetest.NewExprCase("expr_now", "TIMESTAMPTZ", "now()", typetest.NotNullOf[time.Time](),
		"TIMESTAMP WITH TIME ZONE", "TIMESTAMP WITH TIME ZONE", kind.Datetime).
		WithWantDefault("now()"),
	typetest.NewExprCase("expr_seven", "INTEGER", "(1 + 6)", int64(7), "INTEGER", "INTEGER", kind.Int).
		WithWantDefault("(1 + 6)"),
	// Generated columns, computed from row_id.
	typetest.NewGeneratedCase("gen_int", "INTEGER", "GENERATED ALWAYS AS (row_id * 2) VIRTUAL",
		[3]any{int64(2), int64(4), int64(6)}, "INTEGER", "INTEGER", kind.Int).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is("CAST((row_id * 2) AS INTEGER)")}),
	typetest.NewGeneratedCase("gen_text", "VARCHAR", "GENERATED ALWAYS AS ('g' || row_id) VIRTUAL",
		[3]any{"g1", "g2", "g3"}, "VARCHAR", "VARCHAR", kind.Text).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is("CAST(('g' || row_id) AS VARCHAR)")}),
	// A sequence default, in a table of its own.
	seqIntCase(),
}

// seqIntCase returns an Identity case numbered by a sequence created beside
// its table.
func seqIntCase() typetest.Case {
	c := typetest.NewIdentityCase("seq_int", "INTEGER DEFAULT nextval('{table}_seq')", "INTEGER", "INTEGER",
		kind.Int).
		WithWant(typetest.Want{Default: typetest.Is("nextval('" + typetest.TableToken + "_seq')")})
	c.Setup = []string{"CREATE SEQUENCE {table}_seq"}
	c.Teardown = []string{"DROP SEQUENCE {table}_seq"}
	return c
}

// TestRun_DuckDB runs the harness end to end against an embedded source, so
// that it's proven without an external database. Its rebuild rule returns
// base_type, which is DuckDB's whole column_type today (DECIMAL(5,2)), so
// that the rebuild check runs end to end too. That Run reports the check's
// failures is tested by Test_diffColumn.
func TestRun_DuckDB(t *testing.T) {
	t.Parallel()

	typetest.Run(t, typetest.Config{
		Handle:    sakila.Duck,
		RowIDDecl: "INTEGER NOT NULL PRIMARY KEY",
		Cases:     duckCases,
		Rebuild:   func(f typetest.TypeFields) string { return f.BaseType },
	})
}

// TestRun_DuckDB_Dump runs the harness in dump mode, so that dumpActual runs
// under test. It can't be parallel: t.Setenv forbids it.
func TestRun_DuckDB_Dump(t *testing.T) {
	t.Setenv(typetest.EnvDump, "1")

	typetest.Run(t, typetest.Config{
		Handle:    sakila.Duck,
		RowIDDecl: "INTEGER NOT NULL PRIMARY KEY",
		Cases:     duckCases,
	})
}

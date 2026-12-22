package typetest_test

import (
	"flag"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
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
			BaseType:   typetest.Is("DECIMAL"),
			ColumnType: typetest.Is("DECIMAL(5,2)"),
			TypeParams: typetest.Is(sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2))}),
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
	{
		// Exempt from the rebuild rule, as D7 exempts enums. TestRun_DuckDB's
		// rule fails on an enum, so the case fails if Run passes it on.
		Name: "enum",
		Decl: "ENUM('x', 'y')",
		Zero: "x",
		Val:  "y",
		Want: typetest.Want{
			BaseType:      typetest.Is("ENUM"),
			ColumnType:    typetest.Is("ENUM('x', 'y')"),
			Kind:          typetest.Is(kind.Text),
			RebuildExempt: typetest.Is("enum labels have no type_params field (#1833)"),
		},
		PerVariant: typetest.PerVariant{Defaulted: typetest.Want{Default: typetest.Is("'y'")}},
	},
	// Expression defaults: one that gives a new value each row, and one that
	// always gives the same value.
	typetest.NewExprCase("expr_now", "TIMESTAMPTZ", "now()", typetest.NotNullOf[time.Time](),
		"TIMESTAMP", "TIMESTAMP WITH TIME ZONE", kind.Datetime).
		WithWantTypeParams(sqlz.TypeParams{TimeZone: sqlz.TimeZone{Clause: sqlz.WithTimeZone}}).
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
// that it's proven without an external database. Its rebuild rule counts
// its calls. Run must pass the rule on and rebuild every column on both
// inspect paths except the exempt enum, on which the rule fails.
// Test_diffColumns tests that a failing rule is reported. It also sets
// DefaultRoundTrip, so the default round trip runs on DuckDB's defaults, and
// counts the Defaulted columns its ColumnDecl declares, so that a round trip
// that never runs fails. roundtrip_internal_test.go tests that a failing one
// is reported.
func TestRun_DuckDB(t *testing.T) {
	t.Parallel()

	// The rule is called once per column on each inspect path, except for
	// an exempt column. duckCases has no version-gated cases, so the version
	// doesn't change the columns.
	cols, err := typetest.Resolve(duckCases, "v99.0.0")
	require.NoError(t, err)
	var wantRebuilds, wantDefaultedDecls int64
	for _, col := range cols {
		if col.RebuildExempt == "" {
			wantRebuilds += 2
		}
		// Each Defaulted column is declared three times: in the tested table,
		// in the ddl subtest's table, and in the round trip's table.
		if col.Variant == typetest.Defaulted {
			wantDefaultedDecls += 3
		}
	}
	var rebuilds, defaultedDecls atomic.Int64
	t.Cleanup(func() {
		// Cleanup runs after all of Run's subtests. A run that failed or
		// skipped, or one where some subtests may not run, rebuilds fewer
		// columns.
		if t.Failed() || t.Skipped() || subtestsMayNotRun() {
			return
		}
		if got := rebuilds.Load(); got != wantRebuilds {
			t.Errorf("rebuild rule calls: want %d, one per column not exempt on each of TableMetadata "+
				"and SourceMetadata, got %d", wantRebuilds, got)
		}
		if got := defaultedDecls.Load(); got != wantDefaultedDecls {
			t.Errorf("Defaulted column declarations: want %d, three per Defaulted column, the last in the "+
				"default round trip's table, got %d", wantDefaultedDecls, got)
		}
	})

	typetest.Run(t, typetest.Config{
		Handle:           sakila.Duck,
		RowIDDecl:        "INTEGER NOT NULL PRIMARY KEY",
		Cases:            duckCases,
		DefaultRoundTrip: true,
		ColumnDecl: func(decl string, v typetest.Variant, expr string) string {
			if v == typetest.Defaulted {
				defaultedDecls.Add(1)
			}
			return typetest.DefaultColumnDecl(decl, v, expr)
		},
		Rebuild: func(f typetest.TypeFields) string {
			rebuilds.Add(1)
			p := f.TypeParams
			switch {
			case f.BaseType == "ENUM":
				return "exempt enum passed to the rule"
			case p != nil && p.Precision != nil && p.Scale != nil:
				return fmt.Sprintf("%s(%d,%d)", f.BaseType, *p.Precision, *p.Scale)
			case p != nil && p.TimeZone.Clause == sqlz.WithTimeZone:
				return f.BaseType + " WITH TIME ZONE"
			default:
				return f.BaseType
			}
		},
	})
}

// subtestsMayNotRun reports whether some of a test's subtests may not run:
// if -run has a pattern for subtests, or -skip is set, either of which can
// select some subtests but not others, or if -failfast is set, under which
// a subtest doesn't start once another test has failed. It errs toward true:
// it doesn't parse the patterns, so it also reports true for some that
// select every subtest.
func subtestsMayNotRun() bool {
	run, skip, failfast := flag.Lookup("test.run"), flag.Lookup("test.skip"), flag.Lookup("test.failfast")
	return (run != nil && strings.Contains(run.Value.String(), "/")) ||
		(skip != nil && skip.Value.String() != "") ||
		(failfast != nil && failfast.Value.String() == "true")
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

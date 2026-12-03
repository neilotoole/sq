package typetest_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/testh/typetest"
)

func TestNewCase(t *testing.T) {
	c := typetest.NewCase("int", "INT", int64(0), int64(7), "int", "int(11)", kind.Int)
	require.Equal(t, "int", c.Name)
	require.Equal(t, "INT", c.Decl)
	require.Equal(t, int64(0), c.Zero)
	require.Equal(t, int64(7), c.Val)
	require.Equal(t, typetest.Is("int"), c.Want.BaseType)
	require.Equal(t, typetest.Is("int(11)"), c.Want.ColumnType)
	require.Equal(t, typetest.Is(kind.Int), c.Want.Kind)

	_, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.Error(t, err, "the Defaulted column needs an expected default")

	cols := mustResolve(t, c.WithWantDefault("7"))
	require.Len(t, cols, 3)
}

func TestCase_WithWant(t *testing.T) {
	base := typetest.NewCase("year", "YEAR", int64(0), int64(7), "year", "year", kind.Int)
	c := base.WithWant(typetest.Want{Val: typetest.Is[any](int64(2007))})

	require.Equal(t, typetest.Is[any](int64(2007)), c.Want.Val)
	require.Equal(t, typetest.Is("year"), c.Want.BaseType, "fields not set in the arg are kept")
	require.False(t, base.Want.Val.Set, "the receiver is not modified")
}

func TestCase_WithPerVariant(t *testing.T) {
	c := intCase("x").
		WithPerVariant(typetest.PerVariant{NotNull: typetest.Want{Val: typetest.Is[any](int64(-1))}}).
		WithPerVariant(typetest.PerVariant{Nullable: typetest.Want{QueryErr: typetest.Is("boom")}}).
		WithPerVariant(typetest.PerVariant{NotNull: typetest.Want{Zero: typetest.Is[any](int64(1))}})

	require.Equal(t, typetest.Is[any](int64(-1)), c.PerVariant.NotNull.Val, "earlier calls are kept")
	require.Equal(t, typetest.Is[any](int64(1)), c.PerVariant.NotNull.Zero)
	require.Equal(t, typetest.Is("boom"), c.PerVariant.Nullable.QueryErr)
}

func TestCase_WithVersionOverrides(t *testing.T) {
	o1 := typetest.Override{Before: "v5.7.0", Want: typetest.Want{ColumnType: typetest.Is("a")}}
	o2 := typetest.Override{Before: "v8.0.0", Want: typetest.Want{ColumnType: typetest.Is("b")}}
	o3 := typetest.Override{Before: "v8.0.19", Want: typetest.Want{ColumnType: typetest.Is("c")}}

	// base's slice has spare capacity, so an append that didn't copy it first
	// would write a's and b's overrides into the same backing array.
	base := intCase("x")
	base.VersionOverrides = make([]typetest.Override, 1, 4)
	base.VersionOverrides[0] = o1

	a := base.WithVersionOverrides(o2)
	b := base.WithVersionOverrides(o3)

	require.Equal(t, []typetest.Override{o1}, base.VersionOverrides, "the receiver is not modified")
	require.Equal(t, []typetest.Override{o1, o2}, a.VersionOverrides, "appends, and b didn't overwrite a")
	require.Equal(t, []typetest.Override{o1, o3}, b.VersionOverrides, "appends")
}

func TestCase_WithVariants_CopiesArgs(t *testing.T) {
	vs := []typetest.Variant{typetest.NotNull, typetest.Nullable}
	c := intCase("x").WithVariants(vs...)
	vs[0] = typetest.Nullable
	require.Equal(t, []typetest.Variant{typetest.NotNull, typetest.Nullable}, c.Variants,
		"changing the caller's slice doesn't change the case")
}

func TestCase_WithVariants_NoArgs(t *testing.T) {
	c := intCase("x").WithVariants()
	_, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.Error(t, err, "no variants is an error, not a request for the default variants")
}

func TestCase_WithMisc(t *testing.T) {
	c := intCase("x").
		WithIssue("#1365").
		WithMinVer("v5.7.8").
		WithVariants(typetest.NotNull)

	require.Equal(t, "#1365", c.Issue)
	require.Equal(t, "v5.7.8", c.MinVer)
	require.Equal(t, []typetest.Variant{typetest.NotNull}, c.Variants)
}

func TestCase_WithWantZero_LeavesVal(t *testing.T) {
	c := intCase("x").WithWantZero(int64(1))
	require.Equal(t, typetest.Is[any](int64(1)), c.Want.Zero)
	require.False(t, c.Want.Val.Set, "WithWantZero sets only Zero")
}

func TestCase_WithWantZeroVal(t *testing.T) {
	c := intCase("x").WithWantZero(nil).WithWantVal(int64(2007))
	require.Equal(t, typetest.WantNull(), c.Want.Zero, "nil means an expected NULL")
	require.Equal(t, typetest.Is[any](int64(2007)), c.Want.Val)
	require.Equal(t, typetest.Is("int"), c.Want.BaseType)
}

func TestCase_WithWantLiteralVal(t *testing.T) {
	c := intCase("x").WithWantLiteralVal(int64(2007))
	require.Equal(t, typetest.Is[any](int64(2007)), c.Want.LiteralVal)
	require.False(t, c.Want.Val.Set, "the bound expectation is untouched")
}

func TestCase_BuildersKeepLiteralVal(t *testing.T) {
	// Builder calls merge into one layer field by field. Clearing a literal
	// expectation is only for a later layer in Resolve, so a builder that
	// sets Val doesn't drop a LiteralVal set by an earlier call.
	c := intCase("x").WithWantLiteralVal(int64(7)).WithWant(typetest.Want{Val: typetest.Is[any](int64(70))})
	require.Equal(t, typetest.Is[any](int64(7)), c.Want.LiteralVal)
	require.Equal(t, typetest.Is[any](int64(70)), c.Want.Val)

	c = intCase("x").
		WithPerVariant(typetest.PerVariant{Nullable: typetest.Want{LiteralZero: typetest.Is[any](int64(-1))}}).
		WithPerVariant(typetest.PerVariant{Nullable: typetest.Want{Zero: typetest.Is[any](int64(-2))}})
	require.Equal(t, typetest.Is[any](int64(-1)), c.PerVariant.Nullable.LiteralZero)
	require.Equal(t, typetest.Is[any](int64(-2)), c.PerVariant.Nullable.Zero)
}

func TestCase_WithWantDefault(t *testing.T) {
	c := intCase("x").WithWantDefault("((7))")
	require.Equal(t, typetest.Is("((7))"), c.PerVariant.Defaulted.Default)
	require.False(t, c.Want.Default.Set, "only the Defaulted variant")
}

func TestCase_WithWantCollation(t *testing.T) {
	c := intCase("x").WithWantCollation("utf8mb4_bin")
	require.Equal(t, typetest.Is("utf8mb4_bin"), c.Want.Collation)
}

func TestCase_WithDefaultExpr(t *testing.T) {
	require.Equal(t, "42", intCase("x").WithDefaultExpr("42").DefaultExpr)
}

func TestCase_WithPerVariantDefaulted(t *testing.T) {
	c := intCase("x").WithWantDefault("7").
		WithPerVariant(typetest.PerVariant{Defaulted: typetest.Want{BaseType: typetest.Is("text")}})
	require.Equal(t, typetest.Is("text"), c.PerVariant.Defaulted.BaseType)
	require.Equal(t, typetest.Is("7"), c.PerVariant.Defaulted.Default, "merged, not replaced")
}

func TestNewExprCase(t *testing.T) {
	m := typetest.NotNullOf[time.Time]()
	c := typetest.NewExprCase("expr_now", "TIMESTAMPTZ", "now()", m, "timestamptz",
		"timestamp with time zone", kind.Datetime)
	require.Equal(t, []typetest.Variant{typetest.Defaulted}, c.Variants)
	require.Equal(t, "now()", c.DefaultExpr)
	require.True(t, c.Want.Val.Set)
	require.Nil(t, c.Zero)
	require.Nil(t, c.Val)
	require.Equal(t, typetest.Is("timestamptz"), c.Want.BaseType)
	require.Equal(t, typetest.Is("timestamp with time zone"), c.Want.ColumnType)
	require.Equal(t, typetest.Is(kind.Datetime), c.Want.Kind)

	cols := mustResolve(t, c.WithWantDefault("now()"))
	require.Len(t, cols, 1)
	require.Equal(t, "col_expr_now_d", cols[0].Name)
	require.Equal(t, [3]any{m, m, m}, cols[0].Want)
	require.Equal(t, cols[0].Want, cols[0].LiteralWant)
}

func TestNewGeneratedCase(t *testing.T) {
	rows := [3]any{int64(2), int64(4), int64(6)}
	c := typetest.NewGeneratedCase("gen_int", "INTEGER", "GENERATED ALWAYS AS (row_id * 2) STORED", rows,
		"integer", "integer", kind.Int)
	require.Equal(t, []typetest.Variant{typetest.Generated}, c.Variants)
	require.Equal(t, "GENERATED ALWAYS AS (row_id * 2) STORED", c.GenClause)
	require.Equal(t, typetest.Is(rows), c.Want.Rows)
	require.False(t, c.Want.Generated.Set, "Generated falls back to true in Resolve")
	require.Nil(t, c.Zero)
	require.Nil(t, c.Val)
	require.Equal(t, typetest.Is("integer"), c.Want.BaseType)
	require.Equal(t, typetest.Is("integer"), c.Want.ColumnType)
	require.Equal(t, typetest.Is(kind.Int), c.Want.Kind)
}

func TestNewIdentityCase(t *testing.T) {
	c := typetest.NewIdentityCase("ident_int", "INT IDENTITY(1,1)", "int", "int", kind.Int)
	require.Equal(t, []typetest.Variant{typetest.Identity}, c.Variants)
	require.False(t, c.Want.Rows.Set, "Rows falls back to 1, 2, 3 in Resolve")
	require.Nil(t, c.Zero)
	require.Nil(t, c.Val)
	require.Equal(t, typetest.Is("int"), c.Want.BaseType)
	require.Equal(t, typetest.Is(kind.Int), c.Want.Kind)
}

func TestCase_WithSetupTeardown(t *testing.T) {
	base := typetest.NewIdentityCase("seq_int", "INTEGER DEFAULT nextval('{table}_seq')", "INTEGER", "INTEGER",
		kind.Int).WithSetup("CREATE SEQUENCE {table}_seq")
	c := base.WithSetup("SELECT 1").WithTeardown("DROP SEQUENCE {table}_seq")
	require.Equal(t, []string{"CREATE SEQUENCE {table}_seq", "SELECT 1"}, c.Setup)
	require.Equal(t, []string{"DROP SEQUENCE {table}_seq"}, c.Teardown)
	require.Equal(t, []string{"CREATE SEQUENCE {table}_seq"}, base.Setup, "the base case is unchanged")
}

// TestCase_WithPerVariant_EveryVariant sets an expectation in each field of
// PerVariant in turn, so that a variant WithPerVariant doesn't layer fails
// here, including one added later.
func TestCase_WithPerVariant_EveryVariant(t *testing.T) {
	pvType := reflect.TypeFor[typetest.PerVariant]()
	for i := range pvType.NumField() {
		field := pvType.Field(i)
		t.Run(field.Name, func(t *testing.T) {
			var pv typetest.PerVariant
			reflect.ValueOf(&pv).Elem().Field(i).Set(reflect.ValueOf(typetest.Want{GeneratedExpr: typetest.Is("x")}))
			c := intCase("x").WithPerVariant(pv)
			got := reflect.ValueOf(c.PerVariant).Field(i).Interface().(typetest.Want)
			require.Equal(t, typetest.Is("x"), got.GeneratedExpr, "PerVariant.%s", field.Name)
		})
	}
}

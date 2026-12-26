package typetest_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/testh/typetest"
)

// intWant returns the minimal valid expectations for an INT-like case.
func intWant() typetest.Want {
	return typetest.Want{
		BaseType:   typetest.Is("int"),
		ColumnType: typetest.Is("int"),
		Kind:       typetest.Is(kind.Int),
	}
}

// intCase returns an INT case with the NotNull and Nullable variants. Tests
// of other behavior use it, so it leaves out Defaulted, which needs an
// expected default; tests of Defaulted set Variants themselves.
func intCase(name string) typetest.Case {
	return typetest.Case{
		Name:     name,
		Decl:     "INT",
		Zero:     int64(0),
		Val:      int64(7),
		Want:     intWant(),
		Variants: []typetest.Variant{typetest.NotNull, typetest.Nullable},
	}
}

func TestResolve_Variants(t *testing.T) {
	cols, err := typetest.Resolve([]typetest.Case{intCase("int")}, "v9.1.0")
	require.NoError(t, err)
	require.Len(t, cols, 2)

	nn, n := cols[0], cols[1]
	require.Equal(t, "col_int", nn.Name)
	require.Equal(t, typetest.NotNull, nn.Variant)
	require.False(t, nn.Nullable)
	require.Equal(t, "col_int_n", n.Name)
	require.Equal(t, typetest.Nullable, n.Variant)
	require.True(t, n.Nullable)

	for _, c := range cols {
		require.Equal(t, "int", c.BaseType)
		require.Equal(t, "int", c.ColumnType)
		require.Equal(t, kind.Int, c.Kind)
		require.Equal(t, kind.Int, c.QueryKind)
		require.Equal(t, "", c.Default)
		require.False(t, c.QueryErr.Set)
		require.NotNil(t, c.Case)
		require.Equal(t, "INT", c.Case.Decl)
	}

	require.Equal(t, [3]any{int64(0), int64(7), int64(7)}, nn.In)
	require.Equal(t, nn.In, nn.Want)
	require.Equal(t, [3]any{int64(0), int64(7), nil}, n.In)
	require.Equal(t, n.In, n.Want)
}

func TestResolve_VariantsSubset(t *testing.T) {
	c := intCase("int")
	c.Variants = []typetest.Variant{typetest.Nullable}
	cols, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.NoError(t, err)
	require.Len(t, cols, 1)
	require.Equal(t, "col_int_n", cols[0].Name)
}

func TestResolve_MinVer(t *testing.T) {
	c := intCase("json")
	c.MinVer = "v5.7.8"

	testCases := []struct {
		ver  string
		want int
	}{
		{"v5.6.51", 0},
		{"v5.7.8", 2},
		{"v9.1.0", 2},
	}
	for _, tc := range testCases {
		t.Run(tc.ver, func(t *testing.T) {
			cols, err := typetest.Resolve([]typetest.Case{c}, tc.ver)
			require.NoError(t, err)
			require.Len(t, cols, tc.want)
		})
	}
}

func TestResolve_Layering(t *testing.T) {
	c := intCase("x")
	c.PerVariant = typetest.PerVariant{
		Nullable: typetest.Want{ColumnType: typetest.Is("int_v")},
	}
	c.VersionOverrides = []typetest.Override{{
		Before: "v8.0.19",
		Want:   typetest.Want{ColumnType: typetest.Is("int(11)")},
		PerVariant: typetest.PerVariant{
			Nullable: typetest.Want{Val: typetest.WantNull()},
		},
	}}

	cols, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.NoError(t, err)
	require.Equal(t, "int", cols[0].ColumnType)
	require.Equal(t, "int_v", cols[1].ColumnType)
	require.Equal(t, int64(7), cols[1].Want[1])

	cols, err = typetest.Resolve([]typetest.Case{c}, "v5.7.44")
	require.NoError(t, err)
	require.Equal(t, "int(11)", cols[0].ColumnType)
	require.Equal(t, "int(11)", cols[1].ColumnType,
		"the override's Want layers after Case.PerVariant")
	require.Equal(t, int64(7), cols[0].Want[1])
	require.Nil(t, cols[1].Want[1])
	require.Equal(t, int64(7), cols[1].In[1], "inputs never change")
}

func TestResolve_VersionOverridesFirstMatchWins(t *testing.T) {
	c := intCase("x")
	c.VersionOverrides = []typetest.Override{
		{Before: "v5.7.0", Want: typetest.Want{ColumnType: typetest.Is("from_v5.7.0")}},
		{Before: "v8.0.19", Want: typetest.Want{ColumnType: typetest.Is("from_v8.0.19")}},
	}

	testCases := []struct {
		ver  string
		want string
	}{
		{"v5.6.51", "from_v5.7.0"},
		{"v8.0.0", "from_v8.0.19"},
		{"v8.0.19", "int"},
	}
	for _, tc := range testCases {
		t.Run(tc.ver, func(t *testing.T) {
			cols, err := typetest.Resolve([]typetest.Case{c}, tc.ver)
			require.NoError(t, err)
			require.Equal(t, tc.want, cols[0].ColumnType)
		})
	}
}

func TestResolve_KindMismatch(t *testing.T) {
	c := intCase("x")
	c.Want.Kind = typetest.Is(kind.Text)
	c = c.WithKnownKindMismatch(kind.Unknown, "#1388")

	cols, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.NoError(t, err)
	for _, col := range cols {
		require.Equal(t, kind.Text, col.Kind)
		require.Equal(t, kind.Unknown, col.QueryKind)
	}

	// A mismatch set for one variant applies to that variant only, and one
	// in another repository's issue is accepted.
	c = intCase("x").WithPerVariant(typetest.PerVariant{
		Nullable: typetest.Want{KindMismatch: typetest.KnownKindMismatch(kind.Text, "duckdb/duckdb#123")},
	})
	cols = mustResolve(t, c)
	require.Equal(t, kind.Int, cols[0].QueryKind)
	require.Equal(t, kind.Text, cols[1].QueryKind)

	// A version override's mismatch applies on older servers only.
	c = intCase("x").WithVersionOverrides(typetest.Override{
		Before: "v8.0.0",
		Want:   typetest.Want{KindMismatch: typetest.KnownKindMismatch(kind.Decimal, "#1388")},
	})
	cols, err = typetest.Resolve([]typetest.Case{c}, "v7.0.0")
	require.NoError(t, err)
	require.Equal(t, kind.Decimal, cols[0].QueryKind)
	cols, err = typetest.Resolve([]typetest.Case{c}, "v8.0.0")
	require.NoError(t, err)
	require.Equal(t, kind.Int, cols[0].QueryKind)
}

func TestResolve_KindMismatchErrors(t *testing.T) {
	testCases := []struct {
		name    string
		c       typetest.Case
		wantErr string
	}{
		{
			name:    "no_issue",
			c:       intCase("x").WithKnownKindMismatch(kind.Text, ""),
			wantErr: "KindMismatch issue {} must be an issue reference",
		},
		{
			name:    "issue_in_prose",
			c:       intCase("x").WithKnownKindMismatch(kind.Text, "see #1388"),
			wantErr: "KindMismatch issue {see #1388} must be an issue reference",
		},
		{
			name:    "bare_number",
			c:       intCase("x").WithKnownKindMismatch(kind.Text, "1388"),
			wantErr: "must be an issue reference",
		},
		{
			name:    "no_mismatch",
			c:       intCase("x").WithKnownKindMismatch(kind.Int, "#1388"),
			wantErr: "KindMismatch query kind {int} is the inspect kind",
		},
		{
			// The inspect kind changed in a later layer, and the mismatch
			// recorded for the old one is now no mismatch.
			name: "stale_in_override",
			c: intCase("x").WithKnownKindMismatch(kind.Text, "#1388").WithVersionOverrides(typetest.Override{
				Before: "v99.0.0",
				Want:   typetest.Want{Kind: typetest.Is(kind.Text)},
			}),
			wantErr: "is the inspect kind",
		},
		{
			name: "per_variant",
			c: intCase("x").WithPerVariant(typetest.PerVariant{
				Nullable: typetest.Want{KindMismatch: typetest.Is(typetest.KindMismatch{QueryKind: kind.Text})},
			}),
			wantErr: "variant {nullable}: KindMismatch issue {} must be an issue reference",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := typetest.Resolve([]typetest.Case{tc.c}, "v9.1.0")
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestResolve_WantNull(t *testing.T) {
	c := intCase("x")
	c.Want.Zero = typetest.WantNull()

	cols, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.NoError(t, err)
	require.Equal(t, int64(0), cols[0].In[0])
	require.Nil(t, cols[0].Want[0])
}

func TestResolve_QueryErrPerVariant(t *testing.T) {
	c := intCase("x")
	c.PerVariant = typetest.PerVariant{
		Nullable: typetest.Want{QueryErr: typetest.Is("sql.Null[uint64]")},
	}

	cols, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.NoError(t, err)
	require.False(t, cols[0].QueryErr.Set)
	require.True(t, cols[1].QueryErr.Set)
	require.Equal(t, "sql.Null[uint64]", cols[1].QueryErr.Val)
}

func TestResolve_Errors(t *testing.T) {
	testCases := []struct {
		name  string
		cases func() []typetest.Case
	}{
		{"missing_base_type", func() []typetest.Case {
			c := intCase("bad")
			c.Want.BaseType = typetest.Opt[string]{}
			return []typetest.Case{c}
		}},
		{"missing_column_type", func() []typetest.Case {
			c := intCase("bad")
			c.Want.ColumnType = typetest.Opt[string]{}
			return []typetest.Case{c}
		}},
		{"missing_kind", func() []typetest.Case {
			c := intCase("bad")
			c.Want.Kind = typetest.Opt[kind.Kind]{}
			return []typetest.Case{c}
		}},
		{"sql_input_without_expectation", func() []typetest.Case {
			c := intCase("bad")
			c.Val = typetest.SQL("1 + 1")
			return []typetest.Case{c}
		}},
		{"sql_input_with_expectation_for_one_variant_only", func() []typetest.Case {
			c := intCase("bad")
			c.Zero = typetest.SQL("1 - 1")
			c.PerVariant = typetest.PerVariant{
				NotNull: typetest.Want{Zero: typetest.Is[any](int64(0))},
			}
			return []typetest.Case{c}
		}},
		{"column_name_collision", func() []typetest.Case {
			// "bad" yields col_bad_n for its nullable variant, as does
			// "bad_n" for its NOT NULL variant.
			return []typetest.Case{intCase("bad"), intCase("bad_n")}
		}},
		{"invalid_name", func() []typetest.Case {
			return []typetest.Case{intCase("bad-name")}
		}},
		{"version_overrides_not_ascending", func() []typetest.Case {
			c := intCase("bad")
			c.VersionOverrides = []typetest.Override{{Before: "v8.0.19"}, {Before: "v5.7.0"}}
			return []typetest.Case{c}
		}},
		{"version_overrides_duplicate_before", func() []typetest.Case {
			c := intCase("bad")
			c.VersionOverrides = []typetest.Override{{Before: "v5.7.0"}, {Before: "v5.7.0"}}
			return []typetest.Case{c}
		}},
		{"version_overrides_invalid_semver", func() []typetest.Case {
			c := intCase("bad")
			c.VersionOverrides = []typetest.Override{{Before: "8.0.19"}}
			return []typetest.Case{c}
		}},
		{"invalid_min_ver", func() []typetest.Case {
			c := intCase("bad")
			c.MinVer = "5.7"
			return []typetest.Case{c}
		}},
		{"empty_variants", func() []typetest.Case {
			c := intCase("bad")
			c.Variants = []typetest.Variant{}
			return []typetest.Case{c}
		}},
		{"empty_query_err", func() []typetest.Case {
			c := intCase("bad")
			c.Want.QueryErr = typetest.Is("")
			return []typetest.Case{c}
		}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cols, err := typetest.Resolve(tc.cases(), "v9.1.0")
			require.Error(t, err)
			require.Nil(t, cols)
			require.Contains(t, err.Error(), "bad")
		})
	}
}

func TestResolve_FlagsLayer(t *testing.T) {
	c := intCase("int").WithWant(typetest.Want{Generated: typetest.Is(true)}).
		WithVersionOverrides(typetest.Override{Before: "v8.0.0", Want: typetest.Want{Generated: typetest.Is(false)}}).
		WithPerVariant(typetest.PerVariant{Nullable: typetest.Want{Collation: typetest.Is("C")}})

	cols, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.NoError(t, err)
	require.True(t, cols[0].Generated)
	require.True(t, cols[1].Generated)
	require.False(t, cols[0].Collation.Set, "Collation only on the nullable column")
	require.Equal(t, typetest.Is("C"), cols[1].Collation)
	require.False(t, cols[0].Identity)
	require.False(t, cols[0].AutoIncrement)
	require.Empty(t, cols[0].GeneratedExpr)

	cols, err = typetest.Resolve([]typetest.Case{c}, "v7.0.0")
	require.NoError(t, err)
	require.False(t, cols[0].Generated, "the override applies on the old server")
}

func TestResolve_TypeFields(t *testing.T) {
	// Unset type fields resolve to none, and the rebuild to column_type.
	cols := mustResolve(t, intCase("int"))
	require.Empty(t, cols[0].TypeSchema)
	require.True(t, cols[0].TypeParams.IsZero())
	require.Nil(t, cols[0].UnderlyingType)
	require.Empty(t, cols[0].RebuildExempt)
	require.Equal(t, "int", cols[0].RebuiltColumnType)

	cols = mustResolve(t, intCase("int").WithWantRebuiltColumnType("integer"))
	require.Equal(t, "int", cols[0].ColumnType)
	require.Equal(t, "integer", cols[0].RebuiltColumnType)

	underlying := sqlz.TypeInfo{
		BaseType: "varchar", ColumnType: "varchar(11)",
		TypeParams: &sqlz.TypeParams{Length: new(int64(11))},
	}
	c := intCase("ssn").
		WithWantTypeSchema("dbo").
		WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(10)), Scale: new(int64(2))}).
		WithWantUnderlyingType(underlying).
		WithRebuildExempt("not in the vocabulary (#681)").
		WithVersionOverrides(typetest.Override{
			Before: "v8.0.0",
			Want:   typetest.Want{TypeParams: typetest.Is(sqlz.TypeParams{Precision: new(int64(10))})},
		})

	// The builders copy their arguments: changing them afterward changes
	// nothing.
	*underlying.TypeParams.Length = 12
	precision := int64(5)
	c2 := intCase("p").WithWantTypeParams(sqlz.TypeParams{Precision: &precision})
	precision = 6
	require.Equal(t, int64(5), *mustResolve(t, c2)[0].TypeParams.Precision)

	cols = mustResolve(t, c)
	require.Equal(t, "dbo", cols[0].TypeSchema)
	require.Equal(t, int64(10), *cols[0].TypeParams.Precision)
	require.Equal(t, int64(2), *cols[0].TypeParams.Scale)
	require.Equal(t, "varchar(11)", cols[0].UnderlyingType.ColumnType)
	require.Equal(t, "not in the vocabulary (#681)", cols[1].RebuildExempt)

	// A resolved column's TypeParams shares no memory with the case's.
	*cols[0].TypeParams.Precision = 99
	*cols[0].UnderlyingType.TypeParams.Length = 99
	cols = mustResolve(t, c)
	require.Equal(t, int64(10), *cols[0].TypeParams.Precision)
	require.Equal(t, int64(11), *cols[0].UnderlyingType.TypeParams.Length)

	// An override replaces TypeParams whole, not field by field.
	cols, err := typetest.Resolve([]typetest.Case{c}, "v7.0.0")
	require.NoError(t, err)
	require.Equal(t, int64(10), *cols[0].TypeParams.Precision)
	require.Nil(t, cols[0].TypeParams.Scale)
}

func TestResolve_RebuildExemptErrors(t *testing.T) {
	_, err := typetest.Resolve([]typetest.Case{intCase("int").WithRebuildExempt("")}, "v9.1.0")
	require.ErrorContains(t, err, "RebuildExempt is set but empty")

	// The reason must cite an issue, in any layer.
	_, err = typetest.Resolve([]typetest.Case{intCase("int").WithRebuildExempt("an interval")}, "v9.1.0")
	require.ErrorContains(t, err, "RebuildExempt {an interval} cites no issue")
	_, err = typetest.Resolve([]typetest.Case{intCase("int").WithRebuildExempt("an interval, 681")}, "v9.1.0")
	require.ErrorContains(t, err, "cites no issue")
	_, err = typetest.Resolve([]typetest.Case{intCase("int").WithRebuildExempt("interval (##681)")}, "v9.1.0")
	require.ErrorContains(t, err, "cites no issue")
	c := intCase("int").WithPerVariant(typetest.PerVariant{Nullable: typetest.Want{RebuildExempt: typetest.Is("x")}})
	_, err = typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.ErrorContains(t, err, "variant {nullable}: RebuildExempt {x} cites no issue")
	for _, reason := range []string{"#681", "interval fields (#681)", "see duckdb/duckdb#12 and #681."} {
		_, err = typetest.Resolve([]typetest.Case{intCase("int").WithRebuildExempt(reason)}, "v9.1.0")
		require.NoError(t, err, reason)
	}

	_, err = typetest.Resolve([]typetest.Case{intCase("int").WithWantRebuiltColumnType("")}, "v9.1.0")
	require.ErrorContains(t, err, "RebuiltColumnType is set but empty")

	c = intCase("int").WithRebuildExempt("free-form (#1365)").WithWantRebuiltColumnType("int")
	_, err = typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.ErrorContains(t, err, "RebuiltColumnType is set on a column exempt from the rebuild check")
}

func TestResolve_InvalidServerVer(t *testing.T) {
	for _, ver := range []string{" ", "8.0", "nope"} {
		t.Run(ver, func(t *testing.T) {
			_, err := typetest.Resolve([]typetest.Case{intCase("int")}, ver)
			require.Error(t, err)
		})
	}
}

// TestResolve_NoServerVer verifies that the server version can be empty, for
// an engine that has none, but only if no case depends on it.
func TestResolve_NoServerVer(t *testing.T) {
	cols, err := typetest.Resolve([]typetest.Case{intCase("a"), intCase("b")}, "")
	require.NoError(t, err)
	want, err := typetest.Resolve([]typetest.Case{intCase("a"), intCase("b")}, "v9.1.0")
	require.NoError(t, err)
	require.Equal(t, want, cols)

	minVer := intCase("min_ver")
	minVer.MinVer = "v8.0.0"
	for _, c := range []typetest.Case{
		minVer,
		intCase("override").WithVersionOverrides(typetest.Override{
			Before: "v8.0.0",
			Want:   typetest.Want{Kind: typetest.Is(kind.Text)},
		}),
	} {
		t.Run(c.Name, func(t *testing.T) {
			// Not the first case, so that it isn't only the first that's checked.
			cases := []typetest.Case{intCase("a"), c}
			_, err := typetest.Resolve(cases, "v9.1.0")
			require.NoError(t, err)
			_, err = typetest.Resolve(cases, "")
			require.ErrorContains(t, err, "case {"+c.Name+"}: depends on the server version, but the server has none")
		})
	}
}

func TestResolve_DuplicateVariant(t *testing.T) {
	c := intCase("dup")
	c.Variants = []typetest.Variant{typetest.NotNull, typetest.Nullable, typetest.NotNull}

	cols, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.Error(t, err)
	require.Nil(t, cols)
	require.Contains(t, err.Error(), "case {dup}")
	require.Contains(t, err.Error(), "variant {not_null} is listed twice")
}

func TestResolve_NullInput(t *testing.T) {
	c := intCase("x").WithNullInput([]byte(nil))

	cols, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.NoError(t, err)
	require.Equal(t, int64(7), cols[0].In[2], "the NOT NULL column's row 3 is still the Val input")
	require.Equal(t, []byte(nil), cols[1].In[2], "the nullable column's row 3 binds NullInput")
	require.IsType(t, []byte(nil), cols[1].In[2])
	require.Nil(t, cols[1].Want[2], "row 3 of the nullable column still expects NULL")
}

func TestResolve_OverridePerVariantLayersAfterOverrideWant(t *testing.T) {
	c := intCase("x").WithVersionOverrides(typetest.Override{
		Before:     "v8.0.0",
		Want:       typetest.Want{ColumnType: typetest.Is("from_override_want")},
		PerVariant: typetest.PerVariant{Nullable: typetest.Want{ColumnType: typetest.Is("from_override_per_variant")}},
	})

	cols, err := typetest.Resolve([]typetest.Case{c}, "v5.7.44")
	require.NoError(t, err)
	require.Equal(t, "from_override_want", cols[0].ColumnType)
	require.Equal(t, "from_override_per_variant", cols[1].ColumnType,
		"the override's PerVariant layers after its Want")
}

func TestResolve_NullableOverride(t *testing.T) {
	// A database can report a nullable column as not nullable: the
	// expectation records what it reports.
	c := intCase("x").WithPerVariant(typetest.PerVariant{
		Nullable: typetest.Want{Nullable: typetest.Is(false)},
	})

	cols, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.NoError(t, err)
	require.False(t, cols[0].Nullable)
	require.False(t, cols[1].Nullable, "the override replaces the variant's nullability")
	require.Nil(t, cols[1].In[2], "the nullable column still gets NULL in row 3")
}

func TestResolve_LiteralWant(t *testing.T) {
	// By default, a row loaded from the DDL file's literals is expected to
	// read back the same as the bound row.
	cols := mustResolve(t, intCase("x").WithWantVal(int64(70)))
	require.Equal(t, cols[0].Want, cols[0].LiteralWant)
	require.Equal(t, [3]any{int64(0), int64(70), nil}, cols[1].LiteralWant)

	// LiteralZero and LiteralVal record a value the bound insert and the
	// literal store differently, and layer like any other expectation.
	c := intCase("x").WithWantVal(int64(70)).WithWantLiteralVal(int64(7))
	c.PerVariant = typetest.PerVariant{Nullable: typetest.Want{LiteralZero: typetest.Is[any](int64(-1))}}
	cols = mustResolve(t, c)
	require.Equal(t, [3]any{int64(0), int64(70), int64(70)}, cols[0].Want, "the bound expectations are unchanged")
	require.Equal(t, [3]any{int64(0), int64(7), int64(7)}, cols[0].LiteralWant)
	require.Equal(t, [3]any{int64(-1), int64(7), nil}, cols[1].LiteralWant, "row 3 of a nullable column is NULL")
}

func TestResolve_LiteralWantFollowsLaterVal(t *testing.T) {
	// The base case: the bound insert mangles 7 to 70, and the literal stores
	// 7 intact.
	base := intCase("x").WithWantVal(int64(70)).WithWantLiteralVal(int64(7))

	// An override that sets Val alone says what both paths read back on that
	// server: there, the literal row expects its Val too.
	c := base.WithVersionOverrides(typetest.Override{
		Before: "v9.0.0",
		Want:   typetest.Want{Val: typetest.Is[any](int64(700))},
	})
	cols, err := typetest.Resolve([]typetest.Case{c}, "v8.0.0")
	require.NoError(t, err)
	require.Equal(t, int64(700), cols[0].Want[1])
	require.Equal(t, int64(700), cols[0].LiteralWant[1], "a later Val alone carries LiteralVal with it")

	// An override that sets both keeps them apart.
	c = base.WithVersionOverrides(typetest.Override{
		Before: "v9.0.0",
		Want:   typetest.Want{Val: typetest.Is[any](int64(700)), LiteralVal: typetest.Is[any](int64(77))},
	})
	cols, err = typetest.Resolve([]typetest.Case{c}, "v8.0.0")
	require.NoError(t, err)
	require.Equal(t, int64(700), cols[0].Want[1])
	require.Equal(t, int64(77), cols[0].LiteralWant[1])

	// A later layer that sets LiteralVal alone changes only the literal row.
	c = base
	c.PerVariant = typetest.PerVariant{NotNull: typetest.Want{LiteralVal: typetest.Is[any](int64(8))}}
	cols = mustResolve(t, c)
	require.Equal(t, int64(70), cols[0].Want[1])
	require.Equal(t, int64(8), cols[0].LiteralWant[1])

	// The same holds for Zero and LiteralZero.
	c = intCase("x").WithWantZero(int64(-1)).WithVersionOverrides(typetest.Override{
		Before: "v9.0.0",
		Want:   typetest.Want{Zero: typetest.Is[any](int64(-2))},
	})
	c.Want.LiteralZero = typetest.Is[any](int64(0))
	cols, err = typetest.Resolve([]typetest.Case{c}, "v8.0.0")
	require.NoError(t, err)
	require.Equal(t, int64(-2), cols[0].LiteralWant[0])
}

func TestResolve_Defaulted(t *testing.T) {
	c := intCase("x").WithVariants(typetest.NotNull, typetest.Nullable, typetest.Defaulted).
		WithWantVal(int64(70)).WithWantLiteralVal(int64(7)).WithWantDefault("7")
	cols := mustResolve(t, c)
	require.Len(t, cols, 3)
	d := cols[2]
	require.Equal(t, "col_x_d", d.Name)
	require.Equal(t, typetest.Defaulted, d.Variant)
	require.Equal(t, "defaulted", d.Variant.String())
	require.False(t, d.Nullable)
	require.False(t, d.Inserted())
	require.True(t, cols[0].Inserted())
	require.Equal(t, "7", d.Default)
	require.Equal(t, "", cols[0].Default, "the other variants keep their no-default expectation")
	// Every row reads back the default, which is the Val literal's value.
	require.Equal(t, [3]any{int64(7), int64(7), int64(7)}, d.Want)
	require.Equal(t, d.Want, d.LiteralWant)
}

func TestResolve_DefaultedNeedsDefault(t *testing.T) {
	c := intCase("x").WithVariants(typetest.Defaulted)
	_, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.Error(t, err)
	require.Contains(t, err.Error(), "defaulted")
	require.Contains(t, err.Error(), "Default")
}

func TestResolve_DefaultedRejectsZero(t *testing.T) {
	c := intCase("x").WithVariants(typetest.Defaulted).WithWantDefault("7")
	c.PerVariant.Defaulted.Zero = typetest.Is[any](int64(1))
	_, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.Error(t, err, "Defaulted has no Zero row")

	c = intCase("x").WithVariants(typetest.Defaulted).WithWantDefault("7")
	c.PerVariant.Defaulted.LiteralZero = typetest.Is[any](int64(1))
	_, err = typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.Error(t, err)
}

func TestResolve_OverrideVariants(t *testing.T) {
	c := intCase("x").WithVariants(typetest.NotNull, typetest.Nullable, typetest.Defaulted).WithWantDefault("7").
		WithVersionOverrides(typetest.Override{
			Before: "v8.0.13", Variants: []typetest.Variant{typetest.NotNull, typetest.Nullable},
		})
	cols, err := typetest.Resolve([]typetest.Case{c}, "v8.0.12")
	require.NoError(t, err)
	require.Len(t, cols, 2)
	cols, err = typetest.Resolve([]typetest.Case{c}, "v8.0.13")
	require.NoError(t, err)
	require.Len(t, cols, 3)
}

func TestResolve_OverrideVariantsFirstMatch(t *testing.T) {
	// The first matching override wins entirely: on v8.0.0 the gating
	// override applies, so the later override's BaseType doesn't.
	c := intCase("x").WithVariants(typetest.NotNull, typetest.Defaulted).WithWantDefault("7").
		WithVersionOverrides(
			typetest.Override{Before: "v8.0.13", Variants: []typetest.Variant{typetest.NotNull}},
			typetest.Override{Before: "v9.0.0", Want: typetest.Want{BaseType: typetest.Is("old")}},
		)
	cols, err := typetest.Resolve([]typetest.Case{c}, "v8.0.0")
	require.NoError(t, err)
	require.Len(t, cols, 1)
	require.Equal(t, "int", cols[0].BaseType)
}

func TestResolve_DefaultVariants(t *testing.T) {
	c := intCase("x").WithWantDefault("7")
	c.Variants = nil
	cols := mustResolve(t, c)
	names := make([]string, len(cols))
	for i, col := range cols {
		names[i] = col.Name
	}
	require.Equal(t, []string{"col_x", "col_x_n", "col_x_d"}, names, "a case gets all three variants by default")
}

// exprCase returns an expression case: a Defaulted column whose default is
// the expression (1 + 6), expected to read back as any non-NULL int64.
func exprCase() typetest.Case {
	return typetest.NewExprCase("expr_seven", "INTEGER", "(1 + 6)", typetest.NotNullOf[int64](), "INTEGER",
		"INTEGER", kind.Int).WithWantDefault("(1 + 6)")
}

func TestResolve_MatcherOnlyDefaulted(t *testing.T) {
	// In each row, only the named layer carries the matcher, so a check that
	// skipped that layer, or looked at Val alone, would let it through.
	m := typetest.NotNullOf[int64]()
	testCases := []struct {
		name      string
		c         typetest.Case
		serverVer string
	}{
		{name: "want", c: intCase("x").WithWantVal(m), serverVer: "v9.1.0"},
		{name: "want_literal_val", c: intCase("x").WithWantLiteralVal(m), serverVer: "v9.1.0"},
		{
			name: "per_variant",
			c: intCase("x").
				WithPerVariant(typetest.PerVariant{NotNull: typetest.Want{Val: typetest.Is[any](m)}}),
			serverVer: "v9.1.0",
		},
		{
			name: "override",
			c: intCase("x").WithVersionOverrides(typetest.Override{
				Before: "v9.0.0",
				Want:   typetest.Want{Val: typetest.Is[any](m)},
			}),
			serverVer: "v8.0.0",
		},
		{
			name: "override_per_variant",
			c: intCase("x").WithVersionOverrides(typetest.Override{
				Before:     "v9.0.0",
				PerVariant: typetest.PerVariant{Nullable: typetest.Want{Val: typetest.Is[any](m)}},
			}),
			serverVer: "v8.0.0",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := typetest.Resolve([]typetest.Case{tc.c}, tc.serverVer)
			require.ErrorContains(t, err, "Matcher")
		})
	}
}

func TestResolve_MatcherNeedsDefaultExpr(t *testing.T) {
	c := exprCase()
	c.DefaultExpr = ""
	_, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
	require.ErrorContains(t, err, "DefaultExpr")
}

func TestResolve_MatcherInput(t *testing.T) {
	m := typetest.NotNullOf[int64]()
	zero, val := intCase("x"), intCase("x")
	zero.Zero, val.Val = m, m
	testCases := []struct {
		name string
		c    typetest.Case
	}{
		{name: "zero", c: zero},
		{name: "val", c: val},
		{name: "null_input", c: intCase("x").WithNullInput(m)},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := typetest.Resolve([]typetest.Case{tc.c}, "v9.1.0")
			require.ErrorContains(t, err, "input")
		})
	}
}

// genCase returns a generated case with every expectation it needs.
func genCase() typetest.Case {
	return typetest.NewGeneratedCase("gen_int", "INTEGER", "GENERATED ALWAYS AS (row_id * 2) STORED",
		[3]any{int64(2), int64(4), int64(6)}, "integer", "integer", kind.Int).
		WithWant(typetest.Want{GeneratedExpr: typetest.Is("(row_id * 2)")})
}

func TestResolve_Generated(t *testing.T) {
	cols := mustResolve(t, genCase())
	require.Len(t, cols, 1)
	col := cols[0]
	require.Equal(t, "col_gen_int_g", col.Name)
	require.Equal(t, typetest.Generated, col.Variant)
	rows := [3]any{int64(2), int64(4), int64(6)}
	require.Equal(t, rows, col.Want)
	require.Equal(t, rows, col.LiteralWant)
	require.Equal(t, [3]any{}, col.In)
	require.True(t, col.Nullable)
	require.True(t, col.Generated)
	require.Equal(t, "(row_id * 2)", col.GeneratedExpr)
	require.Equal(t, "GENERATED ALWAYS AS (row_id * 2) STORED", col.GenClause)
	require.False(t, col.Inserted())
}

func TestResolve_RowsOnlyNewVariants(t *testing.T) {
	rows := typetest.Is([3]any{int64(1), int64(2), int64(3)})
	testCases := []struct {
		name      string
		c         typetest.Case
		serverVer string
	}{
		{name: "want", c: intCase("int").WithWant(typetest.Want{Rows: rows}), serverVer: "v9.1.0"},
		{
			name:      "per_variant",
			c:         intCase("int").WithPerVariant(typetest.PerVariant{NotNull: typetest.Want{Rows: rows}}),
			serverVer: "v9.1.0",
		},
		{
			name: "override",
			c: intCase("int").WithVersionOverrides(typetest.Override{
				Before: "v8.0.0", Want: typetest.Want{Rows: rows},
			}),
			serverVer: "v7.0.0",
		},
		{
			name: "override_per_variant",
			c: intCase("int").WithVariants(typetest.NotNull, typetest.Defaulted).WithWantDefault("7").
				WithVersionOverrides(typetest.Override{
					Before:     "v8.0.0",
					PerVariant: typetest.PerVariant{Defaulted: typetest.Want{Rows: rows}},
				}),
			serverVer: "v7.0.0",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := typetest.Resolve([]typetest.Case{tc.c}, tc.serverVer)
			require.ErrorContains(t, err, "Want.Rows is only for a Generated or Identity column")
		})
	}
}

func TestResolve_GeneratedErrors(t *testing.T) {
	noClause := genCase()
	noClause.GenClause = ""
	noExpr := typetest.NewGeneratedCase("gen_int", "INTEGER", "AS (row_id * 2)",
		[3]any{int64(2), int64(4), int64(6)}, "integer", "integer", kind.Int)
	clauseElsewhere := intCase("int").WithVariants(typetest.NotNull)
	clauseElsewhere.GenClause = "AS (row_id * 2)"
	withInput := genCase()
	withInput.Zero = int64(0)

	testCases := []struct {
		name    string
		c       typetest.Case
		wantErr string
	}{
		{name: "no_clause", c: noClause, wantErr: "needs GenClause"},
		{name: "no_expr", c: noExpr, wantErr: "expectation GeneratedExpr is not set"},
		{name: "clause_elsewhere", c: clauseElsewhere, wantErr: "GenClause is only for the Generated variant"},
		{
			name:    "other_variants",
			c:       genCase().WithVariants(typetest.Generated, typetest.NotNull),
			wantErr: "a Generated case can't list other variants",
		},
		{name: "input", c: withInput, wantErr: "has no inputs"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := typetest.Resolve([]typetest.Case{tc.c}, "v9.1.0")
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestResolve_Identity(t *testing.T) {
	c := typetest.NewIdentityCase("ident_int", "INT IDENTITY(1,1)", "int", "int", kind.Int).
		WithWant(typetest.Want{Identity: typetest.Is(true)})
	cols := mustResolve(t, intCase("a"), c)
	require.Len(t, cols, 3)
	col := cols[2]
	require.Equal(t, "col_ident_int_i", col.Name)
	require.Equal(t, typetest.Identity, col.Variant)
	require.Equal(t, [3]any{int64(1), int64(2), int64(3)}, col.Want)
	require.Equal(t, col.Want, col.LiteralWant)
	require.False(t, col.Nullable)
	require.True(t, col.Identity)
	require.False(t, col.Inserted())

	rows := [3]any{"1", "2", "3"}
	cols = mustResolve(t, c.WithWant(typetest.Want{Rows: typetest.Is(rows)}))
	require.Equal(t, rows, cols[0].Want)
}

func TestResolve_IdentityErrors(t *testing.T) {
	setupElsewhere := intCase("int")
	setupElsewhere.Setup = []string{"CREATE SEQUENCE s"}
	teardownElsewhere := intCase("int")
	teardownElsewhere.Teardown = []string{"DROP SEQUENCE s"}
	withInput := typetest.NewIdentityCase("ident_int", "INT IDENTITY(1,1)", "int", "int", kind.Int)
	withInput.Val = int64(7)

	testCases := []struct {
		name    string
		c       typetest.Case
		wantErr string
	}{
		{name: "setup", c: setupElsewhere, wantErr: "Setup and Teardown are only for an Identity case"},
		{name: "teardown", c: teardownElsewhere, wantErr: "Setup and Teardown are only for an Identity case"},
		{
			name: "other_variants",
			c: typetest.NewIdentityCase("ident_int", "INT IDENTITY(1,1)", "int", "int", kind.Int).
				WithVariants(typetest.Identity, typetest.Nullable),
			wantErr: "an Identity case can't list other variants",
		},
		{name: "input", c: withInput, wantErr: "has no inputs"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := typetest.Resolve([]typetest.Case{tc.c}, "v9.1.0")
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestResolve_NewVariantsFixed checks that a Generated or Identity case
// can't switch to other variants on some versions: its column is declared
// and checked unlike any other, so a switch would fail in the database
// rather than in Resolve.
func TestResolve_NewVariantsFixed(t *testing.T) {
	ident := typetest.NewIdentityCase("ident_int", "INT IDENTITY(1,1)", "int", "int", kind.Int)

	testCases := []struct {
		name    string
		c       typetest.Case
		wantErr string
	}{
		{
			name: "generated_to_notnull",
			c: genCase().WithVersionOverrides(
				typetest.Override{Before: "v8.0.0", Variants: []typetest.Variant{typetest.NotNull}},
			),
			wantErr: "a Generated case can't switch variants in VersionOverrides",
		},
		{
			name: "identity_to_generated",
			c: ident.WithVersionOverrides(
				typetest.Override{Before: "v8.0.0", Variants: []typetest.Variant{typetest.Generated}},
			),
			wantErr: "an Identity case can't switch variants in VersionOverrides",
		},
		{
			name: "default_to_identity",
			c: intCase("int").WithVersionOverrides(
				typetest.Override{Before: "v8.0.0", Variants: []typetest.Variant{typetest.Identity}},
			),
			wantErr: "an Identity case can't switch variants in VersionOverrides",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := typetest.Resolve([]typetest.Case{tc.c}, "v9.1.0")
			require.ErrorContains(t, err, tc.wantErr)
		})
	}

	// An override that restates the variant, or leaves Variants unset, is fine.
	mustResolve(t, ident.WithVersionOverrides(
		typetest.Override{Before: "v8.0.0", Variants: []typetest.Variant{typetest.Identity}},
	))
	mustResolve(t, ident.WithVersionOverrides(
		typetest.Override{Before: "v8.0.0", Want: typetest.Want{Identity: typetest.Is(true)}},
	))
}

// TestResolve_NewVariantsRejectValueWants checks that Zero, Val, LiteralZero
// and LiteralVal, which a Generated or Identity column doesn't use, are an
// error in any layer rather than silently ignored.
func TestResolve_NewVariantsRejectValueWants(t *testing.T) {
	ident := typetest.NewIdentityCase("ident_int", "INT IDENTITY(1,1)", "int", "int", kind.Int)
	wants := map[string]typetest.Want{
		"zero":         {Zero: typetest.Is[any](int64(0))},
		"val":          {Val: typetest.Is[any](int64(7))},
		"literal_zero": {LiteralZero: typetest.Is[any](int64(0))},
		"literal_val":  {LiteralVal: typetest.Is[any](int64(7))},
	}
	for name, w := range wants {
		t.Run(name, func(t *testing.T) {
			for _, c := range []typetest.Case{
				genCase().WithWant(w),
				ident.WithWant(w),
				ident.WithPerVariant(typetest.PerVariant{Identity: w}),
				genCase().WithVersionOverrides(typetest.Override{Before: "v10.0.0", Want: w}),
			} {
				_, err := typetest.Resolve([]typetest.Case{c}, "v9.1.0")
				require.ErrorContains(t, err, "Zero, Val, LiteralZero and LiteralVal don't apply")
			}
		})
	}
}

// TestResolve_GeneratedFlagFallback checks that a Generated column expects
// the generated flag by default, however its case was built.
func TestResolve_GeneratedFlagFallback(t *testing.T) {
	c := typetest.Case{
		Name:      "gen_int",
		Decl:      "INTEGER",
		Variants:  []typetest.Variant{typetest.Generated},
		GenClause: "GENERATED ALWAYS AS (row_id * 2) STORED",
		Want: typetest.Want{
			BaseType: typetest.Is("integer"), ColumnType: typetest.Is("integer"), Kind: typetest.Is(kind.Int),
			GeneratedExpr: typetest.Is("(row_id * 2)"), Rows: typetest.Is([3]any{int64(2), int64(4), int64(6)}),
		},
	}
	cols := mustResolve(t, c)
	require.True(t, cols[0].Generated)

	cols = mustResolve(t, c.WithWant(typetest.Want{Generated: typetest.Is(false)}))
	require.False(t, cols[0].Generated, "a case can record a driver that doesn't flag it")
}

// TestResolve_IdentityNameLength checks the limit on an Identity case's
// name, which its table's name, and a sequence named after the table, are
// built from.
func TestResolve_IdentityNameLength(t *testing.T) {
	mustResolve(t, typetest.NewIdentityCase(strings.Repeat("i", 20), "INT IDENTITY(1,1)", "int", "int", kind.Int))

	_, err := typetest.Resolve([]typetest.Case{
		typetest.NewIdentityCase(strings.Repeat("i", 21), "INT IDENTITY(1,1)", "int", "int", kind.Int),
	}, "v9.1.0")
	require.ErrorContains(t, err, "an Identity case's name can't exceed 20 characters")

	gen := genCase()
	gen.Name = strings.Repeat("g", 21)
	mustResolve(t, gen)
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
	require.True(t, newer.QueryErrUnnamed)
	require.Equal(t, "invalid size", newer.QueryErr.Val, "the resolved column holds the plain text")
	require.False(t, older.QueryErrUnnamed)
	require.Equal(t, "invalid size", older.QueryErr.Val)
	unnamedErr := errors.New("invalid size for GetInt64: 12")

	require.NoError(t, typetest.MatchQueryErr(unnamedErr, newer, typetest.SelectColumn("t1", newer)))
	require.Error(t, typetest.MatchQueryErr(unnamedErr, older, typetest.SelectColumn("t1", older)),
		"an override set with Is requires the column name again")
}

func TestResolve_RebuiltColumnTypePerVariant(t *testing.T) {
	// The rebuild defaults to each variant's own column_type, as with a
	// ClickHouse column that's LowCardinality(Nullable(String)) only when
	// nullable.
	c := intCase("lc")
	c.PerVariant = typetest.PerVariant{Nullable: typetest.Want{ColumnType: typetest.Is("Nullable(int)")}}
	cols := mustResolve(t, c)
	require.Len(t, cols, 2)
	require.Equal(t, typetest.NotNull, cols[0].Variant)
	require.Equal(t, "int", cols[0].RebuiltColumnType)
	require.Equal(t, typetest.Nullable, cols[1].Variant)
	require.Equal(t, "Nullable(int)", cols[1].ColumnType)
	require.Equal(t, "Nullable(int)", cols[1].RebuiltColumnType)
}

func TestResolve_TypeFieldsCleared(t *testing.T) {
	// A later layer can clear type_schema and underlying_type, as on an
	// older server where the type was built-in.
	c := intCase("ssn").
		WithWantTypeSchema("dbo").
		WithWantUnderlyingType(sqlz.TypeInfo{BaseType: "varchar", ColumnType: "varchar(11)"}).
		WithVersionOverrides(typetest.Override{
			Before: "v8.0.0",
			Want: typetest.Want{
				TypeSchema:     typetest.Is(""),
				UnderlyingType: typetest.Is[*sqlz.TypeInfo](nil),
			},
		})
	cols, err := typetest.Resolve([]typetest.Case{c}, "v8.0.0")
	require.NoError(t, err)
	require.Equal(t, "dbo", cols[0].TypeSchema)
	require.NotNil(t, cols[0].UnderlyingType)

	cols, err = typetest.Resolve([]typetest.Case{c}, "v7.0.0")
	require.NoError(t, err)
	require.Empty(t, cols[0].TypeSchema)
	require.Nil(t, cols[0].UnderlyingType)
}

func TestResolve_RebuildLayers(t *testing.T) {
	// RebuildExempt and RebuiltColumnType are read from the resolved
	// layers, not only from the case's Want.
	c := intCase("int")
	c.PerVariant = typetest.PerVariant{Nullable: typetest.Want{RebuildExempt: typetest.Is("nullable only (#1)")}}
	cols := mustResolve(t, c)
	require.Empty(t, cols[0].RebuildExempt)
	require.Equal(t, "nullable only (#1)", cols[1].RebuildExempt)

	c = intCase("int").WithVersionOverrides(typetest.Override{
		Before: "v8.0.0",
		Want:   typetest.Want{RebuiltColumnType: typetest.Is("integer")},
	})
	cols, err := typetest.Resolve([]typetest.Case{c}, "v7.0.0")
	require.NoError(t, err)
	require.Equal(t, "integer", cols[0].RebuiltColumnType)
	require.Equal(t, "integer", cols[1].RebuiltColumnType)
	cols, err = typetest.Resolve([]typetest.Case{c}, "v8.0.0")
	require.NoError(t, err)
	require.Equal(t, "int", cols[0].RebuiltColumnType)
}

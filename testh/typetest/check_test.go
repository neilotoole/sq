package typetest_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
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
		wantMsg string // empty: no message.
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

func TestDiffMeta_InvalidTimeZone(t *testing.T) {
	for _, zone := range []sqlz.TimeZone{
		{Clause: sqlz.WithTimeZone, Name: "UTC"},
		{Clause: "local"},
	} {
		params := sqlz.TypeParams{TimeZone: zone}
		underlying := &sqlz.TypeInfo{TypeParams: &params}
		want := typetest.Column{Case: &typetest.Case{}, TypeParams: params, UnderlyingType: underlying}
		got := &metadata.Column{TypeParams: &params, UnderlyingType: underlying}
		msgs := typetest.DiffMeta("TableMetadata", "v1", got, want)
		require.Len(t, msgs, 2)
		require.Contains(t, msgs[0], ": type_params.time_zone:")
		require.Contains(t, msgs[1], ": underlying_type.type_params.time_zone:")
	}
}

func TestDiffMeta_TypeFields(t *testing.T) {
	params := sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(0))}
	underlying := sqlz.TypeInfo{
		BaseType: "varchar", ColumnType: "varchar(11)",
		TypeParams: &sqlz.TypeParams{Length: new(int64(11))},
	}
	base := func() *metadata.Column {
		return &metadata.Column{Name: "col_int", BaseType: "int", ColumnType: "int", Kind: kind.Int}
	}

	testCases := []struct {
		name    string
		c       typetest.Case
		mutate  func(c *metadata.Column)
		wantMsg string // empty: no message.
	}{
		{name: "none"},
		{
			name: "empty_params_is_none", mutate: func(c *metadata.Column) { c.TypeParams = &sqlz.TypeParams{} },
		},
		{
			name: "params_missing", c: intCase("int").WithWantTypeParams(params),
			wantMsg: `type_params: want {"precision":5,"scale":0}, got none`,
		},
		{
			name: "params_unexpected", mutate: func(c *metadata.Column) { c.TypeParams = params.Clone() },
			wantMsg: `type_params: want none, got {"precision":5,"scale":0}`,
		},
		{
			name: "params_match", c: intCase("int").WithWantTypeParams(params),
			mutate: func(c *metadata.Column) { c.TypeParams = params.Clone() },
		},
		{
			// A scale of 0 is a value, not the absence of one.
			name: "params_zero_scale", c: intCase("int").WithWantTypeParams(params),
			mutate: func(c *metadata.Column) {
				c.TypeParams = &sqlz.TypeParams{Precision: new(int64(5))}
			},
			wantMsg: `type_params: want {"precision":5,"scale":0}, got {"precision":5}`,
		},
		{
			name: "type_schema", c: intCase("int").WithWantTypeSchema("dbo"),
			wantMsg: `type_schema: want "dbo", got ""`,
		},
		{
			name: "type_schema_differs", c: intCase("int").WithWantTypeSchema("dbo"),
			mutate:  func(c *metadata.Column) { c.TypeSchema = "hr" },
			wantMsg: `type_schema: want "dbo", got "hr"`,
		},
		{
			name: "type_schema_unexpected", mutate: func(c *metadata.Column) { c.TypeSchema = "dbo" },
			wantMsg: `type_schema: want "", got "dbo"`,
		},
		{
			name: "underlying_unexpected", mutate: func(c *metadata.Column) { c.UnderlyingType = underlying.Clone() },
			wantMsg: `underlying_type: want none, got {"base_type":"varchar","column_type":"varchar(11)",` +
				`"type_params":{"length":11}}`,
		},
		{
			// Only the nested base_type differs.
			name: "underlying_base_type_differs", c: intCase("int").WithWantUnderlyingType(underlying),
			mutate: func(c *metadata.Column) {
				c.UnderlyingType = underlying.Clone()
				c.UnderlyingType.BaseType = "nvarchar"
			},
			wantMsg: `"base_type":"nvarchar"`,
		},
		{
			name: "underlying_missing", c: intCase("int").WithWantUnderlyingType(underlying),
			wantMsg: `underlying_type: want {"base_type":"varchar","column_type":"varchar(11)",` +
				`"type_params":{"length":11}}, got none`,
		},
		{
			name: "underlying_match", c: intCase("int").WithWantUnderlyingType(underlying),
			mutate: func(c *metadata.Column) { c.UnderlyingType = underlying.Clone() },
		},
		{
			// Every field is compared, not just whether underlying_type is
			// there: only the column_type differs here.
			name: "underlying_column_type_differs", c: intCase("int").WithWantUnderlyingType(underlying),
			mutate: func(c *metadata.Column) {
				c.UnderlyingType = underlying.Clone()
				c.UnderlyingType.ColumnType = "varchar(12)"
			},
			wantMsg: `"column_type":"varchar(12)"`,
		},
		{
			// Only the nested type_params differ.
			name: "underlying_type_params_differ", c: intCase("int").WithWantUnderlyingType(underlying),
			mutate: func(c *metadata.Column) {
				c.UnderlyingType = underlying.Clone()
				c.UnderlyingType.TypeParams = &sqlz.TypeParams{Length: new(int64(12))}
			},
			wantMsg: `"type_params":{"length":12}`,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.c
			if c.Name == "" {
				c = intCase("int")
			}
			got := base()
			if tc.mutate != nil {
				tc.mutate(got)
			}
			msgs := typetest.DiffMeta("TableMetadata", "v9.1.0", got, mustResolve(t, c)[0])
			if tc.wantMsg == "" {
				require.Empty(t, msgs)
				return
			}
			require.Len(t, msgs, 1)
			require.Contains(t, msgs[0], tc.wantMsg)
		})
	}
}

// testRebuild is a rebuild rule for DiffRebuild's tests: the base type, then
// the length ("max" for length_max) or the precision and scale in
// parentheses, qualified by the type's schema, and wrapped in Nullable(...)
// for a nullable column.
func testRebuild(f typetest.TypeFields) string {
	s := f.BaseType
	if p := f.TypeParams; p != nil {
		switch {
		case p.LengthMax:
			s += "(max)"
		case p.Length != nil:
			s += fmt.Sprintf("(%d)", *p.Length)
		case p.Precision != nil && p.Scale != nil:
			s += fmt.Sprintf("(%d,%d)", *p.Precision, *p.Scale)
		}
	}
	if f.TypeSchema != "" {
		s = f.TypeSchema + "." + s
	}
	if f.Nullable {
		s = "Nullable(" + s + ")"
	}
	return s
}

// strictRebuild is testRebuild, except that it panics on a non-nil empty
// TypeParams, which inspect output omits, so that a test passes only if
// DiffRebuild reads the fields from the output rather than from Go values.
func strictRebuild(f typetest.TypeFields) string {
	if f.TypeParams != nil && f.TypeParams.IsZero() {
		panic("rebuild got an empty TypeParams: it wasn't read from inspect output")
	}
	return testRebuild(f)
}

func TestDiffRebuild(t *testing.T) {
	newCase := func(baseType, columnType string) typetest.Case {
		c := intCase("x")
		c.Want.BaseType = typetest.Is(baseType)
		c.Want.ColumnType = typetest.Is(columnType)
		return c
	}
	col := func(baseType, columnType string, p *sqlz.TypeParams) *metadata.Column {
		return &metadata.Column{
			Name: "col_x", BaseType: baseType, ColumnType: columnType, TypeParams: p, Kind: kind.Int,
		}
	}
	underlying := sqlz.TypeInfo{
		BaseType: "varchar", ColumnType: "varchar(11)",
		TypeParams: &sqlz.TypeParams{Length: new(int64(11))},
	}

	testCases := []struct {
		name     string
		c        typetest.Case
		got      *metadata.Column
		nullable bool
		wantMsgs []string // empty: no message.
	}{
		{
			name: "match",
			c:    newCase("decimal", "decimal(5,2)"),
			got:  col("decimal", "decimal(5,2)", &sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2))}),
		},
		{
			name: "length_max",
			c:    newCase("varchar", "varchar(max)"),
			got:  col("varchar", "varchar(max)", &sqlz.TypeParams{LengthMax: true}),
		},
		{
			// The rebuild is compared with the expected column_type, not
			// with the one the driver reports, so a driver whose reported
			// column_type and type_params agree but are both wrong fails.
			name: "compared_with_expected",
			c:    newCase("decimal", "decimal(5,2)"),
			got:  col("decimal", "decimal(5,0)", &sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(0))}),
			wantMsgs: []string{
				`column_type rebuilt from {"type_params":{"precision":5,"scale":0},"base_type":"decimal",` +
					`"nullable":false}: want "decimal(5,2)", got "decimal(5,0)"`,
			},
		},
		{
			// The column_type is in the output, but not in the fields the
			// rebuild reads.
			name: "params_missing",
			c:    newCase("varchar", "varchar(16)"),
			got:  col("varchar", "varchar(16)", nil),
			wantMsgs: []string{
				`column_type rebuilt from {"base_type":"varchar","nullable":false}: want "varchar(16)", ` +
					`got "varchar"`,
			},
		},
		{
			name:     "nullable",
			c:        newCase("String", "Nullable(String)"),
			got:      col("String", "Nullable(String)", nil),
			nullable: true,
		},
		{
			name: "user_defined",
			c:    newCase("ssn", "dbo.ssn").WithWantTypeSchema("dbo").WithWantUnderlyingType(underlying),
			got: func() *metadata.Column {
				c := col("ssn", "dbo.ssn", nil)
				c.TypeSchema = "dbo"
				c.UnderlyingType = underlying.Clone()
				return c
			}(),
		},
		{
			name: "underlying_wrong",
			c:    newCase("ssn", "dbo.ssn").WithWantTypeSchema("dbo").WithWantUnderlyingType(underlying),
			got: func() *metadata.Column {
				c := col("ssn", "dbo.ssn", nil)
				c.TypeSchema = "dbo"
				c.UnderlyingType = underlying.Clone()
				c.UnderlyingType.TypeParams = &sqlz.TypeParams{Length: new(int64(12))}
				return c
			}(),
			wantMsgs: []string{
				`underlying_type column_type rebuilt from {"type_params":{"length":12},"base_type":"varchar"}: ` +
					`want "varchar(11)", got "varchar(12)"`,
			},
		},
		{
			// D7's SQLite example: the database keeps the declared spelling,
			// and the rebuild is its canonical form.
			name: "canonical_rebuild",
			c:    newCase("DECIMAL", "DECIMAL(05,+02)").WithWantRebuiltColumnType("DECIMAL(5,2)"),
			got:  col("DECIMAL", "DECIMAL(05,+02)", &sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2))}),
		},
		{
			name: "canonical_rebuild_wrong",
			c:    newCase("DECIMAL", "DECIMAL(05,+02)").WithWantRebuiltColumnType("DECIMAL(5,2)"),
			got:  col("DECIMAL", "DECIMAL(05,+02)", &sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(3))}),
			wantMsgs: []string{
				`column_type rebuilt from {"type_params":{"precision":5,"scale":3},"base_type":"DECIMAL",` +
					`"nullable":false}: want "DECIMAL(5,2)", got "DECIMAL(5,3)"`,
			},
		},
		{
			// The driver reports an empty TypeParams, which the output omits:
			// the rule must see none, as a client would.
			name: "empty_params_read_from_output",
			c:    newCase("int", "int"),
			got:  col("int", "int", &sqlz.TypeParams{}),
		},
		{
			// Both rebuilds are wrong: each is reported.
			name: "column_and_underlying_wrong",
			c:    newCase("ssn", "dbo.ssn").WithWantTypeSchema("dbo").WithWantUnderlyingType(underlying),
			got: func() *metadata.Column {
				c := col("ssn", "dbo.ssn", nil)
				c.TypeSchema = "hr"
				c.UnderlyingType = &sqlz.TypeInfo{
					BaseType: "varchar", ColumnType: "varchar(12)", TypeParams: &sqlz.TypeParams{Length: new(int64(12))},
				}
				return c
			}(),
			wantMsgs: []string{
				`column_type rebuilt from {"base_type":"ssn","type_schema":"hr","nullable":false}: ` +
					`want "dbo.ssn", got "hr.ssn"`,
				`underlying_type column_type rebuilt from {"type_params":{"length":12},"base_type":"varchar"}: ` +
					`want "varchar(11)", got "varchar(12)"`,
			},
		},
		{
			// The underlying type's rebuild is compared with the expected
			// column_type, not the reported one: here the driver reports
			// varchar(12) consistently, where the case expects varchar(11).
			name: "underlying_compared_with_expected",
			c:    newCase("ssn", "dbo.ssn").WithWantTypeSchema("dbo").WithWantUnderlyingType(underlying),
			got: func() *metadata.Column {
				c := col("ssn", "dbo.ssn", nil)
				c.TypeSchema = "dbo"
				c.UnderlyingType = &sqlz.TypeInfo{
					BaseType: "varchar", ColumnType: "varchar(12)", TypeParams: &sqlz.TypeParams{Length: new(int64(12))},
				}
				return c
			}(),
			wantMsgs: []string{
				`underlying_type column_type rebuilt from {"type_params":{"length":12},"base_type":"varchar"}: ` +
					`want "varchar(11)", got "varchar(12)"`,
			},
		},
		{
			// An underlying type with an empty TypeParams, which the output
			// omits: strictRebuild panics unless the fields come from the
			// output.
			name: "underlying_empty_params_read_from_output",
			c: newCase("note", "dbo.note").WithWantTypeSchema("dbo").
				WithWantUnderlyingType(sqlz.TypeInfo{BaseType: "text", ColumnType: "text"}),
			got: func() *metadata.Column {
				c := col("note", "dbo.note", nil)
				c.TypeSchema = "dbo"
				c.UnderlyingType = &sqlz.TypeInfo{BaseType: "text", ColumnType: "text", TypeParams: &sqlz.TypeParams{}}
				return c
			}(),
		},
		{
			// A nullable column's underlying type is rebuilt without the
			// column's nullable: the rule wraps only the column in
			// Nullable(...).
			name: "nullable_underlying",
			c: newCase("ssn", "Nullable(dbo.ssn)").WithWantTypeSchema("dbo").
				WithWantUnderlyingType(underlying),
			got: func() *metadata.Column {
				c := col("ssn", "Nullable(dbo.ssn)", nil)
				c.TypeSchema = "dbo"
				c.UnderlyingType = underlying.Clone()
				return c
			}(),
			nullable: true,
		},
		{
			name: "exempt",
			c:    newCase("WHATEVER", "WHATEVER(7, 2)").WithRebuildExempt("free-form SQLite name (#1365)"),
			got:  col("WHATEVER", "WHATEVER(7, 2)", nil),
		},
		{
			// An exempt column that happens to rebuild isn't an error.
			name: "exempt_rebuilds",
			c:    newCase("interval", "interval").WithRebuildExempt("outside the vocabulary (#681)"),
			got:  col("interval", "interval", nil),
		},
		{
			// The exemption covers the underlying_type too: a domain over a
			// type that can't be rebuilt.
			name: "exempt_underlying",
			c: newCase("d", "public.d").WithWantTypeSchema("public").
				WithWantUnderlyingType(sqlz.TypeInfo{BaseType: "interval", ColumnType: "interval day to second(3)"}).
				WithRebuildExempt("underlying interval fields (#681)"),
			got: func() *metadata.Column {
				c := col("d", "public.d", nil)
				c.TypeSchema = "public"
				c.UnderlyingType = &sqlz.TypeInfo{BaseType: "interval", ColumnType: "interval day to second(3)"}
				return c
			}(),
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			want := mustResolve(t, tc.c)[0]
			tc.got.Nullable = tc.nullable
			msgs := typetest.DiffRebuild("TableMetadata", "v9.1.0", strictRebuild, tc.got, want)
			require.Len(t, msgs, len(tc.wantMsgs), "messages: %v", msgs)
			for i, wantMsg := range tc.wantMsgs {
				for _, s := range []string{"TableMetadata", "col_x", "INT", "v9.1.0", wantMsg} {
					require.Contains(t, msgs[i], s)
				}
			}
		})
	}

	t.Run("hand_built_column", func(t *testing.T) {
		// A Column built by hand, as a test of its own does, leaves
		// RebuiltColumnType empty: the rebuild is checked against
		// ColumnType.
		want := typetest.Column{
			Case: &typetest.Case{Name: "x", Decl: "VARCHAR(16)"}, Name: "col_x",
			BaseType: "varchar", ColumnType: "varchar(16)", Kind: kind.Text,
		}
		got := col("varchar", "varchar(16)", &sqlz.TypeParams{Length: new(int64(16))})
		require.Empty(t, typetest.DiffRebuild("TableMetadata", "v9.1.0", testRebuild, got, want))
		got.TypeParams = nil
		msgs := typetest.DiffRebuild("TableMetadata", "v9.1.0", testRebuild, got, want)
		require.Len(t, msgs, 1)
		require.Contains(t, msgs[0], `want "varchar(16)", got "varchar"`)
	})

	t.Run("empty_column_type", func(t *testing.T) {
		// An empty expected column_type, as for an undeclared SQLite
		// column, is still checked: a rule must rebuild it as empty.
		want := typetest.Column{
			Case: &typetest.Case{Name: "x", Decl: ""}, Name: "col_x", Kind: kind.Text,
		}
		got := col("", "", nil)
		require.Empty(t, typetest.DiffRebuild("TableMetadata", "v9.1.0", testRebuild, got, want))
		msgs := typetest.DiffRebuild("TableMetadata", "v9.1.0",
			func(typetest.TypeFields) string { return "TEXT" }, got, want)
		require.Len(t, msgs, 1)
		require.Contains(t, msgs[0], `want "", got "TEXT"`)
	})

	t.Run("underlying_missing", func(t *testing.T) {
		// A column with no underlying_type where one is expected is
		// DiffMeta's to report, not DiffRebuild's.
		want := mustResolve(t, newCase("ssn", "dbo.ssn").WithWantTypeSchema("dbo").
			WithWantUnderlyingType(underlying))[0]
		got := col("ssn", "dbo.ssn", nil)
		got.TypeSchema = "dbo"
		require.Empty(t, typetest.DiffRebuild("TableMetadata", "v9.1.0", testRebuild, got, want))
		require.NotEmpty(t, typetest.DiffMeta("TableMetadata", "v9.1.0", got, want))
	})

	t.Run("underlying_unexpected", func(t *testing.T) {
		// A column with an underlying_type where none is expected is
		// DiffMeta's to report: DiffRebuild checks only the column, and
		// doesn't pass the underlying type to the rule.
		want := mustResolve(t, newCase("int", "int"))[0]
		got := col("int", "int", nil)
		got.UnderlyingType = underlying.Clone()
		rule := func(f typetest.TypeFields) string {
			if f.BaseType != "int" {
				panic("rebuild got the underlying type: " + f.BaseType)
			}
			return testRebuild(f)
		}
		require.Empty(t, typetest.DiffRebuild("TableMetadata", "v9.1.0", rule, got, want))
		require.NotEmpty(t, typetest.DiffMeta("TableMetadata", "v9.1.0", got, want))
	})

	t.Run("rule_changes_input", func(t *testing.T) {
		// A rule that changes its input's type_params before failing: the
		// messages show the fields as inspect output has them.
		want := mustResolve(t, newCase("ssn", "dbo.ssn").WithWantTypeSchema("dbo").
			WithWantUnderlyingType(underlying))[0]
		got := col("ssn", "dbo.ssn", &sqlz.TypeParams{Length: new(int64(9))})
		got.TypeSchema = "dbo"
		got.UnderlyingType = underlying.Clone()
		rule := func(f typetest.TypeFields) string {
			*f.TypeParams.Length = 99
			return "wrong"
		}
		msgs := typetest.DiffRebuild("TableMetadata", "v9.1.0", rule, got, want)
		require.Len(t, msgs, 2, "messages: %v", msgs)
		require.Contains(t, msgs[0], `rebuilt from {"type_params":{"length":9},"base_type":"ssn"`)
		require.Contains(t, msgs[1], `rebuilt from {"type_params":{"length":11},"base_type":"varchar"}`)
	})

	t.Run("nil_rebuild", func(t *testing.T) {
		want := mustResolve(t, newCase("varchar", "varchar(16)"))[0]
		require.Nil(t, typetest.DiffRebuild("TableMetadata", "v9.1.0", nil, col("varchar", "x", nil), want))
	})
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

	// An unrelated error, wrapped with a query that contains the expected
	// text, must not match: only the column-name rule rejects that in the
	// named case.
	echoQuery := `SELECT 'invalid size for GetInt64' FROM t1`
	echoed := errors.New("SQL query against @sakila_or failed: " + echoQuery + ": connection refused")
	require.Error(t, typetest.MatchQueryErr(echoed, col, echoQuery), "expected text only in the echoed query")
}

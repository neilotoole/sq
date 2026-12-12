package typetest

import (
	"slices"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
)

// NewCase returns a case for the column type decl, with inputs zero and val,
// and the inspect expectations every case needs: baseType, columnType and
// kind k. The With methods add the rest, for example:
//
//	NewCase("year", "YEAR", int64(0), int64(7), "year", "year", kind.Int).
//		WithWant(Want{Val: Is[any](int64(2007))}).
//		WithVersionOverrides(Override{Before: "v8.0.19", Want: Want{ColumnType: Is("year(4)")}})
func NewCase(name, decl string, zero, val any, baseType, columnType string, k kind.Kind) Case {
	return Case{
		Name: name,
		Decl: decl,
		Zero: zero,
		Val:  val,
		Want: Want{
			BaseType:   Is(baseType),
			ColumnType: Is(columnType),
			Kind:       Is(k),
		},
	}
}

// NewExprCase returns a case whose only column is a Defaulted column declared
// decl, with the default expression expr, such as now() or (1 + 6). want is
// the value that each row reads back: a plain value for an expression that
// always gives the same value, or a Matcher, such as NotNullOf, for one that
// gives a new value each row. The case has no inputs: its Zero and Val are
// nil. Set its expected default_value with WithWantDefault, for example:
//
//	NewExprCase("expr_now", "TIMESTAMPTZ", "now()", NotNullOf[time.Time](), "timestamptz",
//		"timestamp with time zone", kind.Datetime).
//		WithWantDefault("now()")
func NewExprCase(name, decl, expr string, want any, baseType, columnType string, k kind.Kind) Case {
	c := NewCase(name, decl, nil, nil, baseType, columnType, k)
	c.Variants = []Variant{Defaulted}
	c.DefaultExpr = expr
	c.Want.Val = Is(want)
	return c
}

// NewGeneratedCase returns a case whose only column is a Generated column
// declared decl followed by clause, such as "GENERATED ALWAYS AS (row_id * 2)
// STORED". rows holds the values rows 1 to 3 read back. The expression
// computes from row_id, so that they're known. The case has no inputs. Like
// every Generated column, it expects the column to report Generated. Set its
// expected generated_expr with WithWant, for example:
//
//	NewGeneratedCase("gen_int", "INTEGER", "GENERATED ALWAYS AS (row_id * 2) STORED",
//		[3]any{int64(2), int64(4), int64(6)}, "integer", "integer", kind.Int).
//		WithWant(Want{GeneratedExpr: Is("(row_id * 2)")})
func NewGeneratedCase(name, decl, clause string, rows [3]any, baseType, columnType string, k kind.Kind) Case {
	c := NewCase(name, decl, nil, nil, baseType, columnType, k)
	c.Variants = []Variant{Generated}
	c.GenClause = clause
	c.Want.Rows = Is(rows)
	return c
}

// NewIdentityCase returns a case whose only column is an Identity column
// declared decl, such as "INT IDENTITY(1,1)" or "INTEGER DEFAULT
// nextval('{table}_seq')", in a table of its own. Its rows read back int64
// 1, 2 and 3 unless Want.Rows says otherwise. The case has no inputs. A
// sequence it uses is created and dropped by Case.Setup and Case.Teardown.
func NewIdentityCase(name, decl, baseType, columnType string, k kind.Kind) Case {
	c := NewCase(name, decl, nil, nil, baseType, columnType, k)
	c.Variants = []Variant{Identity}
	return c
}

// The With methods return a modified copy of the case, so that a base case
// can be reused. Slices are copied before they're appended to.

// WithWant returns a copy of c with w layered onto c.Want, field by field:
// fields set in w replace those in c.Want, and the rest are kept.
func (c Case) WithWant(w Want) Case {
	layer(&c.Want, w)
	return c
}

// WithPerVariant returns a copy of c with pv layered onto c.PerVariant,
// variant by variant and field by field.
func (c Case) WithPerVariant(pv PerVariant) Case {
	layer(&c.PerVariant.NotNull, pv.NotNull)
	layer(&c.PerVariant.Nullable, pv.Nullable)
	layer(&c.PerVariant.Defaulted, pv.Defaulted)
	layer(&c.PerVariant.Generated, pv.Generated)
	layer(&c.PerVariant.Identity, pv.Identity)
	return c
}

// WithVersionOverrides returns a copy of c with overrides appended to
// c.VersionOverrides. Resolve requires the result to be in strictly
// ascending order of Override.Before.
func (c Case) WithVersionOverrides(overrides ...Override) Case {
	c.VersionOverrides = append(slices.Clone(c.VersionOverrides), overrides...)
	return c
}

// WithVariants returns a copy of c with Variants set to vs. Calling it with no
// arguments sets an empty, non-nil Variants, which Resolve rejects: to get
// the default variants, don't call WithVariants.
func (c Case) WithVariants(vs ...Variant) Case {
	c.Variants = append([]Variant{}, vs...)
	return c
}

// WithMinVer returns a copy of c with MinVer set to ver.
func (c Case) WithMinVer(ver string) Case {
	c.MinVer = ver
	return c
}

// WithNullInput returns a copy of c that binds v for NULL in the nullable
// column's row 3. See Case.NullInput.
func (c Case) WithNullInput(v any) Case {
	c.NullInput = v
	return c
}

// Creates reports whether c creates a column for variant v on the newest
// server version: whether v is in c.Variants, or in the default variants when
// c.Variants is nil. It ignores the Variants of c's VersionOverrides, which
// apply only on older servers.
func (c Case) Creates(v Variant) bool {
	if c.Variants == nil {
		return slices.Contains(defaultVariants, v)
	}
	return slices.Contains(c.Variants, v)
}

// WithIssue returns a copy of c with Issue set to issue.
func (c Case) WithIssue(issue string) Case {
	c.Issue = issue
	return c
}

// WithWantZero returns a copy of c expecting the Zero input to read back as
// v, for every variant. A nil v expects NULL.
func (c Case) WithWantZero(v any) Case {
	c.Want.Zero = Is(v)
	return c
}

// WithWantVal returns a copy of c expecting the Val input to read back as v,
// for every variant. A nil v expects NULL.
func (c Case) WithWantVal(v any) Case {
	c.Want.Val = Is(v)
	return c
}

// WithWantLiteralVal returns a copy of c expecting the Val input, loaded from
// the generated DDL file as a SQL literal, to read back as v, for every
// variant. See Want.LiteralVal.
func (c Case) WithWantLiteralVal(v any) Case {
	c.Want.LiteralVal = Is(v)
	return c
}

// WithWantDefault returns a copy of c expecting the Defaulted column to
// report s as its default_value.
func (c Case) WithWantDefault(s string) Case {
	c.PerVariant.Defaulted.Default = Is(s)
	return c
}

// WithWantTypeParams returns a copy of c expecting every variant's column to
// report p as its type_params.
func (c Case) WithWantTypeParams(p sqlz.TypeParams) Case {
	c.Want.TypeParams = Is(*p.Clone())
	return c
}

// WithWantTypeSchema returns a copy of c expecting every variant's column to
// report schema as its type_schema, the schema of a user-defined type.
func (c Case) WithWantTypeSchema(schema string) Case {
	c.Want.TypeSchema = Is(schema)
	return c
}

// WithWantUnderlyingType returns a copy of c expecting every variant's
// column to report u as its underlying_type, the built-in type under a
// user-defined type.
func (c Case) WithWantUnderlyingType(u sqlz.TypeInfo) Case {
	c.Want.UnderlyingType = Is(u.Clone())
	return c
}

// WithWantRebuiltColumnType returns a copy of c expecting every variant's
// column_type, rebuilt from its type fields, to be s: the canonical spelling
// of a column_type the database keeps as declared. See
// Want.RebuiltColumnType.
func (c Case) WithWantRebuiltColumnType(s string) Case {
	c.Want.RebuiltColumnType = Is(s)
	return c
}

// WithRebuildExempt returns a copy of c whose columns are exempt from the
// rebuild check, for the reason given: a type outside the type_params
// vocabulary. The reason must cite the issue that tracks the gap, such as
// "interval fields have no type_params field (#1835)". See
// Want.RebuildExempt.
func (c Case) WithRebuildExempt(reason string) Case {
	c.Want.RebuildExempt = Is(reason)
	return c
}

// WithKnownKindMismatch returns a copy of c expecting every variant's query
// result column to be queryKind, which differs from the inspect kind, as
// tracked by issue, such as "#1388". For one variant only, set
// Want.KindMismatch in PerVariant with KnownKindMismatch. See
// Want.KindMismatch.
func (c Case) WithKnownKindMismatch(queryKind kind.Kind, issue string) Case {
	c.Want.KindMismatch = KnownKindMismatch(queryKind, issue)
	return c
}

// WithWantCollation returns a copy of c expecting every variant's column to
// report s as its collation. Collation is checked only where it's set.
func (c Case) WithWantCollation(s string) Case {
	c.Want.Collation = Is(s)
	return c
}

// WithSetup returns a copy of c with stmts appended to its Setup statements,
// run before an Identity case's table is created. See Case.Setup.
func (c Case) WithSetup(stmts ...string) Case {
	c.Setup = append(slices.Clone(c.Setup), stmts...)
	return c
}

// WithTeardown returns a copy of c with stmts appended to its Teardown
// statements, run after an Identity case's table is dropped. See
// Case.Teardown.
func (c Case) WithTeardown(stmts ...string) Case {
	c.Teardown = append(slices.Clone(c.Teardown), stmts...)
	return c
}

// WithDefaultExpr returns a copy of c with DefaultExpr set to expr: the
// Defaulted column's default expression, in place of the SQL literal for Val.
// The column's expected value still comes from Val (see Case.DefaultExpr).
func (c Case) WithDefaultExpr(expr string) Case {
	c.DefaultExpr = expr
	return c
}

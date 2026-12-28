package typetest

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/libsq/core/errz"
)

var caseNameRx = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Resolve returns the columns for cases on a server at serverVer, a
// canonical semver such as "v8.0.36", or empty if the engine has no version
// (see sakila.Versionless). With no version, a case that has a MinVer or
// VersionOverrides is an error. Cases whose MinVer is greater than
// serverVer are excluded. Each remaining case yields one column per variant
// it creates on serverVer, in case order: the variants of the first matching
// VersionOverrides entry if it sets Variants, otherwise Case.Variants,
// otherwise the default variants.
//
// A column's expectations start from the built-in fallbacks (QueryKind from
// Kind, Default "", Zero and Val from the inputs, no QueryErr), then layer,
// field by field where set: Case.Want, Case.PerVariant for the variant, the
// first VersionOverrides entry whose Before is greater than serverVer, then
// that entry's PerVariant for the variant. Want.LiteralVal describes the one
// exception to field-by-field layering.
//
// Resolve returns an error for a mistake in the case table, rather than
// letting it surface as a confusing assertion failure: an invalid name or
// semver, VersionOverrides out of order, an empty or repeating variant list
// (Case.Variants or Override.Variants), colliding column names, a required
// expectation left unset (Default, for a Defaulted column; GeneratedExpr and
// Rows, for a Generated one), a SQL input with no expected value, an empty
// QueryErr, an empty RebuiltColumnType, a RebuildExempt that cites no issue,
// RebuildExempt and RebuiltColumnType set together, a KindMismatch that
// doesn't cite exactly one issue or whose query kind is the inspect kind,
// Zero or LiteralZero set for the Defaulted variant, which has no
// Zero row, or a misused Matcher: one as an input (Zero, Val or NullInput),
// one that reaches a NotNull or Nullable column through any layer, or one on
// a Defaulted column whose case doesn't set DefaultExpr. For a Generated or
// Identity case it also returns an error for: another variant listed with
// it, in Case.Variants or an override; an override that switches variants;
// an input, or a Zero, Val, LiteralZero or LiteralVal expectation; Want.Rows
// on any other variant; GenClause missing from a Generated case or set on
// another; Setup or Teardown on a case that isn't Identity; and an Identity
// case's name longer than 20 characters.
func Resolve(cases []Case, serverVer string) ([]Column, error) {
	if serverVer != "" && !semver.IsValid(serverVer) {
		return nil, errz.Errorf("typetest: invalid server version {%s}: must be a canonical semver",
			serverVer)
	}

	var cols []Column
	seen := map[string]string{} // column name -> case name
	for i := range cases {
		c := &cases[i]
		if err := validateCase(c); err != nil {
			return nil, err
		}

		if serverVer == "" && (c.MinVer != "" || len(c.VersionOverrides) > 0) {
			return nil, errz.Errorf("typetest: case {%s}: depends on the server version, but the server has none",
				c.Name)
		}

		if c.MinVer != "" && semver.Compare(serverVer, c.MinVer) < 0 {
			continue
		}

		variants := c.Variants
		if o := matchingOverride(c, serverVer); o != nil && o.Variants != nil {
			variants = o.Variants
		}
		if variants == nil {
			variants = defaultVariants
		}

		for _, v := range variants {
			col, err := resolveColumn(c, v, serverVer)
			if err != nil {
				return nil, err
			}

			if other, ok := seen[col.Name]; ok {
				return nil, errz.Errorf("typetest: case {%s}: column {%s} collides with case {%s}",
					c.Name, col.Name, other)
			}
			seen[col.Name] = c.Name
			cols = append(cols, col)
		}
	}

	return cols, nil
}

// validateCase checks c's fields that don't depend on the server version.
func validateCase(c *Case) error {
	if !caseNameRx.MatchString(c.Name) {
		return errz.Errorf("typetest: case {%s}: name must match %s", c.Name, caseNameRx)
	}

	if err := validateVariants(c, "Variants", c.Variants); err != nil {
		return err
	}

	for _, in := range []struct {
		v     any
		field string
	}{{c.Zero, "Zero"}, {c.Val, "Val"}, {c.NullInput, "NullInput"}} {
		if _, ok := in.v.(Matcher); ok {
			return errz.Errorf("typetest: case {%s}: %s is an input, and a Matcher is only an expected value",
				c.Name, in.field)
		}
	}

	if err := validateNewVariants(c); err != nil {
		return err
	}

	if c.MinVer != "" && !semver.IsValid(c.MinVer) {
		return errz.Errorf("typetest: case {%s}: invalid MinVer {%s}: must be a canonical semver",
			c.Name, c.MinVer)
	}

	for i, o := range c.VersionOverrides {
		if !semver.IsValid(o.Before) {
			return errz.Errorf("typetest: case {%s}: VersionOverrides[%d]: invalid Before {%s}: must be a canonical semver",
				c.Name, i, o.Before)
		}
		if i > 0 && semver.Compare(c.VersionOverrides[i-1].Before, o.Before) >= 0 {
			return errz.Errorf(
				"typetest: case {%s}: VersionOverrides must be in strictly ascending order of Before: {%s} then {%s}",
				c.Name, c.VersionOverrides[i-1].Before, o.Before,
			)
		}
		if err := validateVariants(c, fmt.Sprintf("VersionOverrides[%d].Variants", i), o.Variants); err != nil {
			return err
		}
	}

	for _, pv := range append([]PerVariant{c.PerVariant}, overridePerVariants(c)...) {
		if pv.Defaulted.Zero.Set || pv.Defaulted.LiteralZero.Set {
			return errz.Errorf("typetest: case {%s}: PerVariant.Defaulted sets Zero or LiteralZero, but the "+
				"Defaulted column has no Zero row: every row reads back its default", c.Name)
		}
	}

	return nil
}

// maxIdentityNameLen is the longest name an Identity case can have. The
// case's table is named after it, and a sequence the case creates is named
// after the table, so the limit keeps both within Postgres's 63-byte
// identifier limit, the tightest of the databases that have sequences.
const maxIdentityNameLen = 20

// validateNewVariants checks the fields of c that only a Generated or
// Identity case uses: such a case lists no other variant, in Case.Variants
// or in any VersionOverrides entry, and has no inputs; only a Generated case
// sets GenClause, which it must; only an Identity case sets Setup or
// Teardown, and its name is at most maxIdentityNameLen characters.
func validateNewVariants(c *Case) error {
	lists := [][]Variant{c.Variants}
	for _, o := range c.VersionOverrides {
		lists = append(lists, o.Variants)
	}
	var generated, identity bool
	for _, vs := range lists {
		for _, v := range []Variant{Generated, Identity} {
			if !slices.Contains(vs, v) {
				continue
			}
			generated = generated || v == Generated
			identity = identity || v == Identity
			if len(vs) > 1 {
				return errz.Errorf("typetest: case {%s}: %s case can't list other variants", c.Name, article(v))
			}
		}
	}

	if generated || identity {
		// The case's one variant, on every version: Case.Variants, and each
		// override that sets Variants, must list it alone.
		v := Generated
		if identity {
			v = Identity
		}
		if !slices.Equal(c.Variants, []Variant{v}) {
			return errz.Errorf("typetest: case {%s}: %s case can't switch variants in VersionOverrides",
				c.Name, article(v))
		}
		for _, o := range c.VersionOverrides {
			if o.Variants != nil && !slices.Equal(o.Variants, []Variant{v}) {
				return errz.Errorf("typetest: case {%s}: %s case can't switch variants in VersionOverrides",
					c.Name, article(v))
			}
		}
	}

	switch {
	case generated && c.GenClause == "":
		return errz.Errorf("typetest: case {%s}: a Generated case needs GenClause", c.Name)
	case !generated && c.GenClause != "":
		return errz.Errorf("typetest: case {%s}: GenClause is only for the Generated variant", c.Name)
	case !identity && (c.Setup != nil || c.Teardown != nil):
		return errz.Errorf("typetest: case {%s}: Setup and Teardown are only for an Identity case", c.Name)
	case (generated || identity) && (c.Zero != nil || c.Val != nil || c.NullInput != nil):
		return errz.Errorf("typetest: case {%s}: a Generated or Identity case has no inputs: Zero, Val and "+
			"NullInput must be nil", c.Name)
	case identity && len(c.Name) > maxIdentityNameLen:
		return errz.Errorf("typetest: case {%s}: an Identity case's name can't exceed %d characters",
			c.Name, maxIdentityNameLen)
	}
	return nil
}

// article returns the name of v, Generated or Identity, with its article.
func article(v Variant) string {
	if v == Identity {
		return "an Identity"
	}
	return "a Generated"
}

// validateVariants checks a variant list of c, named field: nil, or
// non-empty with no variant listed twice.
func validateVariants(c *Case, field string, vs []Variant) error {
	if vs != nil && len(vs) == 0 {
		return errz.Errorf("typetest: case {%s}: %s is empty: use nil for the default variants", c.Name, field)
	}
	for i, v := range vs {
		if slices.Contains(vs[:i], v) {
			return errz.Errorf("typetest: case {%s}: variant {%s} is listed twice in %s", c.Name, v, field)
		}
	}
	return nil
}

// overridePerVariants returns the PerVariant of each of c's VersionOverrides.
func overridePerVariants(c *Case) []PerVariant {
	pvs := make([]PerVariant, len(c.VersionOverrides))
	for i, o := range c.VersionOverrides {
		pvs[i] = o.PerVariant
	}
	return pvs
}

// matchingOverride returns the override of c that applies on a server at
// serverVer: the first whose Before is greater than serverVer. It returns
// nil if none applies.
func matchingOverride(c *Case, serverVer string) *Override {
	for i := range c.VersionOverrides {
		if semver.Compare(serverVer, c.VersionOverrides[i].Before) < 0 {
			return &c.VersionOverrides[i]
		}
	}
	return nil
}

// resolveColumn resolves the expectations for one variant of c.
func resolveColumn(c *Case, v Variant, serverVer string) (Column, error) {
	w := Want{}
	resolveLayer(&w, c.Want)
	resolveLayer(&w, c.PerVariant.get(v))
	if o := matchingOverride(c, serverVer); o != nil {
		resolveLayer(&w, o.Want)
		resolveLayer(&w, o.PerVariant.get(v))
	}

	col := Column{
		Case:     c,
		Variant:  v,
		Name:     "col_" + c.Name + v.suffix(),
		Nullable: v == Nullable || v == Generated,
	}

	switch {
	case !w.BaseType.Set:
		return Column{}, missingErr(c, v, "BaseType")
	case !w.ColumnType.Set:
		return Column{}, missingErr(c, v, "ColumnType")
	case !w.Kind.Set:
		return Column{}, missingErr(c, v, "Kind")
	}
	if w.Nullable.Set {
		col.Nullable = w.Nullable.Val
	}
	col.BaseType = w.BaseType.Val
	col.TypeSchema = w.TypeSchema.Val
	col.ColumnType = w.ColumnType.Val
	col.TypeParams = *w.TypeParams.Val.Clone()
	col.UnderlyingType = w.UnderlyingType.Val.Clone()
	col.Kind = w.Kind.Val
	if err := resolveRebuild(&col, c, v, w); err != nil {
		return Column{}, err
	}

	col.QueryKind = col.Kind
	if w.KindMismatch.Set {
		m := w.KindMismatch.Val
		switch {
		case !issueRefRx.MatchString(m.Issue):
			return Column{}, errz.Errorf("typetest: case {%s}: variant {%s}: KindMismatch issue {%s} must "+
				"be an issue reference, such as #1388", c.Name, v, m.Issue)
		case m.QueryKind == col.Kind:
			return Column{}, errz.Errorf("typetest: case {%s}: variant {%s}: KindMismatch query kind {%s} "+
				"is the inspect kind, so there's no mismatch to record", c.Name, v, m.QueryKind)
		}
		col.QueryKind = m.QueryKind
	}
	if w.Default.Set {
		col.Default = w.Default.Val
	}
	col.Identity = w.Identity.Val
	col.AutoIncrement = w.AutoIncrement.Val
	col.Generated = v == Generated
	if w.Generated.Set {
		col.Generated = w.Generated.Val
	}
	col.GeneratedExpr = w.GeneratedExpr.Val
	col.Collation = w.Collation

	if w.QueryErr.Set {
		text, unnamed := strings.CutPrefix(w.QueryErr.Val, unnamedQueryErrPrefix)
		if text == "" {
			return Column{}, errz.Errorf("typetest: case {%s}: variant {%s}: QueryErr is set but empty",
				c.Name, v)
		}
		col.QueryErr = Is(text)
		col.QueryErrUnnamed = unnamed
	}

	if (v == Generated || v == Identity) && (w.Zero.Set || w.Val.Set || w.LiteralZero.Set || w.LiteralVal.Set) {
		return Column{}, errz.Errorf("typetest: case {%s}: variant {%s}: Zero, Val, LiteralZero and LiteralVal "+
			"don't apply to a column that isn't inserted: Want.Rows holds its values", c.Name, v)
	}
	if v == Generated {
		// The column is never inserted: each row reads back the value its
		// expression computes, on both the bound and the ddl table.
		switch {
		case !w.GeneratedExpr.Set:
			return Column{}, missingErr(c, v, "GeneratedExpr")
		case !w.Rows.Set:
			return Column{}, missingErr(c, v, "Rows")
		}
		col.GenClause = c.GenClause
		col.Want = w.Rows.Val
		col.LiteralWant = col.Want
		return col, nil
	}
	if v == Identity {
		// The column is never inserted: the database numbers the rows.
		col.Want = [3]any{int64(1), int64(2), int64(3)}
		if w.Rows.Set {
			col.Want = w.Rows.Val
		}
		col.LiteralWant = col.Want
		return col, nil
	}
	if w.Rows.Set {
		return Column{}, errz.Errorf("typetest: case {%s}: variant {%s}: Want.Rows is only for a Generated "+
			"or Identity column", c.Name, v)
	}

	zeroWant, err := expectedValue(c, v, "Zero", c.Zero, w.Zero)
	if err != nil {
		return Column{}, err
	}
	valWant, err := expectedValue(c, v, "Val", c.Val, w.Val)
	if err != nil {
		return Column{}, err
	}

	litZeroWant, litValWant := zeroWant, valWant
	if w.LiteralZero.Set {
		litZeroWant = w.LiteralZero.Val
	}
	if w.LiteralVal.Set {
		litValWant = w.LiteralVal.Val
	}

	if v != Defaulted {
		for _, want := range []any{zeroWant, valWant, litZeroWant, litValWant} {
			if _, ok := want.(Matcher); ok {
				return Column{}, errz.Errorf("typetest: case {%s}: variant {%s}: a Matcher can only be the "+
					"expected value of a Defaulted column", c.Name, v)
			}
		}
	}

	if v == Defaulted {
		// The column is never inserted: every row reads back its default,
		// the SQL literal for Val, on both the bound and the ddl table.
		if !w.Default.Set {
			return Column{}, missingErr(c, v, "Default")
		}
		if _, ok := litValWant.(Matcher); ok && c.DefaultExpr == "" {
			return Column{}, errz.Errorf("typetest: case {%s}: variant {%s}: a Matcher needs DefaultExpr: the "+
				"literal for a Matcher can't be rendered", c.Name, v)
		}
		col.Want = [3]any{litValWant, litValWant, litValWant}
		col.LiteralWant = col.Want
		return col, nil
	}

	col.In = [3]any{c.Zero, c.Val, c.Val}
	col.Want = [3]any{zeroWant, valWant, valWant}
	col.LiteralWant = [3]any{litZeroWant, litValWant, litValWant}
	if v == Nullable {
		col.In[2], col.Want[2], col.LiteralWant[2] = c.NullInput, nil, nil
	}

	return col, nil
}

// resolveRebuild sets col's RebuiltColumnType and RebuildExempt from w,
// which col's case c resolved to for variant v. RebuiltColumnType defaults
// to col.ColumnType.
func resolveRebuild(col *Column, c *Case, v Variant, w Want) error {
	col.RebuiltColumnType = col.ColumnType
	if w.RebuiltColumnType.Set {
		if w.RebuiltColumnType.Val == "" {
			return errz.Errorf("typetest: case {%s}: variant {%s}: RebuiltColumnType is set but empty: "+
				"leave it unset to expect column_type", c.Name, v)
		}
		col.RebuiltColumnType = w.RebuiltColumnType.Val
	}
	if !w.RebuildExempt.Set {
		return nil
	}
	switch {
	case w.RebuildExempt.Val == "":
		return errz.Errorf("typetest: case {%s}: variant {%s}: RebuildExempt is set but empty: "+
			"say why the column is exempt", c.Name, v)
	case !citedIssueRx.MatchString(w.RebuildExempt.Val):
		return errz.Errorf("typetest: case {%s}: variant {%s}: RebuildExempt {%s} cites no issue, "+
			"such as #681", c.Name, v, w.RebuildExempt.Val)
	case w.RebuiltColumnType.Set:
		return errz.Errorf("typetest: case {%s}: variant {%s}: RebuiltColumnType is set on a "+
			"column exempt from the rebuild check", c.Name, v)
	}
	col.RebuildExempt = w.RebuildExempt.Val
	return nil
}

// expectedValue returns the expected record value for an input: the
// expectation if set, otherwise the input itself. A SQL input has no usable
// fallback, so its expectation must be set.
func expectedValue(c *Case, v Variant, field string, in any, want Opt[any]) (any, error) {
	if want.Set {
		return want.Val, nil
	}
	if _, ok := in.(SQL); ok {
		return nil, errz.Errorf(
			"typetest: case {%s}: variant {%s}: %s input is a SQL expression, so its expected value must be set",
			c.Name, v, field,
		)
	}
	return in, nil
}

func missingErr(c *Case, v Variant, field string) error {
	return errz.Errorf("typetest: case {%s}: variant {%s}: expectation %s is not set", c.Name, v, field)
}

// resolveLayer layers src onto dst for Resolve, as layer does, except that
// a src that sets Zero or Val without its literal counterpart first clears
// dst's LiteralZero or LiteralVal: a later layer that says what Zero or Val
// reads back says it for both paths. See Want.LiteralVal.
func resolveLayer(dst *Want, src Want) {
	if src.Zero.Set && !src.LiteralZero.Set {
		dst.LiteralZero = Opt[any]{}
	}
	if src.Val.Set && !src.LiteralVal.Set {
		dst.LiteralVal = Opt[any]{}
	}
	layer(dst, src)
}

// layer copies each set field of src onto dst. The builder methods merge
// with it, field by field, within one layer.
func layer(dst *Want, src Want) {
	setIf(&dst.BaseType, src.BaseType)
	setIf(&dst.ColumnType, src.ColumnType)
	setIf(&dst.TypeSchema, src.TypeSchema)
	setIf(&dst.TypeParams, src.TypeParams)
	setIf(&dst.UnderlyingType, src.UnderlyingType)
	setIf(&dst.RebuiltColumnType, src.RebuiltColumnType)
	setIf(&dst.RebuildExempt, src.RebuildExempt)
	setIf(&dst.Kind, src.Kind)
	setIf(&dst.KindMismatch, src.KindMismatch)
	setIf(&dst.Default, src.Default)
	setIf(&dst.Zero, src.Zero)
	setIf(&dst.Val, src.Val)
	setIf(&dst.LiteralZero, src.LiteralZero)
	setIf(&dst.LiteralVal, src.LiteralVal)
	setIf(&dst.QueryErr, src.QueryErr)
	setIf(&dst.Nullable, src.Nullable)
	setIf(&dst.Identity, src.Identity)
	setIf(&dst.AutoIncrement, src.AutoIncrement)
	setIf(&dst.Generated, src.Generated)
	setIf(&dst.GeneratedExpr, src.GeneratedExpr)
	setIf(&dst.Collation, src.Collation)
	setIf(&dst.Rows, src.Rows)
}

func setIf[T any](dst *Opt[T], src Opt[T]) {
	if src.Set {
		*dst = src
	}
}

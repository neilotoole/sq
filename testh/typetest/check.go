package typetest

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// DiffMeta compares the inspect metadata got with want's expected
// base_type, column_type, kind, nullable, default_value, identity,
// auto_increment, generated and generated_expr, and its collation if
// want.Collation is set. path names the
// inspect path that produced got, e.g. "TableMetadata" or "SourceMetadata".
// It returns one message per mismatched field, or nil if all match. Each
// message names path, the column, its declaration, serverVer and the field.
func DiffMeta(path, serverVer string, got *metadata.Column, want Column) []string {
	var msgs []string
	diff := func(field string, wantVal, gotVal any) {
		if wantVal == gotVal {
			return
		}
		msgs = append(msgs, fmt.Sprintf("%s: column %s (%s) on server %s: %s: want %s, got %s",
			path, want.Name, want.Case.Decl, serverVer, field, fmtVal(wantVal), fmtVal(gotVal)))
	}

	diff("base_type", want.BaseType, got.BaseType)
	diff("column_type", want.ColumnType, got.ColumnType)
	diff("kind", want.Kind, got.Kind)
	diff("nullable", want.Nullable, got.Nullable)
	diff("default_value", want.Default, got.DefaultValue)
	diff("identity", want.Identity, got.Identity)
	diff("auto_increment", want.AutoIncrement, got.AutoIncrement)
	diff("generated", want.Generated, got.Generated)
	diff("generated_expr", want.GeneratedExpr, got.GeneratedExpr)
	if want.Collation.Set {
		diff("collation", want.Collation.Val, got.Collation)
	}
	return msgs
}

// MatchQueryErr returns nil if err, returned by query, matches col's
// expected query error: err is non-nil, and its text contains both col.Name
// and col.QueryErr.Val. Requiring the column name keeps an unrelated error,
// or another column's, from satisfying the expectation. A mention of the
// column inside the query text doesn't count: libsq.QuerySQL wraps an error
// from sending the query with the query itself, which names the column. The
// name matches regardless of case, since some databases (Oracle) report names
// in upper case. If col.QueryErr was set by UnnamedQueryErr, only the text is
// required.
func MatchQueryErr(err error, col Column, query string) error {
	text, unnamed := splitQueryErr(col.QueryErr.Val)
	if err == nil {
		return errz.Errorf("column %s (%s): want query error containing {%s}, got no error",
			col.Name, col.Case.Decl, text)
	}

	msg := err.Error()
	if unnamed {
		if !strings.Contains(msg, text) {
			return errz.Errorf("column %s (%s): want query error containing {%s}, got: %s",
				col.Name, col.Case.Decl, text, msg)
		}
		return nil
	}

	withoutQuery := strings.ToLower(strings.ReplaceAll(msg, query, ""))
	if !strings.Contains(withoutQuery, strings.ToLower(col.Name)) || !strings.Contains(msg, text) {
		return errz.Errorf("column %s (%s): want query error containing {%s} and the column name, got: %s",
			col.Name, col.Case.Decl, text, msg)
	}
	return nil
}

// splitQueryErr returns the expected text of a Want.QueryErr value, and
// whether it was set by UnnamedQueryErr.
func splitQueryErr(val string) (text string, unnamed bool) {
	return strings.CutPrefix(val, unnamedQueryErrPrefix)
}

// fmtVal formats v for a failure message: strings quoted, so that an empty
// value is visible, and everything else via its String method if it has one
// (kind.Kind prints as "int", not 3).
func fmtVal(v any) string {
	if s, ok := v.(string); ok {
		return strconv.Quote(s)
	}
	return fmt.Sprint(v)
}

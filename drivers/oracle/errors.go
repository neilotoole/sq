package oracle

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	goora "github.com/sijms/go-ora/v2/network"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/drivers/oracle/orshared"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// queryError classifies ORA-00904 only when Oracle points at a projected alias in
// GROUP BY or HAVING. ORA-00904 alone could be any misspelled identifier.
func queryError(rc *render.Context, handle, sql string, err error) error {
	const minVersion = "v23.0.0"
	if !semver.IsValid(rc.DBSemver) || semver.Compare(rc.DBSemver, minVersion) >= 0 {
		return err
	}
	ora, ok := errors.AsType[*goora.OracleError](err)
	if !ok || ora.ErrCode != orshared.ErrCodeInvalidIdentifier {
		return err
	}

	// ErrPos counts bytes in the connection's character set. Without
	// knowing that encoding a non-ASCII prefix can put the offset on a
	// different identifier in the UTF-8 SQL. Keep that error unchanged.
	pos := ora.ErrPos()
	if pos <= 0 || pos >= len(sql) || utf8.RuneCountInString(sql[:pos]) != pos {
		return err
	}
	for _, clause := range rc.GroupClauses {
		if pos < clause.Start || pos >= clause.End {
			continue
		}
		if !groupAliasAt(sql[clause.Start:clause.End], pos-clause.Start, clause) {
			return err
		}
		return errz.Err(&driver.FeatureUnavailableError{
			Driver:      drivertype.Oracle,
			Handle:      handle,
			Feature:     "SELECT aliases in " + clause.Name,
			Reason:      driver.ReasonVersion,
			DBMS:        "Oracle",
			DBSemver:    rc.DBSemver,
			MinDBSemver: minVersion,
			Err:         errz.WithHuman(err, strings.TrimSpace(ora.ErrMsg)),
		})
	}
	return err
}

// clauseToken matches quoted literals and identifiers (including doubled
// quotes), function calls and parentheses in a clause rendered by sq.
// The renderer puts no space between a function name and its opening paren.
var clauseToken = regexp.MustCompile(`'(?:[^']|'')*'|"(?:[^"]|"")*"|[a-zA-Z0-9_$#]*\(|\)`)

// groupAliasAt checks just the occurrence Oracle rejected. A name can
// appear both as an aggregate input and as an alias in the same HAVING.
func groupAliasAt(sql string, pos int, clause render.GroupClause) bool {
	var calls []string
	for _, span := range clauseToken.FindAllStringIndex(sql, -1) {
		start, end := span[0], span[1]
		token := sql[start:end]
		if start == pos {
			col := clause.Aliases[token]
			if col == nil || start > 0 && sql[start-1] == '.' ||
				end < len(sql) && sql[end] == '.' {
				return false
			}
			// Window expressions are invalid in both clauses. GROUP BY
			// also rejects aggregates, including native ones such as STDDEV.
			if ast.HasFunc(col, func(fn *ast.FuncNode) bool {
				return strings.EqualFold(fn.FuncName(), ast.FuncNameRowNum) ||
					clause.Name == "GROUP BY" && !scalarCall(fn.FuncName())
			}) {
				return false
			}
			if clause.Name == "GROUP BY" {
				// Limit the diagnostic to standalone grouping keys.
				return len(calls) == 0 && (start == len("GROUP BY ") || strings.HasSuffix(sql[:start], ", ")) &&
					(end == len(sql) || strings.HasPrefix(sql[end:], ", "))
			}
			for _, name := range calls {
				if !scalarCall(name) {
					return false
				}
			}
			return true
		}
		if start > pos {
			return false
		}
		switch token[len(token)-1] {
		case '(':
			calls = append(calls, token[:len(token)-1])
		case ')':
			if len(calls) == 0 {
				return false
			}
			calls = calls[:len(calls)-1]
		}
	}
	return false
}

// scalarCall permits grouping parentheses and known scalar calls.
// Unknown functions may be native or user-defined aggregates.
func scalarCall(name string) bool {
	switch strings.ToLower(name) {
	case "", "abs", "ceil", "floor", "round", "trunc", "mod", "power", "sqrt", "sign",
		"lower", "upper", "length", "substr", "trim", "ltrim", "rtrim", "replace",
		"coalesce", "nullif", "nvl", "nvl2", "greatest", "least", "to_char", "to_number", "cast":
		return true
	default:
		return false
	}
}

// errw wraps Oracle errors, converting them to SQ error types.
func errw(err error) error {
	return orshared.Wrap(err)
}

// hasErrCode checks if error matches Oracle error code.
func hasErrCode(err error, code int) bool {
	return orshared.HasErrCode(err, code)
}

// isErrTableNotExist checks for ORA-00942.
func isErrTableNotExist(err error) bool {
	return orshared.IsErrTableNotExist(err)
}

package oracle

import (
	"errors"
	"strings"

	goora "github.com/sijms/go-ora/v2/network"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/drivers/oracle/orshared"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// queryError adds a hint only when Oracle points at a projected alias in
// GROUP BY or HAVING. ORA-00904 alone could be any misspelled identifier.
func queryError(rc *render.Context, sql string, err error) error {
	if !semver.IsValid(rc.DBSemver) || semver.Compare(rc.DBSemver, "v23.0.0") >= 0 {
		return err
	}
	ora, ok := errors.AsType[*goora.OracleError](err)
	if !ok || ora.ErrCode != orshared.ErrCodeInvalidIdentifier {
		return err
	}

	// ErrPos is a zero-based byte offset into the complete statement,
	// even when the clause belongs to an inner SELECT.
	pos := ora.ErrPos()
	if pos <= 0 || pos >= len(sql) || sql[pos-1] == '.' {
		return err
	}
	for _, alias := range rc.GroupAliases {
		if !strings.HasPrefix(sql[pos:], alias.Identifier) {
			continue
		}
		start := strings.Index(sql, alias.Clause)
		if start < 0 || start != strings.LastIndex(sql, alias.Clause) ||
			pos < start || pos+len(alias.Identifier) > start+len(alias.Clause) {
			continue
		}
		reason := "Oracle before 23ai does not support SELECT aliases in GROUP BY"
		hint := "Group by the input column or expression. Omit a constant key if another key remains."
		if strings.HasPrefix(alias.Clause, "HAVING ") {
			reason = "Oracle before 23ai does not support SELECT aliases in HAVING"
			hint = "Use the original expression in having, for example having(_count(*) > 40) for count:n."
		}
		msg := strings.TrimSpace(ora.ErrMsg) + "\n" + reason + ". " + hint +
			" See https://github.com/neilotoole/sq/issues/1913"
		return errz.WithHuman(errz.Wrap(err, reason), msg)
	}
	return err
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

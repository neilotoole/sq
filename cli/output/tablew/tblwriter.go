package tablew

import (
	"fmt"
	"io"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

var _ output.TblWriter = (*tblWriter)(nil)

type tblWriter struct {
	out io.Writer
	pr  *output.Printing
}

// NewTblWriter returns an output.TblWriter.
func NewTblWriter(out io.Writer, pr *output.Printing) output.TblWriter {
	pr = pr.Scoped(theme.ScopeTable)
	return &tblWriter{out: out, pr: pr}
}

// Copied implements output.TblWriter.
func (w *tblWriter) Copied(result output.TblCopyResult) error {
	msg := fmt.Sprintf("Copied table: %s.%s --> %s.%s",
		result.Target, result.FromTable, result.Target, result.ToTable)
	if result.DataCopied {
		switch {
		case result.RowsAffected == nil:
			msg += " (rows copied: unsupported)"
		case *result.RowsAffected == 1:
			msg += " (1 row copied)"
		default:
			msg += fmt.Sprintf(" (%d rows copied)", *result.RowsAffected)
		}
	}
	_, err := fmt.Fprintln(w.out, msg)
	return err
}

// Truncated implements output.TblWriter.
func (w *tblWriter) Truncated(results []output.TblTruncateResult) error {
	for _, result := range results {
		var msg string
		if result.RowsAffected == nil {
			msg = fmt.Sprintf("Truncated %s.%s", result.Target, result.Table)
		} else {
			msg = stringz.Plu(fmt.Sprintf("Truncated %d row(s) from %s.%s",
				*result.RowsAffected, result.Target, result.Table), int(*result.RowsAffected))
		}
		if _, err := fmt.Fprintln(w.out, msg); err != nil {
			return err
		}
	}
	return nil
}

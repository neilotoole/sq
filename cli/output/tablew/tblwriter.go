package tablew

import (
	"fmt"
	"io"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/errz"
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
	return w.println(msg)
}

// Truncated implements output.TblWriter. It writes the result immediately, so
// that it isn't lost if the process is killed while truncating a later table.
func (w *tblWriter) Truncated(result output.TblTruncateResult) error {
	if result.RowsAffected == nil {
		return w.println(fmt.Sprintf("Truncated %s.%s", result.Target, result.Table))
	}
	return w.println(stringz.Plu(fmt.Sprintf("Truncated %d row(s) from %s.%s",
		*result.RowsAffected, result.Target, result.Table), int(*result.RowsAffected)))
}

// TruncateDone implements output.TblWriter. It is no-op.
func (w *tblWriter) TruncateDone() error {
	return nil
}

func (w *tblWriter) println(msg string) error {
	_, err := fmt.Fprintln(w.out, msg)
	return errz.Wrap(err, "write output")
}

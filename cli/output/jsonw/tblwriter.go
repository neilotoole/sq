package jsonw

import (
	"io"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
)

var _ output.TblWriter = (*tblWriter)(nil)

type tblWriter struct {
	out       io.Writer
	pr        *output.Printing
	truncated []output.TblTruncateResult
}

// NewTblWriter returns an output.TblWriter.
func NewTblWriter(out io.Writer, pr *output.Printing) output.TblWriter {
	pr = pr.Scoped(theme.ScopeJSON)
	return &tblWriter{out: out, pr: pr}
}

// Copied implements output.TblWriter.
func (w *tblWriter) Copied(result output.TblCopyResult) error {
	return writeJSON(w.out, w.pr, result)
}

// Truncated implements output.TblWriter. It holds the result until
// TruncateDone, because the output is a single JSON array.
func (w *tblWriter) Truncated(result output.TblTruncateResult) error {
	w.truncated = append(w.truncated, result)
	return nil
}

// TruncateDone implements output.TblWriter.
func (w *tblWriter) TruncateDone() error {
	if len(w.truncated) == 0 {
		return nil
	}
	return writeJSON(w.out, w.pr, w.truncated)
}

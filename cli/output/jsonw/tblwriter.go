package jsonw

import (
	"io"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
)

var _ output.TblWriter = (*tblWriter)(nil)

type tblWriter struct {
	out io.Writer
	pr  *output.Printing
}

// NewTblWriter returns an output.TblWriter.
func NewTblWriter(out io.Writer, pr *output.Printing) output.TblWriter {
	pr = pr.Scoped(theme.ScopeJSON)
	return &tblWriter{out: out, pr: pr}
}

// Copied implements output.TblWriter.
func (w *tblWriter) Copied(result output.TblCopyResult) error {
	type copyOutput struct {
		From       string `json:"from"`
		To         string `json:"to"`
		Data       bool   `json:"data"`
		RowsCopied *int64 `json:"rows_copied"`
	}
	return writeJSON(w.out, w.pr, copyOutput{
		From:       result.From,
		To:         result.To,
		Data:       result.Data,
		RowsCopied: result.RowsCopied,
	})
}

// Truncated implements output.TblWriter.
func (w *tblWriter) Truncated(results []output.TblTruncateResult) error {
	type truncateOutput struct {
		Target       string `json:"target"`
		Table        string `json:"table"`
		RowsAffected *int64 `json:"rows_affected"`
	}
	out := make([]truncateOutput, len(results))
	for i, result := range results {
		out[i] = truncateOutput{
			Target:       result.Target,
			Table:        result.Table,
			RowsAffected: result.RowsAffected,
		}
	}
	return writeJSON(w.out, w.pr, out)
}

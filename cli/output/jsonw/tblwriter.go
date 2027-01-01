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
	type copyOutput struct { //nolint:govet // The field order is that of the output.
		Target       string `json:"target"`
		FromTable    string `json:"from_table"`
		ToTable      string `json:"to_table"`
		DataCopied   bool   `json:"data_copied"`
		RowsAffected *int64 `json:"rows_affected"`
	}
	return writeJSON(w.out, w.pr, copyOutput{
		Target:       result.Target,
		FromTable:    result.FromTable,
		ToTable:      result.ToTable,
		DataCopied:   result.DataCopied,
		RowsAffected: result.RowsAffected,
	})
}

// Truncated implements output.TblWriter.
func (w *tblWriter) Truncated(results []output.TblTruncateResult) error {
	type truncateOutput struct { //nolint:govet // The field order is that of the output.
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

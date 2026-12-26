package jsonw

import (
	"context"
	"io"
	"time"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
)

var _ output.StmtExecWriter = (*stmtExecWriter)(nil)

type stmtExecWriter struct {
	out io.Writer
	pr  *output.Printing
}

// NewStmtExecWriter returns an output.StmtExecWriter.
func NewStmtExecWriter(out io.Writer, pr *output.Printing) output.StmtExecWriter {
	pr = pr.Scoped(theme.ScopeJSON)
	return &stmtExecWriter{
		out: out,
		pr:  pr,
	}
}

// StmtExecuted implements output.StmtExecWriter.
func (w *stmtExecWriter) StmtExecuted(_ context.Context, target *source.Source, affected int64, _ time.Duration) error {
	type stmtOutput struct {
		Target       string `json:"target" yaml:"target"`
		RowsAffected int64  `json:"rows_affected" yaml:"rows_affected"`
	}

	return writeJSON(w.out, w.pr, stmtOutput{
		Target:       target.Handle,
		RowsAffected: affected,
	})
}

// ScriptExecuted implements output.StmtExecWriter.
func (w *stmtExecWriter) ScriptExecuted(_ context.Context, target *source.Source, stmts int, affected int64,
	_ time.Duration,
) error {
	type scriptOutput struct { //nolint:govet // The field order is that of the output.
		Target       string `json:"target" yaml:"target"`
		Statements   int    `json:"statements" yaml:"statements"`
		RowsAffected *int64 `json:"rows_affected,omitempty" yaml:"rows_affected,omitempty"`
	}

	out := scriptOutput{Target: target.Handle, Statements: stmts}
	if affected != dialect.RowsAffectedUnsupported {
		out.RowsAffected = &affected
	}
	return writeJSON(w.out, w.pr, out)
}

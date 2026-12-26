package tablew

import (
	"context"
	"fmt"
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
	pr = pr.Scoped(theme.ScopeTable)
	return &stmtExecWriter{
		out: out,
		pr:  pr,
	}
}

// StmtExecuted implements output.StmtExecWriter.
func (w *stmtExecWriter) StmtExecuted(_ context.Context, _ *source.Source,
	affected int64, elapsed time.Duration,
) error {
	s := w.count(affected, "row") + w.pr.Normal.Sprint(" affected")
	if affected == dialect.RowsAffectedUnsupported {
		s = w.pr.Muted.Sprint("rows affected: unsupported")
	}
	return w.println(s, elapsed)
}

// ScriptExecuted implements output.StmtExecWriter.
func (w *stmtExecWriter) ScriptExecuted(_ context.Context, _ *source.Source,
	stmts int, affected int64, elapsed time.Duration,
) error {
	s := w.count(int64(stmts), "statement") + w.pr.Normal.Sprint(" executed")
	if affected != dialect.RowsAffectedUnsupported {
		s += w.pr.Normal.Sprint(", ") + w.count(affected, "row") + w.pr.Normal.Sprint(" affected")
	}
	return w.println(s, elapsed)
}

// count returns n followed by noun, which is made plural unless n is 1.
func (w *stmtExecWriter) count(n int64, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return w.pr.Number.Sprintf("%d", n) + w.pr.Normal.Sprint(" "+noun)
}

// println prints s, with the elapsed time if verbose.
func (w *stmtExecWriter) println(s string, elapsed time.Duration) error {
	if w.pr.Verbose {
		s += w.pr.Muted.Sprintf(" in %v", elapsed.Round(time.Millisecond))
	}

	_, err := fmt.Fprintln(w.out, s)
	return err
}

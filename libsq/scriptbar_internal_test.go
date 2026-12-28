package libsq

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

// countBar is a progress.Bar that only counts.
type countBar struct {
	progress.Bar
	n int
}

func (b *countBar) Incr(n int) { b.n += n }

// TestScriptBar_copyData verifies that the bar advances as the data of a COPY is
// read, and that the data isn't counted twice.
func TestScriptBar_copyData(t *testing.T) {
	const (
		before = "SELECT 1;\nCOPY t FROM STDIN;\n"
		data   = "1\n2\n"
		copied = before + data + "\\.\n"
		script = copied + "SELECT 2;"
	)
	count := &countBar{}
	bar := &scriptBar{Bar: count, size: int64(len(script))}
	sp := sqlsplit.New(strings.NewReader(script), sqlsplit.Postgres())
	next := func() sqlsplit.Stmt {
		stmt, err := sp.Next()
		require.NoError(t, err)
		return stmt
	}

	next()
	bar.stmtDone(sp.Offset())
	require.Equal(t, len("SELECT 1;"), count.n)

	r := bar.copyReader(next().CopyData)
	_, err := io.ReadFull(r, make([]byte, 2))
	require.NoError(t, err)
	require.Equal(t, len("SELECT 1;")+2, count.n)
	_, err = io.Copy(io.Discard, r)
	require.NoError(t, err)
	require.Equal(t, len("SELECT 1;")+len(data), count.n)
	bar.stmtDone(sp.Offset())
	require.Equal(t, len(copied), count.n)

	next()
	bar.stmtDone(sp.Offset())
	require.Equal(t, len(script), count.n)
}

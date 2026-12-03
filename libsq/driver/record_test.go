package driver_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
)

// TestStmtExecer_Close_NilStmt verifies that StmtExecer.Close is
// nil-safe when constructed with a nil *sql.Stmt. This supports
// drivers (e.g. ClickHouse) that bypass PrepareContext() and pass
// nil for stmt to NewStmtExecer.
func TestStmtExecer_Close_NilStmt(t *testing.T) {
	execer := driver.NewStmtExecer(nil, nil, nil, nil)
	err := execer.Close()
	require.NoError(t, err)
}

// TestStmtExecer_ExecAfterClose verifies that Exec fails after Close without
// invoking the exec func, which need not use the statement that Close closes.
// See https://github.com/neilotoole/sq/issues/1379.
func TestStmtExecer_ExecAfterClose(t *testing.T) {
	var calls int
	execFn := func(context.Context, ...any) (int64, error) {
		calls++
		return 1, nil
	}

	execer := driver.NewStmtExecer(nil, nil, execFn, nil)
	affected, err := execer.Exec(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(1), affected)
	require.Equal(t, 1, calls)

	require.NoError(t, execer.Close())
	affected, err = execer.Exec(context.Background())
	require.Error(t, err)
	require.Zero(t, affected)
	require.Equal(t, 1, calls, "exec func invoked after Close")

	// Close is idempotent.
	require.NoError(t, execer.Close())
}

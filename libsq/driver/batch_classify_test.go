package driver_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq/driver"
)

// TestDefaultExecErrClassifier verifies the classification used when a
// driver supplies no classifier: a failure after submission is unconfirmed,
// and one before it is local.
func TestDefaultExecErrClassifier(t *testing.T) {
	err := errors.New("exec failed")
	require.Equal(t, driver.ExecErrUnconfirmed, driver.DefaultExecErrClassifier(err, true))
	require.Equal(t, driver.ExecErrLocal, driver.DefaultExecErrClassifier(err, false))
}

// TestNewBatchInsert_LowLevelAccessors verifies the accessors of a
// BatchInsert from the low-level constructor, as ClickHouse's batch inserter
// uses: Acknowledged reports the written counter, Unconfirmed is 0, InFlight
// is false, and Cancel is a safe no-op.
func TestNewBatchInsert_LowLevelAccessors(t *testing.T) {
	recCh := make(chan []any)
	errCh := make(chan error)
	written := atomic.NewInt64(0)
	bi := driver.NewBatchInsert(recCh, errCh, written, nil)

	written.Add(7)
	require.Equal(t, int64(7), bi.Written())
	require.Equal(t, int64(7), bi.Acknowledged())
	require.Zero(t, bi.Unconfirmed())
	require.False(t, bi.InFlight())
	require.NotPanics(t, bi.Cancel)
	require.NotPanics(t, bi.Cancel)
}

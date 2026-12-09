package libsq_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// panicGrip wraps a driver.Grip, and returns a SQLDriver whose
// NewRecordFunc panics.
type panicGrip struct {
	driver.Grip
}

func (g panicGrip) SQLDriver() driver.SQLDriver {
	return panicDriver{SQLDriver: g.Grip.SQLDriver()}
}

// panicDriver wraps a driver.SQLDriver, and returns a NewRecordFunc that
// panics.
type panicDriver struct {
	driver.SQLDriver
}

func (d panicDriver) RecordMeta(ctx context.Context, colTypes []*sql.ColumnType, hints map[int]kind.Kind) (
	record.Meta, driver.NewRecordFunc, error,
) {
	recMeta, _, err := d.SQLDriver.RecordMeta(ctx, colTypes, hints)
	if err != nil {
		return nil, nil, err
	}

	return recMeta, func([]any) (record.Record, error) {
		panic("conversion bug")
	}, nil
}

// TestQuerySQL_RecordFuncPanic verifies that a panic in a driver's
// NewRecordFunc fails the query with an error, and doesn't crash sq (gh1684).
func TestQuerySQL_RecordFuncPanic(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.Duck)
	grip := panicGrip{Grip: th.Open(src)}

	sink := &testh.RecordSink{}
	recw := output.NewRecordWriterAdapter(th.Context, sink)
	err := libsq.QuerySQL(th.Context, grip, nil, recw, nil, "SELECT * FROM actor")
	if err == nil {
		_, err = recw.Wait()
	}
	require.Error(t, err)
	require.Contains(t, err.Error(), sakila.Duck)
	require.Contains(t, err.Error(), "conversion bug")
	require.Empty(t, sink.Recs)
}

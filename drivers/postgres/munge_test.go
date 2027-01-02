package postgres_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/postgres"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/testh"
)

// TestNewInsertMungeFunc verifies that a time is converted to UTC only for a
// datetime column. A DATE column gets the value's own date.
func TestNewInsertMungeFunc(t *testing.T) {
	tm := time.Date(2024, 7, 15, 22, 34, 56, 123456000, time.FixedZone("", -4*60*60))
	destMeta := testh.NewRecordMeta(
		[]string{"ts", "ts_null", "ts_text", "d", "txt"},
		[]kind.Kind{kind.Datetime, kind.Datetime, kind.Datetime, kind.Date, kind.Text},
	)

	rec := record.Record{tm, nil, "2024-07-15 22:34:56-04:00", tm, tm}
	require.NoError(t, postgres.NewInsertMungeFunc("t", destMeta)(rec))
	require.Equal(t, record.Record{
		time.Date(2024, 7, 16, 2, 34, 56, 123456000, time.UTC), nil, "2024-07-15 22:34:56-04:00", tm, tm,
	}, rec)

	require.Error(t, postgres.NewInsertMungeFunc("t", destMeta)(record.Record{tm}), "wrong number of values")
}

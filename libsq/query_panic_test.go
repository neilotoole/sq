package libsq_test

import (
	"context"
	"database/sql"
	"errors"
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
// NewRecordFunc panics with val when it converts row number panicRow
// (1-based).
type panicGrip struct {
	driver.Grip
	panicRow int
	val      any
}

func (g panicGrip) SQLDriver() driver.SQLDriver {
	return panicDriver{SQLDriver: g.Grip.SQLDriver(), panicRow: g.panicRow, val: g.val}
}

// panicDriver wraps a driver.SQLDriver, and returns a NewRecordFunc that
// panics with val when it converts row number panicRow (1-based).
type panicDriver struct {
	driver.SQLDriver
	panicRow int
	val      any
}

func (d panicDriver) RecordMeta(ctx context.Context, colTypes []*sql.ColumnType, hints map[int]kind.Kind) (
	record.Meta, driver.NewRecordFunc, error,
) {
	recMeta, newRecFn, err := d.SQLDriver.RecordMeta(ctx, colTypes, hints)
	if err != nil {
		return nil, nil, err
	}

	var n int
	return recMeta, func(row []any) (record.Record, error) {
		n++
		if n == d.panicRow {
			panic(d.val)
		}
		return newRecFn(row)
	}, nil
}

var errConversionBug = errors.New("conversion bug")

// TestQuerySQL_RecordFuncPanic verifies that a panic in a driver's
// NewRecordFunc fails the query with an error, and doesn't crash sq (gh1684).
func TestQuerySQL_RecordFuncPanic(t *testing.T) {
	testCases := []struct {
		name     string
		panicRow int
		val      any
	}{
		{"row1/string", 1, "conversion bug"},
		{"row2/string", 2, "conversion bug"},
		{"row1/error", 1, errConversionBug},
		{"row2/error", 2, errConversionBug},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(sakila.Duck)
			grip := panicGrip{Grip: th.Open(src), panicRow: tc.panicRow, val: tc.val}

			sink := &testh.RecordSink{}
			recw := output.NewRecordWriterAdapter(th.Context, sink)
			err := libsq.QuerySQL(th.Context, grip, nil, recw, nil, "SELECT * FROM actor ORDER BY actor_id")
			require.Error(t, err)
			require.Contains(t, err.Error(), "query against "+sakila.Duck+": convert row: panic: conversion bug")
			if _, ok := tc.val.(error); ok {
				require.ErrorIs(t, err, errConversionBug)
			}
		})
	}
}

// TestQuerySQL_RecordFuncPanicNil verifies that panic(nil) in a driver's
// NewRecordFunc also fails the query. With GODEBUG=panicnil=1, recover returns
// nil for panic(nil), and the query must not treat the nil record it gets as
// the end of the results (gh1684).
func TestQuerySQL_RecordFuncPanicNil(t *testing.T) {
	t.Setenv("GODEBUG", "panicnil=1")

	th := testh.New(t)
	src := th.Source(sakila.Duck)
	grip := panicGrip{Grip: th.Open(src), panicRow: 2, val: nil}

	sink := &testh.RecordSink{}
	recw := output.NewRecordWriterAdapter(th.Context, sink)
	err := libsq.QuerySQL(th.Context, grip, nil, recw, nil, "SELECT * FROM actor ORDER BY actor_id")
	require.Error(t, err)
	require.Contains(t, err.Error(), "query against "+sakila.Duck+": convert row: panic: <nil>")
}

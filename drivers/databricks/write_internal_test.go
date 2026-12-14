package databricks

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	dbsqlerr "github.com/databricks/databricks-sql-go/v2/errors"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// planOne returns the bind of a single column name of type fullType.
func planOne(t *testing.T, name, fullType string) colBind {
	t.Helper()
	plan, err := planFor([]destCol{newDestCol(context.Background(), name, fullType)})
	require.NoError(t, err)
	require.Len(t, plan, 1)
	return plan[0]
}

func TestNewDestCol(t *testing.T) {
	ctx := context.Background()
	col := newDestCol(ctx, "c", "decimal(5,2)")
	require.Equal(t, destCol{Name: "c", FullType: "decimal(5,2)", Kind: kind.Decimal, Precision: 5, Scale: 2}, col)

	col = newDestCol(ctx, "c", "varchar(10)")
	require.Equal(t, kind.Text, col.Kind)
	require.Zero(t, col.Precision)

	col = newDestCol(ctx, "c", "timestamp_ntz")
	require.Equal(t, kind.Datetime, col.Kind)
	require.False(t, col.HasNullable)

	// DESCRIBE TABLE reports a collated STRING with its collation.
	col = newDestCol(ctx, "c", "string collate UTF8_LCASE")
	require.Equal(t, kind.Text, col.Kind)
	require.Equal(t, "string collate UTF8_LCASE", col.FullType)
}

func TestBaseTypeName(t *testing.T) {
	testCases := map[string]string{
		"string":                           "STRING",
		"string collate UTF8_LCASE":        "STRING",
		"STRING COLLATE UNICODE_CI_AI":     "STRING",
		"decimal(5,2)":                     "DECIMAL",
		"array<string collate UTF8_LCASE>": "ARRAY",
		"varchar(10)":                      "VARCHAR",
		"interval day to second":           "INTERVAL DAY TO SECOND",
		" int ":                            "INT",
	}
	for in, want := range testCases {
		require.Equal(t, want, baseTypeName(in), in)
	}
}

func TestPlanFor(t *testing.T) {
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	require.NoError(t, err)
	cairo, err := time.LoadLocation("Africa/Cairo")
	require.NoError(t, err)

	// 2024-03-05 01:00 in Tokyo is 2024-03-04 in UTC.
	tokyoTime := time.Date(2024, 3, 5, 1, 2, 3, 123456789, tokyo)
	// Africa/Cairo skipped local midnight on 2023-04-28 (DST).
	cairoGap := time.Date(2023, 4, 28, 0, 0, 0, 0, cairo)

	testCases := []struct {
		name     string
		fullType string
		wantPH   string
		in       any
		want     any
	}{
		{"bin", "binary", "unhex(?)", []byte{0x00, 0xff, 0x10}, "00ff10"},
		{"bin_empty", "binary", "unhex(?)", []byte{}, ""},
		{"bin_nil", "binary", "unhex(?)", nil, nil},
		{"bin_str", "binary", "unhex(?)", "ab", "6162"},
		{"ntz", "timestamp_ntz", "CAST(? AS TIMESTAMP_NTZ)", tokyoTime, "2024-03-05 01:02:03.123456"},
		{"ntz_str", "timestamp_ntz", "CAST(? AS TIMESTAMP_NTZ)", "2024-03-05 01:02:03", "2024-03-05 01:02:03"},
		{"ntz_nil", "timestamp_ntz", "CAST(? AS TIMESTAMP_NTZ)", nil, nil},
		{"ts", "timestamp", "?", tokyoTime, tokyoTime.UTC()},
		{"ts_str", "timestamp", "?", "2024-03-05 01:02:03", "2024-03-05 01:02:03"},
		{"date", "date", "CAST(? AS DATE)", tokyoTime, "2024-03-05"},
		{"date_cairo_gap", "date", "CAST(? AS DATE)", cairoGap, "2023-04-28"},
		{"date_str", "date", "CAST(? AS DATE)", "2024-03-05", "2024-03-05"},
		{"time", "time(6)", "CAST(? AS TIME(6))", time.Date(1, 1, 1, 9, 15, 0, 123456789, time.UTC), "09:15:00.123456"},
		{"time_whole", "time", "CAST(? AS TIME)", time.Date(1, 1, 1, 9, 15, 0, 0, time.UTC), "09:15:00"},
		{"time_3", "TIME(3)", "CAST(? AS TIME(3))", time.Date(1, 1, 1, 9, 15, 0, 123456789, time.UTC), "09:15:00.123456"},
		{"time_0", "time(0)", "CAST(? AS TIME(0))", "09:15:00.5", "09:15:00.5"},
		// A time.Time's own wall clock, not UTC's.
		{"time_tokyo", "time", "CAST(? AS TIME)", tokyoTime, "01:02:03.123456"},
		{"time_str", "time", "CAST(? AS TIME)", "09:15:00", "09:15:00"},
		{"time_nil", "time", "CAST(? AS TIME)", nil, nil},
		{"dec", "decimal(5,2)", "CAST(? AS DECIMAL(5,2))", decimal.RequireFromString("123.45"), "123.45"},
		{"dec_beyond_scale", "decimal(5,2)", "CAST(? AS DECIMAL(5,2))", decimal.RequireFromString("1.234"), "1.234"},
		{"dec_neg", "decimal(5,2)", "CAST(? AS DECIMAL(5,2))", decimal.RequireFromString("-999.99"), "-999.99"},
		{"dec_str", "decimal(5,2)", "CAST(? AS DECIMAL(5,2))", "123.45", "123.45"},
		{"dec_int", "decimal(5,2)", "CAST(? AS DECIMAL(5,2))", int64(123), "123"},
		{"dec_float", "decimal(5,2)", "CAST(? AS DECIMAL(5,2))", 1.5, "1.5"},
		{"dec_nil", "decimal(5,2)", "CAST(? AS DECIMAL(5,2))", nil, nil},
		{"dec_38_0", "decimal(38,0)", "CAST(? AS DECIMAL(38,0))", int64(7), "7"},
		{"tinyint", "tinyint", "CAST(? AS TINYINT)", int64(7), int64(7)},
		{"smallint", "smallint", "CAST(? AS SMALLINT)", int64(7), int64(7)},
		{"int", "int", "CAST(? AS INT)", int64(7), int64(7)},
		{"bigint", "bigint", "CAST(? AS BIGINT)", int64(7), int64(7)},
		{"float", "float", "CAST(? AS FLOAT)", 1.5, 1.5},
		{"double", "double", "CAST(? AS DOUBLE)", 1.5, 1.5},
		{"bool", "boolean", "CAST(? AS BOOLEAN)", true, true},
		{"int_nil", "int", "CAST(? AS INT)", nil, nil},
		{"string", "string", "?", "héllo", "héllo"},
		{"string_bytes", "string", "?", []byte("héllo"), "héllo"},
		{"string_nil", "string", "?", nil, nil},
		{"varchar", "varchar(10)", "?", "abc", "abc"},
		{"char", "char(3)", "?", "abc", "abc"},
		{"string_collated", "string collate UTF8_LCASE", "?", []byte("abc"), "abc"},
		// A time.Time in a STRING column is UTC RFC 3339 text, whatever the
		// session time zone.
		{"string_time", "string", "?", tokyoTime, "2024-03-04T16:02:03.123456789Z"},
		{"string_time_whole", "string", "?", tokyoTime.Truncate(time.Second), "2024-03-04T16:02:03Z"},
		{"varchar_time", "varchar(40)", "?", tokyoTime, "2024-03-04T16:02:03.123456789Z"},
		{"char_time", "char(30)", "?", tokyoTime, "2024-03-04T16:02:03.123456789Z"},
		{"string_collated_time", "string collate UTF8_LCASE", "?", tokyoTime, "2024-03-04T16:02:03.123456789Z"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			b := planOne(t, "c_"+tc.name, tc.fullType)
			require.Equal(t, tc.wantPH, b.placeholder)
			got, err := b.convert(tc.in)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}

	t.Run("ts_is_utc", func(t *testing.T) {
		got, err := planOne(t, "c", "timestamp").convert(tokyoTime)
		require.NoError(t, err)
		gotTime, ok := got.(time.Time)
		require.True(t, ok)
		require.Equal(t, time.UTC, gotTime.Location())
		require.True(t, gotTime.Equal(tokyoTime))
	})
}

// TestPlanFor_Refused checks the values and columns that sq refuses to
// bind, and that the errors name the column and type but never the value.
func TestPlanFor_Refused(t *testing.T) {
	const secretish = "1234"

	t.Run("decimal_overflow", func(t *testing.T) {
		b := planOne(t, "c_dec", "decimal(5,2)")
		for _, v := range []any{
			decimal.RequireFromString("1234.5"),
			decimal.RequireFromString("-1234.5"),
			decimal.RequireFromString("999.995"), // Rounds to 1000.00.
			"1234.5",
			int64(1234),
			float64(1234.5),
		} {
			_, err := b.convert(v)
			require.Error(t, err, "%v", v)
			require.Contains(t, err.Error(), "c_dec")
			require.Contains(t, err.Error(), "DECIMAL(5,2)")
			require.NotContains(t, err.Error(), secretish)
			require.True(t, isBindError(err))
		}
	})

	t.Run("binary_wrong_type", func(t *testing.T) {
		_, err := planOne(t, "c_bin", "binary").convert(int64(1234))
		require.Error(t, err)
		require.Contains(t, err.Error(), "c_bin")
		require.Contains(t, err.Error(), "BINARY")
		require.NotContains(t, err.Error(), secretish)
		require.True(t, isBindError(err))
	})

	for _, fullType := range []string{
		"array<int>", "map<string,int>", "struct<a:int>", "variant",
		"geometry(0)", "GEOMETRY(ANY)", "geography(4326)",
	} {
		t.Run(fullType, func(t *testing.T) {
			cols := []destCol{
				newDestCol(context.Background(), "c_ok", "int"),
				newDestCol(context.Background(), "c_refused", fullType),
			}
			_, err := planFor(cols)
			require.Error(t, err)
			require.Contains(t, err.Error(), "c_refused")
			require.Contains(t, err.Error(), baseTypeName(fullType))
			require.True(t, isBindError(err))
		})
	}
}

func TestDecimalFits(t *testing.T) {
	maxFraction := "0." + strings.Repeat("9", 38)
	for _, tc := range []struct {
		name      string
		value     string
		precision int
		scale     int
		want      bool
	}{
		{"below_min_scale", "0", 1, -1, false},
		{"min_scale", "9.4", 1, 0, true},
		{"min_scale_rounds_out_of_range", "9.5", 1, 0, false},
		{"max_scale", maxFraction, 38, 38, true},
		{"max_scale_rounds_out_of_range", maxFraction + "5", 38, 38, false},
		{"above_max_scale", "0", 39, 39, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := decimal.RequireFromString(tc.value)
			require.Equal(t, tc.want, decimalFits(d, tc.precision, tc.scale))
		})
	}

	t.Run("reject_wrapping_scale", func(t *testing.T) {
		if strconv.IntSize != 64 {
			t.Skip("scale 1 << 32 requires a 64-bit int")
		}

		scale := 1
		scale <<= 32
		require.False(t, decimalFits(decimal.NewFromInt(7), 1, scale))
	})
}

func TestBindPlan_Convert(t *testing.T) {
	ctx := context.Background()
	plan, err := planFor([]destCol{newDestCol(ctx, "a", "int"), newDestCol(ctx, "b", "binary")})
	require.NoError(t, err)

	args := []any{int64(1), []byte{1}, int64(2), nil}
	got, err := plan.convert(args)
	require.NoError(t, err)
	require.Equal(t, []any{int64(1), "01", int64(2), nil}, got)
	require.Equal(t, []byte{1}, args[1], "args unchanged")

	_, err = plan.convert([]any{int64(1)})
	require.Error(t, err)

	// For an update, only the SET values are converted.
	got, err = plan.convertSet([]any{int64(1), []byte{2}, []byte{3}})
	require.NoError(t, err)
	require.Equal(t, []any{int64(1), "02", []byte{3}}, got)

	_, err = plan.convertSet([]any{int64(1)})
	require.Error(t, err)
}

// TestStmtExecFunc_ConversionIsLocal checks that a value that fails
// conversion fails the exec func before the statement is executed, and that
// the error is classified as local even though the batch inserter reports
// it as submitted.
func TestStmtExecFunc_ConversionIsLocal(t *testing.T) {
	plan, err := planFor([]destCol{newDestCol(context.Background(), "c_dec", "decimal(5,2)")})
	require.NoError(t, err)

	// The stmt is nil: conversion fails before it's used.
	execFn := newStmtExecFunc(nil, plan.convert)
	_, err = execFn(context.Background(), decimal.RequireFromString("1234.5"))
	require.Error(t, err)

	classify := (&driveri{}).ExecErrClassifier()
	require.Equal(t, driver.ExecErrLocal, classify(err, true))
}

func TestInsertSQL(t *testing.T) {
	ctx := context.Background()
	cols := []destCol{
		newDestCol(ctx, "a", "int"),
		newDestCol(ctx, "b", "binary"),
		newDestCol(ctx, "c`d", "string"),
	}
	plan, err := planFor(cols)
	require.NoError(t, err)

	got := insertSQL("t", cols, plan, 1)
	require.Equal(t, "INSERT INTO `t` (`a`, `b`, `c``d`) VALUES (CAST(? AS INT), unhex(?), ?)", got)

	got = insertSQL("t", cols, plan, 2)
	require.Equal(t, "INSERT INTO `t` (`a`, `b`, `c``d`) VALUES "+
		"(CAST(? AS INT), unhex(?), ?), (CAST(? AS INT), unhex(?), ?)", got)

	got = updateSQL("t", cols, plan, "a = ?")
	require.Equal(t, "UPDATE `t` SET `a` = CAST(? AS INT), `b` = unhex(?), `c``d` = ? WHERE a = ?", got)

	got = updateSQL("t", cols, plan, "")
	require.Equal(t, "UPDATE `t` SET `a` = CAST(? AS INT), `b` = unhex(?), `c``d` = ?", got)
}

func TestSelectDestCols(t *testing.T) {
	ctx := context.Background()
	all := []destCol{newDestCol(ctx, "a", "int"), newDestCol(ctx, "b", "string"), newDestCol(ctx, "c", "date")}

	got, err := selectDestCols(all, []string{"C", "a"})
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "c", got[0].Name)
	require.Equal(t, "a", got[1].Name)

	_, err = selectDestCols(all, []string{"nope"})
	require.Error(t, err)
}

func TestDestMeta(t *testing.T) {
	ctx := context.Background()
	notNull := newDestCol(ctx, "a", "int")
	notNull.Nullable, notNull.HasNullable = false, true
	meta := destMeta([]destCol{notNull, newDestCol(ctx, "b", "decimal(5,2)")})
	require.Len(t, meta, 2)
	require.Equal(t, "a", meta[0].Name())
	require.Equal(t, kind.Int, meta[0].Kind())
	nullable, ok := meta[0].Nullable()
	require.True(t, ok)
	require.False(t, nullable)
	_, ok = meta[1].Nullable()
	require.False(t, ok)
	p, s, ok := meta[1].DecimalSize()
	require.True(t, ok)
	require.Equal(t, int64(5), p)
	require.Equal(t, int64(2), s)
}

func TestMungeFunc(t *testing.T) {
	ctx := context.Background()
	notNullInt := newDestCol(ctx, "a", "int")
	notNullInt.Nullable, notNullInt.HasNullable = false, true
	notNullStr := newDestCol(ctx, "s2", "string")
	notNullStr.Nullable, notNullStr.HasNullable = false, true
	meta := destMeta([]destCol{
		notNullInt,
		newDestCol(ctx, "b", "int"),
		newDestCol(ctx, "s", "string"),
		notNullStr,
		newDestCol(ctx, "d", "date"),
		newDestCol(ctx, "sc", "string collate UTF8_LCASE"),
	})
	munge := mungeFunc("t", meta)

	empty := ""
	rec := record.Record{nil, "", "", nil, &empty, ""}
	require.NoError(t, munge(rec))
	require.Nil(t, rec[0], "nil stays nil for a NOT NULL column")
	require.Nil(t, rec[1], `"" to nil for a non-text column`)
	require.Equal(t, "", rec[2], `"" kept for a text column`)
	require.Nil(t, rec[3], "nil stays nil for a NOT NULL text column")
	require.Nil(t, rec[4], `*"" to nil for a non-text column`)
	require.Equal(t, "", rec[5], `"" kept for a collated text column`)

	rec = record.Record{int64(1), "x", "y", "z", "2024-03-05", "w"}
	require.NoError(t, munge(rec))
	require.Equal(t, record.Record{int64(1), "x", "y", "z", "2024-03-05", "w"}, rec)

	err := munge(record.Record{int64(1)})
	require.Error(t, err)
	require.Contains(t, err.Error(), "insert record has 1 vals but dest table t has 6 cols")
}

// TestMungeFunc_Binary checks that an empty value for a BINARY column stays
// empty, to be written as empty bytes, while an empty value for another
// non-text column, such as an INT, is still NULL.
func TestMungeFunc_Binary(t *testing.T) {
	ctx := context.Background()
	munge := mungeFunc("t", destMeta([]destCol{
		newDestCol(ctx, "bin", "binary"),
		newDestCol(ctx, "bin2", "binary"),
		newDestCol(ctx, "i", "int"),
	}))

	empty := ""
	rec := record.Record{"", &empty, ""}
	require.NoError(t, munge(rec))
	require.Equal(t, "", rec[0], `"" kept for a BINARY column`)
	require.Equal(t, &empty, rec[1], `*"" kept for a BINARY column`)
	require.Nil(t, rec[2], `"" to nil for an INT column`)

	rec = record.Record{[]byte{}, nil, nil}
	require.NoError(t, munge(rec))
	require.Equal(t, []byte{}, rec[0])
	require.Nil(t, rec[1], "nil stays nil")

	// The bind plan writes the empty value as empty bytes: unhex('').
	plan, err := planFor([]destCol{newDestCol(ctx, "bin", "binary")})
	require.NoError(t, err)
	got, err := plan.convert([]any{""})
	require.NoError(t, err)
	require.Equal(t, []any{""}, got)
	require.Equal(t, "unhex(?)", plan[0].placeholder)
}

// failedStateMsg is the text of an execution error for a statement that
// ended in the ERROR_STATE.
var failedStateMsg = "databricks: execution error: failed to execute query: " +
	dbsqlerr.ErrUnexpectedOperationState("ERROR_STATE") + ": [DELTA_NOT_NULL_CONSTRAINT_VIOLATED]"

func TestExecErrClassifier(t *testing.T) {
	classify := (&driveri{}).ExecErrClassifier()
	require.NotNil(t, classify)

	rejected := &fakeExecError{msg: failedStateMsg, sqlState: "23502"}
	noState := &fakeExecError{msg: failedStateMsg}
	canceledState := &fakeExecError{
		msg:      "databricks: execution error: " + dbsqlerr.ErrUnexpectedOperationState("CANCELED_STATE"),
		sqlState: "57014",
	}
	ctxCanceled := errors.Join(&fakeExecError{msg: failedStateMsg, sqlState: "57014"}, context.Canceled)

	testCases := []struct {
		name      string
		err       error
		submitted bool
		want      driver.ExecErrClass
	}{
		{"rejected", rejected, true, driver.ExecErrRejected},
		{"rejected_wrapped", errw(scrub(rejected, []string{"x"})), true, driver.ExecErrRejected},
		{"rejected_not_submitted", rejected, false, driver.ExecErrLocal},
		{"no_sqlstate", noState, true, driver.ExecErrUnconfirmed},
		{"canceled_state", canceledState, true, driver.ExecErrUnconfirmed},
		{"ctx_canceled", ctxCanceled, true, driver.ExecErrUnconfirmed},
		{"plain", errz.New("connection reset"), true, driver.ExecErrUnconfirmed},
		{"plain_not_submitted", errz.New("x"), false, driver.ExecErrLocal},
		{"deadline", errz.Err(context.DeadlineExceeded), true, driver.ExecErrUnconfirmed},
		{"bind", newBindError("c", "DECIMAL(5,2)", "value doesn't fit"), true, driver.ExecErrLocal},
		{"bind_wrapped", errz.Wrap(newBindError("c", "BINARY", "x"), "insert"), true, driver.ExecErrLocal},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, classify(tc.err, tc.submitted))
		})
	}
}

func TestDialect_TxSupport(t *testing.T) {
	require.Equal(t, dialect.TxNone, (&driveri{}).Dialect().TxSupport)
	require.True(t, (&driveri{}).Dialect().CountSubmittedRows)
	var _ driver.ExecErrClassifierProvider = (*driveri)(nil)
}

func TestDestColsFromDescribe(t *testing.T) {
	pairs := [][2]string{
		{"a", "int"},
		{"b", "decimal(5,2)"},
		{"c", "date"},
		{"# Partition Information", ""},
		{"# col_name", "data_type"},
		{"c", "date"},
	}
	cols := destColsFromDescribe(context.Background(), pairs)
	require.Len(t, cols, 3)
	require.Equal(t, "a", cols[0].Name)
	require.Equal(t, kind.Int, cols[0].Kind)
	require.Equal(t, "decimal(5,2)", cols[1].FullType)
	require.Equal(t, 5, cols[1].Precision)
	require.Equal(t, 2, cols[1].Scale)
	require.Equal(t, kind.Date, cols[2].Kind)

	cols = destColsFromDescribe(context.Background(), [][2]string{{"a", "int"}, {"", ""}, {"x", "y"}})
	require.Len(t, cols, 1)
}

func TestParseDescribeJSON(t *testing.T) {
	const js = `{"table_name":"p","provider":"delta","columns":[{"name":"a","type":{"name":"int"},"nullable":false},` +
		`{"name":"b","type":{"name":"decimal","precision":5,"scale":2},"nullable":true},` +
		`{"name":"c","type":{"name":"struct","fields":[{"name":"x","type":{"name":"int"},"nullable":false}]}}]}`
	nullable, provider, err := parseDescribeJSON(js)
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"a": false, "b": true}, nullable, "c has no nullable field")
	require.Equal(t, "delta", provider)

	// A view has no provider.
	_, provider, err = parseDescribeJSON(`{"table_name":"v","type":"VIEW","columns":[]}`)
	require.NoError(t, err)
	require.Empty(t, provider)

	_, _, err = parseDescribeJSON("not json")
	require.Error(t, err)
}

// TestBatchDriver_ExecErrClassifier checks that a batch insert reports a
// failed statement as rejected only when the destination is a Delta table,
// whose failed write commits nothing. For any other table, or one whose
// format is unknown, such a failure is unconfirmed.
func TestBatchDriver_ExecErrClassifier(t *testing.T) {
	rejected := &fakeExecError{msg: failedStateMsg, sqlState: "23502"}
	bind := newBindError("c", "BINARY", "x")
	lost := errz.New("connection reset")

	testCases := []struct {
		name  string
		err   error
		delta bool
		want  driver.ExecErrClass
	}{
		{"delta_rejected", rejected, true, driver.ExecErrRejected},
		{"other_rejected", rejected, false, driver.ExecErrUnconfirmed},
		{"delta_bind", bind, true, driver.ExecErrLocal},
		{"other_bind", bind, false, driver.ExecErrLocal},
		{"delta_lost", lost, true, driver.ExecErrUnconfirmed},
		{"other_lost", lost, false, driver.ExecErrUnconfirmed},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			b := &batchDriver{driveri: &driveri{}, delta: tc.delta}
			classify := b.ExecErrClassifier()
			require.Equal(t, tc.want, classify(tc.err, true))
			require.Equal(t, driver.ExecErrLocal, classify(tc.err, false))
		})
	}
}

// TestBatchDriver checks the contract of the SQLDriver that a batch insert
// uses: it keeps the driver's dialect and exec error classifier.
func TestBatchDriver(t *testing.T) {
	var _ driver.ExecErrClassifierProvider = (*batchDriver)(nil)

	d := (&batchDriver{driveri: &driveri{}}).Dialect()
	require.Equal(t, dialect.TxNone, d.TxSupport)
	require.True(t, d.CountSubmittedRows)
	require.Equal(t, 10000, d.MaxBatchValues)
}

// TestBatchDriver_ParamSize checks the size that the batch driver counts
// for a value bound to each kind of column: the length of the value as sent,
// after the bind plan's conversion, plus paramTypeOverhead for the
// parameter's type name, which the server also counts (nil binds as VOID).
func TestBatchDriver_ParamSize(t *testing.T) {
	var _ driver.BatchByteLimiter = (*batchDriver)(nil)

	ctx := context.Background()
	cols := []destCol{
		newDestCol(ctx, "bin", "binary"),
		newDestCol(ctx, "ntz", "timestamp_ntz"),
		newDestCol(ctx, "ts", "timestamp"),
		newDestCol(ctx, "d", "date"),
		newDestCol(ctx, "tod", "time(6)"),
		newDestCol(ctx, "dec", "decimal(10,2)"),
		newDestCol(ctx, "i", "bigint"),
		newDestCol(ctx, "f", "double"),
		newDestCol(ctx, "b", "boolean"),
		newDestCol(ctx, "s", "string"),
		newDestCol(ctx, "other", "interval day"),
	}
	plan, err := planFor(cols)
	require.NoError(t, err)
	b := &batchDriver{driveri: &driveri{}, plan: plan}
	require.Equal(t, int64(1_000_000), b.MaxBatchParamBytes())

	tokyo := time.FixedZone("Asia/Tokyo", 9*60*60)
	tm := time.Date(2026, 12, 10, 1, 2, 3, 123456789, tokyo)
	str := "héllo" // 6 bytes.
	binVal := []byte{1, 2, 3}
	const (
		bin = iota
		ntz
		ts
		d
		tod
		dec
		i
		f
		bo
		s
		other
	)
	testCases := []struct {
		v    any
		name string
		col  int
		want int
	}{
		{name: "nil", col: s, v: nil, want: 0},
		{name: "binary_bytes", col: bin, v: []byte{1, 2, 3}, want: 6},
		{name: "binary_string", col: bin, v: "ab", want: 4},
		{name: "ntz_time", col: ntz, v: tm, want: len("2026-12-10 01:02:03.123456")},
		{name: "ntz_time_whole", col: ntz, v: tm.Truncate(time.Second), want: len("2026-12-10 01:02:03")},
		{name: "ntz_string", col: ntz, v: "2026-12-10", want: 10},
		{name: "timestamp_time", col: ts, v: tm, want: len("2026-12-09T16:02:03.123456789Z")},
		{name: "date_time", col: d, v: tm, want: len("2026-12-10")},
		{name: "time_time", col: tod, v: tm, want: len("01:02:03.123456")},
		{name: "time_string", col: tod, v: "01:02:03", want: 8},
		{name: "decimal_decimal", col: dec, v: decimal.RequireFromString("-123.45"), want: 7},
		{name: "decimal_int", col: dec, v: int64(12345), want: 5},
		{name: "decimal_float", col: dec, v: 1.5, want: 3},
		{name: "decimal_string", col: dec, v: " 1.50", want: 5},
		{name: "int", col: i, v: int64(-42), want: 3},
		{name: "double", col: f, v: 1e21, want: len("1000000000000000000000")},
		{name: "bool_true", col: bo, v: true, want: 4},
		{name: "bool_false", col: bo, v: false, want: 5},
		{name: "string", col: s, v: str, want: 6},
		{name: "string_bytes", col: s, v: []byte("abc"), want: 3},
		{name: "string_time", col: s, v: tm, want: len("2026-12-09T16:02:03.123456789Z")},
		{name: "string_ptr", col: s, v: &str, want: 6},
		{name: "ntz_time_ptr", col: ntz, v: &tm, want: len("2026-12-10T01:02:03.123456789+09:00")},
		{name: "binary_bytes_ptr", col: bin, v: &binVal, want: 3},
		{name: "float32_widened", col: f, v: float32(0.1), want: len("0.10000000149011612")},
		{name: "string_nil_ptr", col: s, v: (*string)(nil), want: 0},
		{name: "other_string", col: other, v: "INTERVAL 1 DAY", want: 14},
		{name: "beyond_plan", col: len(plan), v: "abc", want: 3},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, int64(tc.want+paramTypeOverhead), b.ParamSize(tc.col, tc.v))
		})
	}
}

// TestBatchDriver_KeepsPlan checks that the batch driver keeps the bind plan
// of the columns that its first PrepareInsertStmt resolves, which ParamSize
// uses.
func TestBatchDriver_KeepsPlan(t *testing.T) {
	ctx := context.Background()
	b := &batchDriver{driveri: &driveri{}, all: []destCol{
		newDestCol(ctx, "a", "string"),
		newDestCol(ctx, "b", "binary"),
	}}
	// The statement can't be prepared: the DB can't connect.
	db := sql.OpenDB(failConnector{})
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err := b.PrepareInsertStmt(ctx, db, "t", []string{"B", "a"}, 1)
	require.Error(t, err)
	require.Len(t, b.plan, 2)
	require.Equal(t, int64(2*3+paramTypeOverhead), b.ParamSize(0, "abc"), "column 0 is b, BINARY")
	require.Equal(t, int64(3+paramTypeOverhead), b.ParamSize(1, "abc"), "column 1 is a, STRING")
}

// failConnector is a database/sql Connector whose Connect fails.
type failConnector struct{}

func (failConnector) Connect(context.Context) (sqldriver.Conn, error) {
	return nil, errors.New("no connection")
}

func (failConnector) Driver() sqldriver.Driver { return nil }

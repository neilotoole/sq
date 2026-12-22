package driver_test

import (
	"context"
	"database/sql"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/uuidz"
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

func TestDefaultInsertMungeFunc_UUID(t *testing.T) {
	const canonical = "01234567-89ab-cdef-0123-456789abcdef"

	newMeta := func(scanType reflect.Type, hasNullable, nullable bool) record.Meta {
		return record.Meta{record.NewFieldMeta(&record.ColumnTypeData{
			Name:        "id",
			Kind:        kind.UUID,
			ScanType:    scanType,
			HasNullable: hasNullable,
			Nullable:    nullable,
		}, "")}
	}

	testCases := []struct {
		name    string
		meta    record.Meta
		wantNil any
		wantEmp any
	}{
		{"not_null", newMeta(sqlz.RTypeString, true, false), uuidz.Nil, uuidz.Nil},
		{"unknown", newMeta(sqlz.RTypeNullString, false, false), sql.NullString{}, sql.NullString{}},
		{"nullable", newMeta(sqlz.RTypeNullString, true, true), nil, nil},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fn := driver.DefaultInsertMungeFunc("tbl", tc.meta, nil)

			rec := record.Record{nil}
			require.NoError(t, fn(rec))
			require.Equal(t, tc.wantNil, rec[0])

			rec = record.Record{""}
			require.NoError(t, fn(rec))
			require.Equal(t, tc.wantEmp, rec[0])

			rec = record.Record{canonical}
			require.NoError(t, fn(rec))
			require.Equal(t, canonical, rec[0])
		})
	}
}

// TestDefaultInsertMungeFunc_TextKinds verifies that an empty string for a
// column of a kind passed as a text kind, as SQLite passes kind.UUID, is
// kept, as for kind.Text, while a nil value is munged as before.
func TestDefaultInsertMungeFunc_TextKinds(t *testing.T) {
	newMeta := func(nullable bool) record.Meta {
		return record.Meta{record.NewFieldMeta(&record.ColumnTypeData{
			Name:        "id",
			Kind:        kind.UUID,
			ScanType:    sqlz.RTypeNullString,
			HasNullable: true,
			Nullable:    nullable,
		}, "")}
	}

	testCases := []struct {
		name    string
		meta    record.Meta
		wantNil any
	}{
		{"not_null", newMeta(false), uuidz.Nil},
		{"nullable", newMeta(true), nil},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fn := driver.DefaultInsertMungeFunc("tbl", tc.meta, []kind.Kind{kind.UUID})

			rec := record.Record{""}
			require.NoError(t, fn(rec))
			require.Equal(t, "", rec[0])

			rec = record.Record{nil}
			require.NoError(t, fn(rec))
			require.Equal(t, tc.wantNil, rec[0])
		})
	}
}

// TestDefaultInsertMungeFunc_NilScanType verifies that a nil or empty value
// for a column with unknown nullability and a nil scan type (DuckDB scans
// into any, sqlz.RTypeAny, which is a nil reflect.Type) is set to NULL
// instead of panicking in reflect.Zero.
func TestDefaultInsertMungeFunc_NilScanType(t *testing.T) {
	require.Nil(t, sqlz.RTypeAny)

	for _, knd := range []kind.Kind{kind.Text, kind.Int, kind.UUID} {
		t.Run(knd.String(), func(t *testing.T) {
			meta := record.Meta{record.NewFieldMeta(&record.ColumnTypeData{
				Name:     "col",
				Kind:     knd,
				ScanType: sqlz.RTypeAny,
			}, "")}
			fn := driver.DefaultInsertMungeFunc("tbl", meta, nil)

			rec := record.Record{nil}
			require.NoError(t, fn(rec))
			require.Nil(t, rec[0])

			if knd != kind.Text {
				rec = record.Record{""}
				require.NoError(t, fn(rec))
				require.Nil(t, rec[0])
			}
		})
	}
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

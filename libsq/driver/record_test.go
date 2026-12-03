package driver_test

import (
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
			fn := driver.DefaultInsertMungeFunc("tbl", tc.meta)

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

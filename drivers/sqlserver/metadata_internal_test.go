package sqlserver

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	sqdriver "github.com/neilotoole/sq/libsq/driver"
)

// TestGetTableMetadata_TableChangedMidScan checks that getTableMetadata
// returns the canonical not-found error when the table is dropped, or dropped
// and recreated, after sp_spaceused but before the per-table queries finish.
// Otherwise the queries for columns, keys, and indexes return no rows for the
// vanished object, and the caller receives complete-looking metadata for a
// table that no longer exists. See issue #2287.
func TestGetTableMetadata_TableChangedMidScan(t *testing.T) {
	const tblName = "actor"
	id := func(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: true} }

	testCases := []struct {
		name      string
		objectIDs []sql.NullInt64
		wantErr   bool
	}{
		{"same_object", []sql.NullInt64{id(42), id(42)}, false},
		{"dropped", []sql.NullInt64{id(42), {}}, true},
		{"dropped_and_recreated", []sql.NullInt64{id(42), id(43)}, true},
		{"already_gone", []sql.NullInt64{{}}, true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeCatalogDB{
				tableName:      tblName,
				cannedMetadata: true,
				objectIDs:      tc.objectIDs,
			}
			md, err := getTableMetadata(
				context.Background(), fake.open(t), "sakila", "dbo", tblName, "BASE TABLE", false, sqdriver.MetadataOpts{},
			)
			if !tc.wantErr {
				require.NoError(t, err)
				require.NotNil(t, md)
				require.Equal(t, tblName, md.Name)
				require.Len(t, md.Columns, 1)
				require.Equal(t, "id", md.Columns[0].Name)
				require.Equal(t, len(tc.objectIDs), fake.objectIDIdx)
				return
			}

			require.Error(t, err)
			require.Nil(t, md)
			require.True(t, errz.Has[*sqdriver.NotExistError](err), "got %T: %v", err, err)
			require.ErrorContains(t, err, "table {actor} not found")
		})
	}
}

package duckdb_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestQuery_sum_nonFinite verifies that a query fails with an error that names
// the source and the column if its sum() is infinity or NaN, which a decimal
// can't hold. A plain float column can have those values.
func TestQuery_sum_nonFinite(t *testing.T) {
	dbPath := filepath.Join(tu.TempDir(t), "sum.duckdb")
	rawDB, err := sql.Open("duckdb", dbPath)
	require.NoError(t, err)
	_, err = rawDB.ExecContext(context.Background(), `CREATE TABLE overflow AS SELECT 1e308::DOUBLE AS x FROM range(2);
CREATE TABLE nan AS SELECT 'nan'::DOUBLE AS x`)
	require.NoError(t, err)
	require.NoError(t, rawDB.Close())

	th := testh.New(t)
	src := th.Add(&source.Source{
		Handle:   "@sum",
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+dbPath),
	})

	testCases := []struct {
		query   string
		wantErr string
	}{
		{
			query:   ".overflow | sum(.x)",
			wantErr: "query against @sum: duckdb: cannot convert +Inf to decimal for column {sum(.x)}",
		},
		{
			query:   ".overflow | sum(.x):total",
			wantErr: "query against @sum: duckdb: cannot convert +Inf to decimal for column {total}",
		},
		{
			query:   ".nan | sum(.x)",
			wantErr: "query against @sum: duckdb: cannot convert NaN to decimal for column {sum(.x)}",
		},
		{query: ".nan | .x"},
	}
	for _, tc := range testCases {
		t.Run(tu.Name(tc.query), func(t *testing.T) {
			sink, err := th.QuerySLQ(src.Handle+" | "+tc.query, nil)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Len(t, sink.Recs, 1)
		})
	}
}

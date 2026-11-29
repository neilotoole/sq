package xlsx

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	excelize "github.com/xuri/excelize/v2"

	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func TestIngestXLSX_LeadingBlankRows(t *testing.T) {
	t.Parallel()

	trueVal := true
	falseVal := false

	testCases := []struct {
		name         string
		leadingBlank int
		ingestHeader *bool
		wantCols     []string
		wantRows     [][]any
	}{
		{
			name:         "one_leading_blank_row_header_set",
			leadingBlank: 1,
			ingestHeader: &trueVal,
			wantCols:     []string{"name", "age"},
			wantRows:     [][]any{{"alice", int64(30)}, {"bob", int64(25)}},
		},
		{
			name:         "one_leading_blank_row_header_detected",
			leadingBlank: 1,
			ingestHeader: nil,
			wantCols:     []string{"name", "age"},
			wantRows:     [][]any{{"alice", int64(30)}, {"bob", int64(25)}},
		},
		{
			name:         "multiple_leading_blank_rows_header_set",
			leadingBlank: 3,
			ingestHeader: &trueVal,
			wantCols:     []string{"name", "age"},
			wantRows:     [][]any{{"alice", int64(30)}, {"bob", int64(25)}},
		},
		{
			name:         "multiple_leading_blank_rows_header_detected",
			leadingBlank: 3,
			ingestHeader: nil,
			wantCols:     []string{"name", "age"},
			wantRows:     [][]any{{"alice", int64(30)}, {"bob", int64(25)}},
		},
		{
			name:         "multiple_leading_blank_rows_no_header",
			leadingBlank: 2,
			ingestHeader: &falseVal,
			wantCols:     []string{"A", "B"},
			wantRows:     [][]any{{"alice", int64(30)}, {"bob", int64(25)}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			xfile := excelize.NewFile()
			t.Cleanup(func() { _ = xfile.Close() })

			rowIdx := 1 + tc.leadingBlank
			if tc.ingestHeader == nil || *tc.ingestHeader {
				require.NoError(t, xfile.SetSheetRow("Sheet1", "A"+strconv.Itoa(rowIdx), &[]any{"name", "age"}))
				rowIdx++
			}
			require.NoError(t, xfile.SetSheetRow("Sheet1", "A"+strconv.Itoa(rowIdx), &[]any{"alice", 30}))
			require.NoError(t, xfile.SetSheetRow("Sheet1", "A"+strconv.Itoa(rowIdx+1), &[]any{"bob", 25}))

			dbPath := filepath.Join(t.TempDir(), "scratch.sqlite3")
			destSrc := &source.Source{
				Handle:   "@scratch",
				Type:     drivertype.SQLite,
				Location: sqlite3.Prefix + dbPath,
			}

			prov := &sqlite3.Provider{Log: lg.Discard()}
			sqliteDrvr, err := prov.DriverFor(drivertype.SQLite)
			require.NoError(t, err)

			destGrip, err := sqliteDrvr.Open(ctx, destSrc, driver.ModeReadWrite)
			require.NoError(t, err)
			t.Cleanup(func() { _ = destGrip.Close() })

			src := &source.Source{
				Handle:   "@xlsx_blank",
				Type:     drivertype.XLSX,
				Location: "/tmp/blank.xlsx",
			}
			if tc.ingestHeader != nil {
				src.Options = options.Options{driver.OptIngestHeader.Key(): *tc.ingestHeader}
			}

			require.NoError(t, ingestXLSX(ctx, src, destGrip, xfile))

			db, err := destGrip.DB(ctx)
			require.NoError(t, err)

			rows, err := db.QueryContext(ctx, "SELECT "+tc.wantCols[0]+", "+tc.wantCols[1]+" FROM Sheet1 ORDER BY rowid")
			require.NoError(t, err)
			defer func() { _ = rows.Close() }()

			var gotRows [][]any
			for rows.Next() {
				var c0 string
				var c1 int64
				require.NoError(t, rows.Scan(&c0, &c1))
				gotRows = append(gotRows, []any{c0, c1})
			}
			require.NoError(t, rows.Err())
			require.Equal(t, tc.wantRows, gotRows)
		})
	}
}

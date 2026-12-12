package jsonw_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// TestJSON_UnknownRowCount checks that a row count of -1, which means
// unknown, is output as is.
func TestJSON_UnknownRowCount(t *testing.T) {
	tbl := &metadata.Table{
		Name: "t", TableType: "table", RowCount: -1,
		Columns: []*metadata.Column{{Name: "a", ColumnType: "int"}},
	}

	buf := &bytes.Buffer{}
	pr := output.NewPrinting()
	pr.EnableColor(false)
	require.NoError(t, jsonw.NewMetadataWriter(buf, pr).TableMetadata(tbl))
	require.Contains(t, buf.String(), `"row_count": -1`)
}

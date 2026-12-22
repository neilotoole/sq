package jsonw_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestMetadataListings(t *testing.T) {
	var buf bytes.Buffer
	pr := output.NewPrinting()
	pr.Compact = true
	pr.EnableColor(false)
	w := jsonw.NewMetadataWriter(&buf, pr)

	require.NoError(t, w.Catalogs("db", []string{"other", "db"}))
	require.Equal(t, `[{"catalog":"other"},{"catalog":"db","active":true}]`+"\n", buf.String())

	buf.Reset()
	require.NoError(t, w.Schemata("public", []*metadata.Schema{
		{Name: "other", Catalog: "db"}, {Name: "public", Catalog: "db", Owner: "admin"},
	}))
	require.Equal(t, `[{"schema":"other","catalog":"db"},`+
		`{"schema":"public","catalog":"db","owner":"admin","active":true}]`+"\n", buf.String())
}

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

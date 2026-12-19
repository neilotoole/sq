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

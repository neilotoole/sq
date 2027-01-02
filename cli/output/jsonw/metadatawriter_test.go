package jsonw_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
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

// TestJSON_UnknownRowCount checks that a row count of nil, which means
// unknown, is output as null, rather than left out.
func TestJSON_UnknownRowCount(t *testing.T) {
	tbl := &metadata.Table{
		Name: "t", TableType: "table", RowCount: nil,
		Columns: []*metadata.Column{{Name: "a", ColumnType: "int"}},
	}

	buf := &bytes.Buffer{}
	pr := output.NewPrinting()
	pr.EnableColor(false)
	require.NoError(t, jsonw.NewMetadataWriter(buf, pr).TableMetadata(tbl))
	require.Contains(t, buf.String(), `"row_count": null`)
}

// TestMetadataWriter_ResolvedLocation checks that text shaped like a placeholder
// is masked in a resolved location, where it's part of the password.
func TestMetadataWriter_ResolvedLocation(t *testing.T) {
	const loc = "postgres://alice@db/sakila?password=${a:b}"
	for _, tc := range []struct {
		name   string
		loc    location.Loc
		redact bool
		want   string
	}{
		{"resolved", location.ParseLiteral(drivertype.Pg, loc), true, "password=xxxxx"},
		{"resolved_reveal", location.ParseLiteral(drivertype.Pg, loc), false, "password=${a:b}"},
		{"template", location.Parse(drivertype.Pg, loc), true, "password=${a:b}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf := &bytes.Buffer{}
			pr := output.NewPrinting()
			pr.EnableColor(false)
			pr.Redact = tc.redact
			md := &metadata.Source{Location: tc.loc}
			require.NoError(t, jsonw.NewMetadataWriter(buf, pr).SourceMetadata(md, true))
			require.Contains(t, buf.String(), tc.want+`"`)
			_, err := md.Location.MarshalText()
			require.Error(t, err, "the writer must change only its copy")
		})
	}
}

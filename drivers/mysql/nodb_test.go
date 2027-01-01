package mysql_test

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestDriver_NoDatabase checks a source whose location names no database,
// such as mysql://sakila:p_ssW0rd@localhost:3306/. DATABASE() is then NULL:
// there's no current schema, the catalog is still "def", and the source's
// metadata can be read. See #1746.
func TestDriver_NoDatabase(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle).Clone()
			u, err := url.Parse(src.Location.Reveal())
			require.NoError(t, err)
			u.Path = "/"
			src.Location = src.Location.WithText(u.String())
			src.Handle += "_nodb"
			th.Add(src)

			grip := th.Open(src)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			drvr := grip.SQLDriver()

			schma, err := drvr.CurrentSchema(th.Context, db)
			require.NoError(t, err)
			require.Empty(t, schma)

			cat, err := drvr.CurrentCatalog(th.Context, db)
			require.NoError(t, err)
			require.Equal(t, "def", cat)

			sink, err := th.QuerySLQ(src.Handle+" | catalog()", nil)
			require.NoError(t, err)
			require.Len(t, sink.Recs, 1)
			require.Equal(t, "def", sink.Recs[0][0])

			cats, err := drvr.ListCatalogs(th.Context, db)
			require.NoError(t, err)
			require.Equal(t, []string{"def"}, cats)

			// The server's schemas are still listed.
			schemaMetas, err := drvr.ListSchemaMetadata(th.Context, db)
			require.NoError(t, err)
			var names []string
			for _, s := range schemaMetas {
				names = append(names, s.Name)
			}
			require.Contains(t, names, "sakila")

			for _, noSchema := range []bool{true, false} {
				md, err := grip.SourceMetadata(th.Context, noSchema, driver.MetadataOpts{})
				require.NoError(t, err, "noSchema=%v", noSchema)
				require.Equal(t, "def", md.Catalog, "noSchema=%v", noSchema)
				require.Empty(t, md.Schema, "noSchema=%v", noSchema)
				require.Equal(t, "def", md.FQName, "noSchema=%v", noSchema)
				require.Empty(t, md.Tables, "noSchema=%v", noSchema)
			}
		})
	}
}

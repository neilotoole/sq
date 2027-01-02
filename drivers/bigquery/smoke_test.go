package bigquery_test

import (
	"log/slog"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/bigquery"
	"github.com/neilotoole/sq/drivers/bigquery/bqfixture"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestBQSakila builds the Sakila fixture, or reuses it, and verifies through
// the driver that it's complete.
func TestBQSakila(t *testing.T) {
	tu.SkipShort(t, true)
	cfg, skipReason, err := bqfixture.LoadConfig()
	require.NoError(t, err)
	if skipReason != "" {
		t.Skip(skipReason)
	}

	ctx := t.Context()
	start := time.Now()
	loc, err := bqfixture.Ensure(ctx)
	require.NoError(t, err)
	t.Logf("dataset {%s} ready after %s", cfg.Dataset, time.Since(start).Round(100*time.Millisecond))

	drvr, err := (&bigquery.Provider{Log: slog.New(slog.DiscardHandler)}).DriverFor(bigquery.Type)
	require.NoError(t, err)
	src := &source.Source{Handle: "@sakila_bq", Location: location.Parse(bigquery.Type, loc)}
	grip, err := drvr.Open(ctx, src, driver.ModeReadOnly)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, grip.Close()) })

	md, err := grip.SourceMetadata(ctx, false, driver.WithRowCounts)
	require.NoError(t, err)
	// Tests in other packages may be writing to the same dataset.
	md.Tables = slices.DeleteFunc(md.Tables, func(tbl *metadata.Table) bool {
		return stringz.HasUniqTableNameSuffix(tbl.Name)
	})
	require.Equal(t, sakila.AllTblsViews(), md.TableNames())
	require.Equal(t, int64(7), md.ViewCount)

	db, err := grip.DB(ctx)
	require.NoError(t, err)
	var rows int64
	fks := 0
	for _, tbl := range md.Tables {
		if tbl.TableType == sqlz.TableTypeView {
			var n int64
			require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+tbl.Name).Scan(&n), tbl.Name)
			require.Positive(t, n, tbl.Name)
			continue
		}
		require.NotNil(t, tbl.RowCount, tbl.Name)
		rows += *tbl.RowCount
		require.NotEmpty(t, tbl.PKCols(), tbl.Name)
		if tbl.FK != nil {
			fks += len(tbl.FK.Outgoing)
		}
	}
	require.Equal(t, int64(47273), rows)
	require.Equal(t, 22, fks)
}

// TestLive_DatasetProject reads a public dataset, with the queries billed to
// the test project. A dataset that a query names without a project must be the
// source's, not one in the test project.
func TestLive_DatasetProject(t *testing.T) {
	tu.SkipShort(t, true)
	cfg, skipReason, err := bqfixture.LoadConfig()
	require.NoError(t, err)
	if skipReason != "" {
		t.Skip(skipReason)
	}
	params := url.Values{"billing_project": {cfg.BillingProject}, "credentials_file": {cfg.CredentialsFile}}
	drvr, err := (&bigquery.Provider{Log: slog.New(slog.DiscardHandler)}).DriverFor(bigquery.Type)
	require.NoError(t, err)

	for _, tc := range []struct{ name, loc, catalog, schema string }{
		{name: "location", loc: "bigquery://bigquery-public-data/usa_names"},
		{name: "schema", loc: "bigquery://bigquery-public-data/usa_names", schema: "samples"},
		{name: "catalog", loc: "bigquery://" + cfg.Project + "/any", catalog: "bigquery-public-data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			grip, err := drvr.Open(ctx, &source.Source{
				Handle: "@public", Location: location.Parse(bigquery.Type, tc.loc+"?"+params.Encode()),
				Catalog: tc.catalog, Schema: tc.schema,
			}, driver.ModeReadOnly)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, grip.Close()) })
			db, err := grip.DB(ctx)
			require.NoError(t, err)

			// BigQuery bills nothing for a count of all rows.
			var n int64
			require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM `samples`.`shakespeare`").Scan(&n))
			require.Equal(t, int64(164656), n)
			_, err = db.ExecContext(ctx, "SELECT COUNT(*) FROM `samples`.`shakespeare`")
			require.NoError(t, err)
		})
	}
}

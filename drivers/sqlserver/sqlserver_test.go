package sqlserver_test

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

func TestSmoke(t *testing.T) {
	t.Parallel()

	th, src, _, _, _ := testh.NewWith(t, sakila.MS)
	sink, err := th.QuerySQL(src, nil, "SELECT * FROM actor")
	require.NoError(t, err)
	require.Equal(t, len(sakila.TblActorCols()), len(sink.RecMeta))
	require.Equal(t, sakila.TblActorCount, len(sink.Recs))
}

func TestDriverBehavior(t *testing.T) {
	t.Parallel()

	// This test exists to help understand the behavior of the driver impl.
	// It can be deleted eventually.

	th := testh.New(t)
	src := th.Source(sakila.MS)
	db := th.OpenDB(src)

	const query = "SELECT * FROM payment ORDER BY (SELECT 0) OFFSET 0 ROWS FETCH NEXT 1 ROWS ONLY"

	rows, err := db.QueryContext(th.Context, query)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, rows.Close()) })

	colTypes, err := rows.ColumnTypes()
	require.NoError(t, err)

	for i, colType := range colTypes {
		nullable, ok := colType.Nullable()
		t.Logf("%d:	%s	%s	%s	nullable,ok={%v,%v}", i, colType.Name(), colType.DatabaseTypeName(),
			colType.ScanType().Name(), nullable, ok)

		if !nullable {
			scanType := colType.ScanType()
			z := reflect.Zero(scanType)
			t.Logf("zero: %T %v", z, z)
		}
	}
}

func TestDriver_CreateTable_NotNullDefault(t *testing.T) {
	t.Parallel()

	testCases := []string{sakila.MS}
	for _, handle := range testCases {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, src, drvr, _, db := testh.NewWith(t, handle)

			tblName := stringz.UniqTableName(t.Name())
			colNames, colKinds := fixt.ColNamePerKind(drvr.Dialect().IntBool, false, false)

			tblDef := schema.NewTable(tblName, colNames, colKinds)
			for _, colDef := range tblDef.Cols {
				colDef.NotNull = true
				colDef.HasDefault = true
			}

			err := drvr.CreateTable(th.Context, db, tblDef)
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(tblName)) })

			th.InsertDefaultRow(src, tblName)

			sink, err := th.QuerySQL(src, nil, "SELECT * FROM "+tblName)
			require.NoError(t, err)
			require.Equal(t, 1, len(sink.Recs))
			require.Equal(t, len(colNames), len(sink.RecMeta))
			for i := range colNames {
				require.NotNil(t, sink.Recs[0][i])
				nullable, ok := sink.RecMeta[i].Nullable()
				require.True(t, ok)
				require.False(t, nullable)
			}

			// Check kind.Bytes is handled correctly
			const iBytes = 8 // the index of col_bytes
			require.Equal(t, kind.Bytes, colKinds[iBytes])
			b, ok := sink.Recs[0][iBytes].([]byte)
			require.True(t, ok)
			require.NotNil(t, b)
			require.Equal(t, 0, len(b), "b should be non-nil but zero length")
		})
	}
}

// TestSourceMetadata_ScopedToCurrentSchema verifies that source-level
// inspect returns only tables in the source's current schema, not tables
// from other schemas that the connected user happens to be able to see.
// This is a regression test for issue #613.
// See: https://github.com/neilotoole/sq/issues/613
func TestSourceMetadata_ScopedToCurrentSchema(t *testing.T) {
	// Deliberately not parallel: this runs a full source-level inspect
	// (many concurrent per-table metadata queries) and creates/drops a
	// schema. Running it in the sequential phase keeps it from deadlocking
	// against the DDL performed by the parallel tests in this package.
	tu.SkipShort(t, true)

	th, src, drvr, grip, db := testh.NewWith(t, sakila.MS)
	ctx := th.Context

	// Copy dbo.actor into a second schema under the SAME name. The same
	// name is deliberate, and is what makes this a deterministic regression
	// signal: an unscoped getAllTables returns "actor" twice (once per
	// schema), yielding a duplicate "actor" entry.
	otherSchema := "gh613_" + stringz.Uniq8()
	require.NoError(t, drvr.CreateSchema(ctx, db, otherSchema))
	t.Cleanup(func() {
		assert.NoError(t, drvr.DropSchema(ctx, db, otherSchema))
	})

	destTblFQ := tablefq.T{Schema: otherSchema, Table: sakila.TblActor}
	srcTblFQ := tablefq.New(sakila.TblActor)
	_, err := drvr.CopyTable(ctx, db, srcTblFQ, destTblFQ, false)
	require.NoError(t, err, "CopyTable into other schema should succeed")

	md, err := grip.SourceMetadata(ctx, false, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, "dbo", md.Schema)

	var actorCount int
	for _, name := range md.TableNames() {
		if name == sakila.TblActor {
			actorCount++
		}
	}
	require.Equal(t, 1, actorCount,
		"source-level inspect must be scoped to the current schema: the "+
			"same-named %q in another schema must not produce a duplicate entry",
		sakila.TblActor)

	// The two tables have different row counts. A view in the other schema
	// also shadows a base table in dbo and needs a qualified COUNT(*).
	th.ExecSQL(src, "CREATE VIEW "+stringz.DoubleQuote(otherSchema)+".film AS SELECT 1 AS id")
	other := src.Clone()
	other.Schema = otherSchema
	otherGrip := th.Open(other)
	otherMD, err := otherGrip.SourceMetadata(ctx, false, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, otherSchema, otherMD.Schema)
	require.ElementsMatch(t, []string{sakila.TblActor, sakila.TblFilm}, otherMD.TableNames())

	for _, name := range []string{sakila.TblActor, sakila.TblFilm} {
		def, lookupErr := grip.TableMetadata(ctx, name, driver.WithRowCounts)
		require.NoError(t, lookupErr)
		require.Equal(t, md.Catalog+".dbo."+name, def.FQName)
		require.NotNil(t, def.RowCount)
		require.Positive(t, *def.RowCount)

		got, lookupErr := otherGrip.TableMetadata(ctx, name, driver.WithRowCounts)
		require.NoError(t, lookupErr)
		require.Equal(t, md.Catalog+"."+otherSchema+"."+name, got.FQName)
		if name == sakila.TblActor {
			require.Equal(t, new(int64(0)), got.RowCount)
		} else {
			require.Equal(t, new(int64(1)), got.RowCount)
			require.NotNil(t, got.Column("id"))
		}
	}
}

// TestSourceMetadata_SchemaOverrideCase verifies that source metadata has the
// schema's own spelling when the override differs from it in case. The sakila
// database's collation ignores case, so a query accepts either spelling.
func TestSourceMetadata_SchemaOverrideCase(t *testing.T) {
	th := testh.New(t)
	baseSrc := th.Source(sakila.MS) // Skips the test, so not in a subtest.
	for _, tc := range []struct{ override, want string }{
		{"DBO", "dbo"},
		{"dbo", "dbo"},
		{"Information_Schema", "INFORMATION_SCHEMA"},
		{"no_such_schema", "no_such_schema"},
	} {
		t.Run(tc.override, func(t *testing.T) {
			src := baseSrc.Clone()
			src.Handle += "_" + stringz.Uniq8()
			src.Schema = tc.override
			th.Add(src)

			md, err := th.Open(src).SourceMetadata(th.Context, true, driver.WithRowCounts)
			require.NoError(t, err)
			require.Equal(t, tc.want, md.Schema)
			require.Equal(t, md.Catalog+"."+tc.want, md.FQName)
		})
	}
}

// TestNumericSchema tests that numeric and numeric-prefixed schema names
// work correctly in SQL Server.
// This tests the fix for issue #470.
// See: https://github.com/neilotoole/sq/issues/470
func TestNumericSchema(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name   string
		schema string
	}{
		{"pure_numeric", "12345"},
		{"numeric_prefixed", "123testschema"},
		{"numeric_with_underscore", "456_schema"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th, src, drvr, _, db := testh.NewWith(t, sakila.MS)
			ctx := th.Context

			// Make the schema name unique.
			schemaName := tc.schema + "_" + stringz.Uniq8()

			// Create the schema with a numeric name.
			// In SQL Server, the schema name must be properly quoted.
			err := drvr.CreateSchema(ctx, db, schemaName)
			require.NoError(t, err, "CreateSchema(%q) should succeed for SQL Server", schemaName)

			t.Cleanup(func() {
				_ = drvr.DropSchema(ctx, db, schemaName)
			})

			// Verify the schema exists.
			exists, err := drvr.SchemaExists(ctx, db, schemaName)
			require.NoError(t, err)
			require.True(t, exists, "SchemaExists(%q) should return true", schemaName)

			// List schemas and verify our numeric schema appears.
			schemas, err := drvr.ListSchemas(ctx, db)
			require.NoError(t, err)
			require.Contains(t, schemas, schemaName,
				"ListSchemas should contain %q", schemaName)

			// Copy a table to the new schema.
			destTblFQ := tablefq.T{Schema: schemaName, Table: stringz.UniqTableName("actor")}
			srcTblFQ := tablefq.New(sakila.TblActor)
			copied, err := drvr.CopyTable(ctx, db, srcTblFQ, destTblFQ, true)
			require.NoError(t, err, "CopyTable to numeric schema should succeed")
			require.Equal(t, int64(sakila.TblActorCount), copied)

			// Query the table in the numeric schema.
			// The schema name must be properly double-quoted in the SQL.
			q := `SELECT * FROM "` + destTblFQ.Schema + `"."` + destTblFQ.Table + `"`
			sink, err := th.QuerySQL(src, nil, q)
			require.NoError(t, err, "Query in numeric schema should succeed")
			require.Equal(t, sakila.TblActorCount, len(sink.Recs),
				"Query should return all rows")
		})
	}
}

func TestDBSemver(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()
	th, src, _, grip, _ := testh.NewWith(t, sakila.MS)
	v, err := grip.DBSemver(th.Context)
	require.NoError(t, err)
	require.True(t, semver.IsValid(v), "want canonical semver, got %q", v)
	require.NotEqual(t, "v0.0.0", v, "want a real engine version, got degenerate %q", v)

	md, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.Equal(t, v, md.DBSemver, "metadata.Source.DBSemver must match Grip.DBSemver")
}

package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/core/uuidz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/testsrc"
	"github.com/neilotoole/sq/testh/tu"
)

// UUID values used by the kind.UUID end-to-end tests. Together they cover
// the nil and max UUIDs, a v7 value and a Microsoft-variant value: sq never
// inspects version or variant bits, so all of them must round-trip.
const (
	uuidCanonical = "01234567-89ab-cdef-0123-456789abcdef"
	uuidMax       = "ffffffff-ffff-ffff-ffff-ffffffffffff"
	uuidV7        = "01890a5d-ac96-774b-bcce-b302099a8057"
	uuidMSVariant = "6ba7b810-9dad-11d1-c0b4-00c04fd430c8"
	uuidUpper     = "A0EEBC99-9C0B-4EF8-BB6D-6BB9BD380A11"
	uuidUpperLow  = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
)

// isNativeUUIDType returns true if typ stores UUIDs in a native UUID type,
// which converts text input to its canonical lowercase form.
func isNativeUUIDType(typ drivertype.Type) bool {
	switch typ { //nolint:exhaustive // Only the native UUID engines matter.
	case drivertype.Pg, drivertype.MSSQL, drivertype.DuckDB, drivertype.ClickHouse:
		return true
	default:
		return false
	}
}

// isSQLiteFamily returns true for SQLite and rqlite, which store UUIDs as
// text in a "UUID TEXT COLLATE NOCASE" column.
func isSQLiteFamily(typ drivertype.Type) bool {
	return typ == drivertype.SQLite || typ == drivertype.Rqlite
}

// wantUUIDResultKind returns the kind that a query result reports for a
// column created from kind.UUID on src.
func wantUUIDResultKind(src *source.Source) kind.Kind {
	switch src.Type { //nolint:exhaustive // Remaining SQL engines store text.
	case drivertype.Pg, drivertype.MSSQL, drivertype.DuckDB, drivertype.ClickHouse,
		drivertype.SQLite, drivertype.Rqlite:
		return kind.UUID
	default:
		// MySQL, MariaDB and Oracle.
		return kind.Text
	}
}

// wantUUIDColType returns the column type that inspect reports for a column
// created from kind.UUID on src. The comparison is case-insensitive.
func wantUUIDColType(src *source.Source) string {
	switch src.Type { //nolint:exhaustive // Only SQL engines are created into.
	case drivertype.Pg:
		return "uuid"
	case drivertype.MSSQL:
		return "uniqueidentifier"
	case drivertype.DuckDB, drivertype.ClickHouse:
		return "UUID"
	case drivertype.SQLite, drivertype.Rqlite:
		// PRAGMA table_xinfo reports the declared type without the collation.
		return "UUID TEXT"
	case drivertype.MySQL:
		// Also MariaDB.
		return "char(36)"
	case drivertype.Oracle:
		return "VARCHAR2(36)"
	case drivertype.Databricks:
		// Databricks has no UUID type: sq creates a UUID column as STRING.
		// The driver is read-only until the writes PR, so no test reaches
		// this yet.
		return "STRING"
	default:
		return ""
	}
}

// TestKindUUID_RoundTrip creates a table with kind.UUID columns on each SQL
// engine, inserts UUID values, and reads them back.
func TestKindUUID_RoundTrip(t *testing.T) {
	t.Parallel()

	handles := sakila.SQLAll()
	for _, handle := range handles {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			tu.SkipShort(t, !sakila.IsSQLEmbedded(handle))

			th := testh.New(t)
			src := th.Source(handle)
			drvr := th.SQLDriverFor(src)

			tblDef := schema.NewTable(
				stringz.UniqTableName("test_uuid_rt"),
				[]string{"id", "u", "n"},
				[]kind.Kind{kind.Int, kind.UUID, kind.UUID},
			)
			tblDef.Cols[1].NotNull = true

			rows := [][]any{
				{int64(1), uuidCanonical, nil},
				{int64(2), uuidz.Nil, uuidV7},
				{int64(3), uuidMax, nil},
				{int64(4), uuidV7, nil},
				{int64(5), uuidMSVariant, nil},
				{int64(6), uuidUpper, nil},
			}
			require.Equal(t, int64(len(rows)), th.CreateTable(true, src, tblDef, rows...))

			tbl := drvr.Dialect().Enquote(tblDef.Name)
			query := fmt.Sprintf("SELECT %s, %s, %s FROM %s ORDER BY %s",
				drvr.Dialect().Enquote("id"), drvr.Dialect().Enquote("u"),
				drvr.Dialect().Enquote("n"), tbl, drvr.Dialect().Enquote("id"))
			sink, err := th.QuerySQL(src, nil, query)
			require.NoError(t, err)
			require.Len(t, sink.Recs, len(rows))
			require.Equal(t, wantUUIDResultKind(src), sink.RecMeta[1].Kind())
			require.Equal(t, wantUUIDResultKind(src), sink.RecMeta[2].Kind())

			wantU := []string{uuidCanonical, uuidz.Nil, uuidMax, uuidV7, uuidMSVariant}
			for i, want := range wantU {
				require.Equal(t, want, sink.Recs[i][1], "row %d", i+1)
			}

			// The NULL in a nullable UUID column stays NULL: insert munging
			// replaces nil with the nil UUID only for a NOT NULL column.
			require.Nil(t, sink.Recs[0][2])
			require.Equal(t, uuidV7, sink.Recs[1][2])

			// Uppercase input: the native UUID types return canonical
			// lowercase text. The text-backed engines (SQLite, rqlite,
			// MySQL, MariaDB and Oracle) store the text as given.
			if isNativeUUIDType(src.Type) {
				require.Equal(t, uuidUpperLow, sink.Recs[5][1])
			} else {
				require.Equal(t, uuidUpper, sink.Recs[5][1])
			}

			// A string literal compares against the UUID column.
			slq := fmt.Sprintf(`%s.%s | where(.u == "%s")`, handle, tblDef.Name, uuidCanonical)
			sink, err = th.QuerySLQ(slq, nil)
			require.NoError(t, err)
			require.Len(t, sink.Recs, 1)

			if isSQLiteFamily(src.Type) {
				// COLLATE NOCASE: the lowercase filter matches the value
				// stored in uppercase.
				slq = fmt.Sprintf(`%s.%s | where(.u == "%s")`, handle, tblDef.Name, uuidUpperLow)
				sink, err = th.QuerySLQ(slq, nil)
				require.NoError(t, err)
				require.Len(t, sink.Recs, 1)
				require.Equal(t, uuidUpper, sink.Recs[0][1])
			}
		})
	}
}

// requireUUIDDest inspects destTbl in destSrc, created by "sq sql --insert"
// from a single row (1, uuidCanonical, NULL) in columns id, u and n. It
// checks u's column type, that the values are canonical, and that n is nil.
func requireUUIDDest(t *testing.T, th *testh.Helper, destSrc *source.Source, destTbl string) {
	t.Helper()

	md, err := th.TableMetadata(destSrc, destTbl)
	require.NoError(t, err)
	var colU *metadata.Column
	for _, col := range md.Columns {
		// Oracle reports column names in uppercase.
		if strings.EqualFold(col.Name, "u") {
			colU = col
		}
	}
	require.NotNil(t, colU)
	gotType := colU.ColumnType
	if destSrc.Type == drivertype.ClickHouse {
		gotType = strings.TrimSuffix(strings.TrimPrefix(gotType, "Nullable("), ")")
	}
	require.True(t, strings.EqualFold(wantUUIDColType(destSrc), gotType),
		"want column type %q, got %q", wantUUIDColType(destSrc), colU.ColumnType)

	drvr := th.SQLDriverFor(destSrc)
	enq := drvr.Dialect().Enquote
	query := fmt.Sprintf("SELECT %s, %s FROM %s", enq("u"), enq("n"), enq(destTbl))
	sink, err := th.QuerySQL(destSrc, nil, query)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
	require.Equal(t, uuidCanonical, sink.Recs[0][0])
	require.Nil(t, sink.Recs[0][1])

	if isSQLiteFamily(destSrc.Type) {
		// Inspect doesn't report the collation, so check COLLATE NOCASE
		// with an uppercase comparison.
		query = fmt.Sprintf("SELECT %s FROM %s WHERE %s = '%s'",
			enq("u"), enq(destTbl), enq("u"), strings.ToUpper(uuidCanonical))
		sink, err = th.QuerySQL(destSrc, nil, query)
		require.NoError(t, err)
		require.Len(t, sink.Recs, 1)
	}
}

// TestKindUUID_Insert copies UUID columns into a new table via
// "sq sql --insert", so that the destination table is created from the
// source kinds. It checks the created column type and the copied values.
func TestKindUUID_Insert(t *testing.T) {
	t.Parallel()

	const (
		pgQuery   = "SELECT 1 AS id, '" + uuidCanonical + "'::uuid AS u, NULL::uuid AS n"
		duckQuery = "SELECT 1 AS id, '" + uuidCanonical + "'::UUID AS u, NULL::UUID AS n"
	)

	type leg struct {
		origin string
		query  string
		dest   string
	}

	legs := []leg{
		{origin: sakila.Pg, query: pgQuery, dest: sakila.SL3},
		{origin: sakila.Pg, query: pgQuery, dest: sakila.Duck},
	}
	for _, dest := range sakila.SQLAllExternal() {
		legs = append(legs, leg{origin: sakila.Duck, query: duckQuery, dest: dest})
	}

	for _, lg := range legs {
		t.Run(tu.Name(lg.origin, lg.dest), func(t *testing.T) {
			t.Parallel()
			tu.SkipShort(t, true)

			th := testh.New(t)
			originSrc, destSrc := th.Source(lg.origin), th.Source(lg.dest)
			if lg.dest == sakila.DBX {
				th.DBXWritable() // The --insert below writes to the dest.
			}
			destTbl := stringz.UniqTableName("test_uuid_insert")
			if isReadOnly(th, destSrc) {
				err := testrun.New(th.Context, t, nil).Add(*originSrc, *destSrc).Hush().
					Exec("sql", "--src", originSrc.Handle, "--insert", destSrc.Handle+"."+destTbl, lg.query)
				requireUnsupported(t, err)
				return
			}
			th.Cleanup.Add(func() { th.DropTable(destSrc, tablefq.From(destTbl)) })

			tr := testrun.New(th.Context, t, nil).Add(*originSrc, *destSrc).Hush()
			err := tr.Exec("sql", "--src", originSrc.Handle,
				"--insert", destSrc.Handle+"."+destTbl, lg.query)
			require.NoError(t, err)

			requireUUIDDest(t, th, destSrc, destTbl)
		})
	}

	t.Run("csv_to_duck", func(t *testing.T) {
		t.Parallel()

		// The CSV holds the UUID in uppercase; ingest lowercases it.
		csvPath := filepath.Join(tu.TempDir(t), "uuid.csv")
		csvData := "id,u,n\n1," + strings.ToUpper(uuidCanonical) + ",\n"
		require.NoError(t, os.WriteFile(csvPath, []byte(csvData), 0o600))
		csvSrc := &source.Source{Handle: "@uuid_csv", Type: drivertype.CSV, Location: csvPath}

		th := testh.New(t)
		destSrc := th.Source(sakila.Duck)
		destTbl := stringz.UniqTableName("test_uuid_insert")
		th.Cleanup.Add(func() { th.DropTable(destSrc, tablefq.From(destTbl)) })

		tr := testrun.New(th.Context, t, nil).Add(*csvSrc, *destSrc).Hush()
		err := tr.Exec("sql", "--src", csvSrc.Handle,
			"--insert", destSrc.Handle+"."+destTbl, "SELECT * FROM data")
		require.NoError(t, err)

		requireUUIDDest(t, th, destSrc, destTbl)
	})
}

// TestKindUUID_InsertEmpty copies a UUID column holding an empty string,
// from a CSV source ingested with driver.csv.empty-as-null=false, via
// "sq sql --insert" to each SQL engine. A destination that stores the UUID
// as text keeps the empty string. A native UUID type can't hold it, so the
// empty string is inserted as NULL, and the insert doesn't fail. Oracle
// treats an empty string as NULL.
func TestKindUUID_InsertEmpty(t *testing.T) {
	t.Parallel()

	handles := sakila.SQLAll()
	for _, handle := range handles {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			tu.SkipShort(t, !sakila.IsSQLEmbedded(handle))

			csvPath := filepath.Join(tu.TempDir(t), "uuid_empty.csv")
			csvData := "id,u\n1," + strings.ToUpper(uuidCanonical) + "\n2,\n"
			require.NoError(t, os.WriteFile(csvPath, []byte(csvData), 0o600))
			csvSrc := &source.Source{
				Handle:   "@uuid_empty_csv",
				Type:     drivertype.CSV,
				Location: csvPath,
				Options: options.Options{
					csv.OptEmptyAsNull.Key():     false,
					driver.OptIngestHeader.Key(): true,
				},
			}

			th := testh.New(t)
			destSrc := th.Source(handle)
			if handle == sakila.DBX {
				th.DBXWritable() // The --insert below writes to the dest.
			}
			destTbl := stringz.UniqTableName("test_uuid_insert_empty")
			if isReadOnly(th, destSrc) {
				err := testrun.New(th.Context, t, nil).Add(*csvSrc, *destSrc).Hush().
					Exec("sql", "--src", csvSrc.Handle, "--insert", destSrc.Handle+"."+destTbl, "SELECT * FROM data")
				requireUnsupported(t, err)
				return
			}
			th.Cleanup.Add(func() { th.DropTable(destSrc, tablefq.From(destTbl)) })

			tr := testrun.New(th.Context, t, nil).Add(*csvSrc, *destSrc).Hush()
			err := tr.Exec("sql", "--src", csvSrc.Handle,
				"--insert", destSrc.Handle+"."+destTbl, "SELECT * FROM data")
			require.NoError(t, err)

			var wantEmpty any
			switch destSrc.Type { //nolint:exhaustive // Only SQL engines are created into.
			case drivertype.SQLite, drivertype.Rqlite, drivertype.MySQL:
				// Also MariaDB.
				wantEmpty = ""
			default:
				// Postgres, SQL Server, DuckDB and ClickHouse have a native
				// UUID type. Oracle treats an empty string as NULL.
				wantEmpty = nil
			}

			drvr := th.SQLDriverFor(destSrc)
			enq := drvr.Dialect().Enquote
			query := fmt.Sprintf("SELECT %s FROM %s ORDER BY %s", enq("u"), enq(destTbl), enq("id"))
			sink, err := th.QuerySQL(destSrc, nil, query)
			require.NoError(t, err)
			require.Len(t, sink.Recs, 2)
			require.Equal(t, uuidCanonical, sink.Recs[0][0])
			require.Equal(t, wantEmpty, sink.Recs[1][0])
		})
	}
}

// TestKindUUID_CrossSourceJoin joins a native UUID column to a SQLite TEXT
// column holding the same values. A cross-source join runs in the scratch
// SQLite DB, where the UUID column is created as "UUID TEXT COLLATE NOCASE" and
// the TEXT column keeps the default BINARY collation.
//
// This also pins behavior for the planned DuckDB scratch DB, where comparing
// UUID to VARCHAR may need a cast.
//
// SQLite takes a comparison's collation from the left operand, so with an
// uppercase value in the TEXT column, the two operand orders differ:
// "uuid_col == text_col" ignores case and matches it, while
// "text_col == uuid_col" compares case-sensitively and doesn't. This is
// documented behavior, not a bug: the test pins both orders as they behave
// today.
func TestKindUUID_CrossSourceJoin(t *testing.T) {
	t.Parallel()

	for _, uuidHandle := range []string{sakila.Pg, sakila.Duck} {
		t.Run(uuidHandle, func(t *testing.T) {
			t.Parallel()
			tu.SkipShort(t, !sakila.IsSQLEmbedded(uuidHandle))

			th := testh.New(t)
			uuidSrc, textSrc := th.Source(uuidHandle), th.Source(sakila.SL3)

			uuidTbl := schema.NewTable(
				stringz.UniqTableName("test_uuid_join_u"),
				[]string{"uid", "u"},
				[]kind.Kind{kind.Int, kind.UUID},
			)
			th.CreateTable(true, uuidSrc, uuidTbl,
				[]any{int64(1), uuidCanonical},
				[]any{int64(2), uuidV7},
				[]any{int64(3), uuidMax},
				[]any{int64(4), uuidMSVariant},
			)

			textTbl := schema.NewTable(
				stringz.UniqTableName("test_uuid_join_t"),
				[]string{"tid", "t"},
				[]kind.Kind{kind.Int, kind.Text},
			)
			th.CreateTable(true, textSrc, textTbl,
				[]any{int64(10), uuidCanonical},
				[]any{int64(20), uuidV7},
				[]any{int64(30), strings.ToUpper(uuidMax)},
				[]any{int64(40), uuidUpper}, // No match on the UUID side.
			)

			testCases := []struct {
				name    string
				pred    string
				wantIDs []string
			}{
				{
					name:    "uuid_eq_text",
					pred:    ".u == .t",
					wantIDs: []string{"1:10", "2:20", "3:30"},
				},
				{
					name:    "text_eq_uuid",
					pred:    ".t == .u",
					wantIDs: []string{"1:10", "2:20"},
				},
			}

			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					slq := fmt.Sprintf("%s.%s | join(%s.%s, %s) | .uid, .tid",
						uuidHandle, uuidTbl.Name, sakila.SL3, textTbl.Name, tc.pred)
					sink, err := th.QuerySLQ(slq, nil)
					require.NoError(t, err)

					gotIDs := make([]string, len(sink.Recs))
					for i, rec := range sink.Recs {
						gotIDs[i] = fmt.Sprintf("%v:%v", rec[0], rec[1])
					}
					require.ElementsMatch(t, tc.wantIDs, gotIDs)
				})
			}
		})
	}
}

// TestKindUUID_CrossSourceJoinDeclaredBinary pins the collation of a SQLite
// column declared "UUID COLLATE BINARY" in a join with a TEXT column that
// holds the same value in uppercase. Within one source, the join runs in
// SQLite with the declared collation, so it is case-sensitive and matches
// nothing. Across two sources, both tables are copied to the scratch DB,
// where the kind.UUID column is declared COLLATE NOCASE whatever its
// collation in the source, so with that column as the left operand the join
// ignores case and matches. This is documented behavior.
func TestKindUUID_CrossSourceJoinDeclaredBinary(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	uSrc, otherSrc := th.Source(sakila.SL3), th.Source(testsrc.EmptyDB)

	uTbl := stringz.UniqTableName("test_uuid_binary_u")
	th.ExecSQL(uSrc, fmt.Sprintf("CREATE TABLE %q (uid INTEGER, u UUID COLLATE BINARY)", uTbl))
	th.Cleanup.Add(func() { th.DropTable(uSrc, tablefq.From(uTbl)) })
	th.ExecSQL(uSrc, fmt.Sprintf("INSERT INTO %q (uid, u) VALUES (1, 'local-code')", uTbl))

	sTbl := stringz.UniqTableName("test_uuid_binary_s")
	for _, src := range []*source.Source{uSrc, otherSrc} {
		th.ExecSQL(src, fmt.Sprintf("CREATE TABLE %q (sid INTEGER, s TEXT)", sTbl))
		th.Cleanup.Add(func() { th.DropTable(src, tablefq.From(sTbl)) })
		th.ExecSQL(src, fmt.Sprintf("INSERT INTO %q (sid, s) VALUES (10, 'LOCAL-CODE')", sTbl))
	}

	testCases := []struct {
		name     string
		sHandle  string
		wantRecs int
	}{
		{name: "same_source", sHandle: uSrc.Handle, wantRecs: 0},
		{name: "cross_source", sHandle: otherSrc.Handle, wantRecs: 1},
	}

	for _, tc := range testCases {
		slq := fmt.Sprintf("%s.%s | join(%s.%s, .u == .s) | .uid, .sid",
			uSrc.Handle, uTbl, tc.sHandle, sTbl)
		sink, err := th.QuerySLQ(slq, nil)
		require.NoError(t, err, tc.name)
		require.Len(t, sink.Recs, tc.wantRecs, tc.name)
	}
}

// TestKindUUID_InsertDeclaredUUIDNonUUID copies a SQLite column declared
// UUID, which holds a value that isn't a UUID, via "sq sql --insert" into a
// new DuckDB table. SQLite doesn't enforce the declared type, but the column
// is read as kind.UUID, so the destination column is created with DuckDB's
// native UUID type, and the copy fails on the value that isn't a UUID. The
// documented workaround, casting the column to TEXT in the source query,
// creates a text column and keeps both values.
func TestKindUUID_InsertDeclaredUUIDNonUUID(t *testing.T) {
	t.Parallel()

	const legacy = "legacy-code"

	th := testh.New(t)
	slSrc, duckSrc := th.Source(sakila.SL3), th.Source(sakila.Duck)

	srcTbl := stringz.UniqTableName("test_uuid_declared")
	th.ExecSQL(slSrc, fmt.Sprintf("CREATE TABLE %q (id INTEGER, u UUID)", srcTbl))
	th.Cleanup.Add(func() { th.DropTable(slSrc, tablefq.From(srcTbl)) })
	th.ExecSQL(slSrc, fmt.Sprintf("INSERT INTO %q (id, u) VALUES (1, ?), (2, ?)", srcTbl),
		uuidCanonical, legacy)

	destTbl := stringz.UniqTableName("test_uuid_declared_dest")
	th.Cleanup.Add(func() { th.DropTable(duckSrc, tablefq.From(destTbl)) })
	tr := testrun.New(th.Context, t, nil).Add(*slSrc, *duckSrc).Hush()
	err := tr.Exec("sql", "--src", slSrc.Handle, "--insert", duckSrc.Handle+"."+destTbl,
		fmt.Sprintf("SELECT id, u FROM %q ORDER BY id", srcTbl))
	require.Error(t, err)
	require.Contains(t, err.Error(), legacy)

	castTbl := stringz.UniqTableName("test_uuid_declared_cast")
	th.Cleanup.Add(func() { th.DropTable(duckSrc, tablefq.From(castTbl)) })
	tr = testrun.New(th.Context, t, nil).Add(*slSrc, *duckSrc).Hush()
	err = tr.Exec("sql", "--src", slSrc.Handle, "--insert", duckSrc.Handle+"."+castTbl,
		fmt.Sprintf("SELECT id, CAST(u AS TEXT) AS u FROM %q ORDER BY id", srcTbl))
	require.NoError(t, err)

	sink, err := th.QuerySQL(duckSrc, nil, fmt.Sprintf(`SELECT u FROM %q ORDER BY id`, castTbl))
	require.NoError(t, err)
	require.Equal(t, []kind.Kind{kind.Text}, sink.RecMeta.Kinds())
	require.Len(t, sink.Recs, 2)
	require.Equal(t, uuidCanonical, sink.Recs[0][0])
	require.Equal(t, legacy, sink.Recs[1][0])
}

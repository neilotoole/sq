package sqlite3_test

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/testsrc"
	"github.com/neilotoole/sq/testh/tu"
)

func TestSimple(t *testing.T) {
	t.Parallel()

	const query = `SELECT * from actor limit 1`
	wantKinds := []kind.Kind{kind.Int, kind.Text, kind.Text, kind.Datetime}

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	sink, err := th.QuerySQL(src, nil, query)
	require.NoError(t, err)
	require.Equal(t, 1, len(sink.Recs))
	require.Equal(t, wantKinds, sink.RecMeta.Kinds())
	row := sink.Recs[0]
	for i := range row {
		require.NotNil(t, row[i])
	}
}

// TestScalarFuncsQuery performs a smoke test of executing
// a query with some scalar funcs to verify that
// column type info is being correctly determined.
func TestScalarFuncsQuery(t *testing.T) {
	t.Parallel()

	const query = `SELECT 'huzzah', NULL, ABS(film_id), LOWER(rating),
    	LAST_INSERT_ROWID(), MAX(rental_rate, replacement_cost)
		FROM film LIMIT 1`

	wantKinds := []kind.Kind{
		kind.Text,
		kind.Unknown,
		kind.Int,
		kind.Text,
		kind.Int,
		kind.Float,
	}

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	sink, err := th.QuerySQL(src, nil, query)
	require.NoError(t, err)
	require.Equal(t, 1, len(sink.Recs))
	require.Equal(t, wantKinds, sink.RecMeta.Kinds())
}

// TestTypeTime tests the behavior of CURRENT_TIME.
// Apparently it's coming back to us as a string, thus
// it will be interpreted as kind.Text, not kind.Time.
// This is probably the best we can do, without attempting
// to scan each value to check for time-ness.
func TestCurrentTime(t *testing.T) {
	t.Parallel()

	const query = `SELECT CURRENT_TIME AS time_now`

	wantKinds := []kind.Kind{
		kind.Text, // We wish this could be kind.Time
	}

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	sink, err := th.QuerySQL(src, nil, query)
	require.NoError(t, err)
	require.Equal(t, 1, len(sink.Recs))
	require.Equal(t, wantKinds, sink.RecMeta.Kinds())
}

func TestKindFromDBTypeName(t *testing.T) {
	t.Parallel()

	ctx := lg.NewContext(context.Background(), lgt.New(t))

	testCases := map[string]kind.Kind{
		"":                       kind.Bytes,
		"NUMERIC":                kind.Decimal,
		"INT":                    kind.Int,
		"INTEGER":                kind.Int,
		"TINYINT":                kind.Int,
		"SMALLINT":               kind.Int,
		"MEDIUMINT":              kind.Int,
		"BIGINT":                 kind.Int,
		"UNSIGNED BIG INT":       kind.Int,
		"INT2":                   kind.Int,
		"INT8":                   kind.Int,
		"CHARACTER(20)":          kind.Text,
		"VARCHAR(255)":           kind.Text,
		"VARYING CHARACTER(255)": kind.Text,
		"NCHAR(55)":              kind.Text,
		"NATIVE CHARACTER(70)":   kind.Text,
		"NVARCHAR(100)":          kind.Text,
		"TEXT":                   kind.Text,
		"CLOB":                   kind.Text,
		"REAL":                   kind.Float,
		"DOUBLE":                 kind.Float,
		"DOUBLE PRECISION":       kind.Float,
		"FLOAT":                  kind.Float,
		"DECIMAL(10,5)":          kind.Decimal,
		"BOOLEAN":                kind.Bool,
		"DATETIME":               kind.Datetime,
		"TIMESTAMP":              kind.Datetime,
		"DATE":                   kind.Date,
		"TIME":                   kind.Time,
		"UUID":                   kind.UUID,
		"uuid":                   kind.UUID,
		"UUID TEXT":              kind.UUID,
		"uuid text":              kind.UUID,
		"UUID  TEXT":             kind.UUID,
		"UUID\nTEXT":             kind.UUID,
		"DOUBLE  PRECISION":      kind.Float,
		"VARCHAR (255)":          kind.Text,
		"DECIMAL (10,2)":         kind.Decimal,
		"DATETIME (6)":           kind.Datetime,
	}

	for dbTypeName, wantKind := range testCases {
		gotKind := sqlite3.KindFromDBTypeName(ctx, "col", dbTypeName, nil)
		require.Equal(t, wantKind, gotKind, "%s should produce %s but got %s", dbTypeName)
	}
}

//nolint:lll
func TestRecordMetadata(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		tbl       string
		rowCount  int64
		colNames  []string
		colKinds  []kind.Kind
		scanTypes []reflect.Type
		colsMeta  []*metadata.Column
	}{
		{
			tbl:      sakila.TblActor,
			rowCount: sakila.TblActorCount,
			colNames: sakila.TblActorCols(),
			colKinds: []kind.Kind{kind.Int, kind.Text, kind.Text, kind.Datetime},
			scanTypes: []reflect.Type{
				sqlz.RTypeNullInt64, sqlz.RTypeNullString, sqlz.RTypeNullString,
				sqlite3.RTypeNullTime,
			},
			colsMeta: []*metadata.Column{
				{Name: "actor_id", Position: 1, PrimaryKey: true, AutoIncrement: true, BaseType: "INTEGER", ColumnType: "INTEGER", Kind: kind.Int, Nullable: false},
				{Name: "first_name", Position: 2, BaseType: "VARCHAR", ColumnType: "VARCHAR(45)", TypeParams: &sqlz.TypeParams{Length: new(int64(45))}, Kind: kind.Text, Nullable: false},
				{Name: "last_name", Position: 3, BaseType: "VARCHAR", ColumnType: "VARCHAR(45)", TypeParams: &sqlz.TypeParams{Length: new(int64(45))}, Kind: kind.Text, Nullable: false},
				{Name: "last_update", Position: 4, BaseType: "TIMESTAMP", ColumnType: "TIMESTAMP", Kind: kind.Datetime, Nullable: false, DefaultValue: "CURRENT_TIMESTAMP"},
			},
		},
		{
			tbl:       sakila.TblFilmActor,
			rowCount:  sakila.TblFilmActorCount,
			colNames:  sakila.TblFilmActorCols(),
			colKinds:  []kind.Kind{kind.Int, kind.Int, kind.Datetime},
			scanTypes: []reflect.Type{sqlz.RTypeNullInt64, sqlz.RTypeNullInt64, sqlite3.RTypeNullTime},
			colsMeta: []*metadata.Column{
				{Name: "actor_id", Position: 1, PrimaryKey: true, BaseType: "INT", ColumnType: "INT", Kind: kind.Int, Nullable: false},
				{Name: "film_id", Position: 2, PrimaryKey: true, BaseType: "INT", ColumnType: "INT", Kind: kind.Int, Nullable: false},
				{Name: "last_update", Position: 3, BaseType: "TIMESTAMP", ColumnType: "TIMESTAMP", Kind: kind.Datetime, Nullable: false},
			},
		},
		{
			tbl:      sakila.TblPayment,
			rowCount: sakila.TblPaymentCount,
			colNames: sakila.TblPaymentCols(),
			colKinds: []kind.Kind{kind.Int, kind.Int, kind.Int, kind.Int, kind.Decimal, kind.Datetime, kind.Datetime},
			scanTypes: []reflect.Type{
				sqlz.RTypeNullInt64, sqlz.RTypeNullInt64, sqlz.RTypeNullInt64,
				sqlz.RTypeNullInt64, sqlz.RTypeNullDecimal, sqlite3.RTypeNullTime, sqlite3.RTypeNullTime,
			},
			colsMeta: []*metadata.Column{
				{Name: "payment_id", Position: 1, PrimaryKey: true, BaseType: "INT", ColumnType: "INT", Kind: kind.Int, Nullable: false},
				{Name: "customer_id", Position: 2, BaseType: "INT", ColumnType: "INT", Kind: kind.Int, Nullable: false},
				{Name: "staff_id", Position: 3, BaseType: "SMALLINT", ColumnType: "SMALLINT", Kind: kind.Int, Nullable: false},
				{Name: "rental_id", Position: 4, BaseType: "INT", ColumnType: "INT", Kind: kind.Int, Nullable: true, DefaultValue: "NULL"},
				{Name: "amount", Position: 5, BaseType: "DECIMAL", ColumnType: "DECIMAL(5,2)", TypeParams: &sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2))}, Kind: kind.Decimal, Nullable: false},
				{Name: "payment_date", Position: 6, BaseType: "TIMESTAMP", ColumnType: "TIMESTAMP", Kind: kind.Datetime, Nullable: false},
				{Name: "last_update", Position: 7, BaseType: "TIMESTAMP", ColumnType: "TIMESTAMP", Kind: kind.Datetime, Nullable: false},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.tbl, func(t *testing.T) {
			t.Parallel()

			th, _, drvr, grip, db := testh.NewWith(t, sakila.SL3)

			query := fmt.Sprintf("SELECT %s FROM %s", strings.Join(tc.colNames, ", "), tc.tbl)
			rows, err := db.QueryContext(th.Context, query) //nolint:rowserrcheck
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, rows.Close()) })

			hasNext := rows.Next() // invoke rows.Next before invoking RecordMeta
			colTypes, err := rows.ColumnTypes()
			require.NoError(t, err)

			recMeta, _, err := drvr.RecordMeta(th.Context, colTypes, nil)
			require.NoError(t, err)
			require.Equal(t, len(tc.colNames), len(recMeta))

			scanDests := recMeta.NewScanRow()
			for hasNext {
				// Scan rows to verify scan dests are ok
				require.NoError(t, rows.Scan(scanDests...))
				hasNext = rows.Next()
			}

			require.NoError(t, rows.Err())

			gotScanTypes := recMeta.ScanTypes()
			require.Equal(t, len(tc.scanTypes), len(gotScanTypes))
			for i := range tc.scanTypes {
				require.Equal(t, tc.scanTypes[i], gotScanTypes[i])
			}

			// Now check our table metadata
			gotTblMeta, err := grip.TableMetadata(th.Context, tc.tbl, driver.MetadataOpts{})
			require.NoError(t, err)
			require.Equal(t, tc.tbl, gotTblMeta.Name)
			require.Equal(t, tc.rowCount, gotTblMeta.RowCount)
			require.Equal(t, len(tc.colsMeta), len(gotTblMeta.Columns))

			for i := range tc.colsMeta {
				require.Equal(t, *tc.colsMeta[i], *gotTblMeta.Columns[i])
			}
		})
	}
}

// TestForeignKeys_Sakila verifies that the sqlite3 driver populates
// foreign-key metadata from sakila.sqlite and that the cross-table
// incoming back-references are wired correctly via
// metadata.LinkForeignKeys. It also exercises the per-table
// TableMetadata path.
func TestForeignKeys_Sakila(t *testing.T) {
	t.Parallel()

	th, _, _, grip, _ := testh.NewWith(t, sakila.SL3)
	md, err := grip.SourceMetadata(th.Context, false, driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotNil(t, md)

	// film.language_id -> language.language_id (single-column FK).
	film := md.Table(sakila.TblFilm)
	require.NotNil(t, film, "table %s missing from source metadata", sakila.TblFilm)
	var filmToLanguage *metadata.ForeignKey
	for _, fk := range film.FK.Outgoing {
		if len(fk.Columns) == 1 && fk.Columns[0] == "language_id" {
			filmToLanguage = fk
			break
		}
	}
	require.NotNil(t, filmToLanguage, "film should have an outgoing FK on language_id")
	require.Equal(t, "language", filmToLanguage.RefTable)
	require.Equal(t, []string{"language_id"}, filmToLanguage.RefColumns)

	// Incoming back-reference on language table.
	language := md.Table("language")
	require.NotNil(t, language)
	var languageFromFilm *metadata.ForeignKey
	for _, fk := range language.FK.Incoming {
		if fk.Table == sakila.TblFilm && len(fk.Columns) == 1 && fk.Columns[0] == "language_id" {
			languageFromFilm = fk
			break
		}
	}
	require.NotNil(t, languageFromFilm, "language.FK.Incoming should include film.language_id")
	require.Same(t, filmToLanguage, languageFromFilm,
		"language.FK.Incoming entry must share identity with film.FK.Outgoing entry")

	// film_actor has two outgoing FKs (to film and to actor) on its
	// composite PK. The sakila.sqlite schema declares these as two
	// independent single-column FKs.
	filmActor := md.Table(sakila.TblFilmActor)
	require.NotNil(t, filmActor)
	require.NotEmpty(t, filmActor.FK.Outgoing)
	refs := make(map[string]bool, len(filmActor.FK.Outgoing))
	for _, fk := range filmActor.FK.Outgoing {
		refs[fk.RefTable] = true
	}
	require.True(t, refs["film"], "film_actor should have FK to film")
	require.True(t, refs["actor"], "film_actor should have FK to actor")

	// Per-table TableMetadata path also populates outgoing FKs.
	filmTbl, err := grip.TableMetadata(th.Context, sakila.TblFilm, driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotEmpty(t, filmTbl.FK.Outgoing,
		"TableMetadata should populate Table.FK.Outgoing for single-table inspect")

	// Per-table TableMetadata also populates Table.FK.Incoming. The
	// language table is referenced by film (twice — language_id and
	// original_language_id) and by nothing else.
	languageTbl, err := grip.TableMetadata(th.Context, "language", driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotEmpty(t, languageTbl.FK.Incoming,
		"TableMetadata should populate Table.FK.Incoming for single-table inspect")
	for _, fk := range languageTbl.FK.Incoming {
		require.Equal(t, sakila.TblFilm, fk.Table,
			"every incoming FK on language should originate from film")
	}
}

// TestIndexes_Sakila verifies that the sqlite3 driver populates index
// and unique-constraint metadata from sakila.sqlite. Sakila has no
// declared UNIQUE constraints, but it does carry a CREATE INDEX on
// film.language_id and a PK-backing autoindex on every table.
func TestIndexes_Sakila(t *testing.T) {
	t.Parallel()

	th, _, _, grip, _ := testh.NewWith(t, sakila.SL3)
	md, err := grip.SourceMetadata(th.Context, false, driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotNil(t, md)

	film := md.Table(sakila.TblFilm)
	require.NotNil(t, film)
	require.NotEmpty(t, film.Indexes, "film should report indexes")

	// At least one of film's indexes covers language_id (created by
	// the sakila schema for FK-join performance).
	var langIdx *metadata.Index
	for _, idx := range film.Indexes {
		if slices.Contains(idx.Columns, "language_id") {
			langIdx = idx
			break
		}
	}
	require.NotNil(t, langIdx, "film should have an index covering language_id")
	require.False(t, langIdx.Primary, "language_id index is not the PK")

	// Verify single-table TableMetadata path also populates indexes.
	filmTbl, err := grip.TableMetadata(th.Context, sakila.TblFilm, driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotEmpty(t, filmTbl.Indexes, "TableMetadata should populate Table.Indexes")
}

func TestPayments(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	sink, err := th.QuerySQL(src, nil, "SELECT * FROM payment")
	require.NoError(t, err)
	require.Equal(t, sakila.TblPaymentCount, len(sink.Recs))
}

// TestAggregateFuncsQuery performs a smoke test of executing
// a query with aggregate funcs to verify that
// column type info is being correctly determined.
func TestAggregateFuncsQuery(t *testing.T) {
	t.Parallel()

	const query = `SELECT COUNT(*),
		SUM(rental_rate),
		TOTAL(rental_rate),
		AVG(rental_rate),
		MAX(rental_rate),
		MIN(rental_rate),
		MAX(title),
		MAX(last_update),
		GROUP_CONCAT(rating,',')
	FROM film`

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	sink, err := th.QuerySQL(src, nil, query)
	require.NoError(t, err)
	require.Equal(t, 1, len(sink.Recs))
}

func BenchmarkDatabase_SourceMetadata(b *testing.B) {
	const numTables = 1000

	th, src, drvr, grip, db := testh.NewWith(b, testsrc.MiscDB)
	tblNames := createTypeTestTbls(th, src, numTables, true)

	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		srcMeta, err := grip.SourceMetadata(th.Context, false, driver.MetadataOpts{})
		require.NoError(b, err)
		require.True(b, len(srcMeta.Tables) > len(tblNames))
	}
	b.StopTimer()

	for _, tblName := range tblNames {
		require.NoError(b, drvr.DropTable(th.Context, db, tablefq.New(tblName), true))
	}
}

func TestGetTblRowCounts(t *testing.T) {
	const numTables = 10

	th, src, _, _, db := testh.NewWith(t, testsrc.MiscDB)

	tblNames := createTypeTestTbls(th, src, numTables, true)

	counts, err := sqlite3.GetTblRowCounts(th.Context, db, tblNames)
	require.NoError(t, err)
	require.Equal(t, len(tblNames), len(counts))
}

// TestGetTblRowCounts_MissingTableFallback deterministically exercises the
// concurrent-DROP fallback in getTblRowCounts: when the batched UNION ALL
// COUNT(*) fails with "no such table", it falls back to per-table COUNTs
// (countTblsIndividually), so that only the table that has vanished fails. Here
// a name that never existed stands in for one dropped mid-flight. Previously,
// the failed batch aborted the whole source scan (issue #1027).
func TestGetTblRowCounts_MissingTableFallback(t *testing.T) {
	th, _, _, _, db := testh.NewWith(t, sakila.SL3)

	counts, err := sqlite3.GetTblRowCounts(th.Context, db,
		[]string{sakila.TblActor, "no_such_table_zzz", sakila.TblFilm})
	require.NoError(t, err)
	require.Len(t, counts, 3)
	require.Equal(t, int64(sakila.TblActorCount), counts[0])
	require.Equal(t, int64(-1), counts[1], "vanished table has no count")
	require.Equal(t, int64(sakila.TblFilmCount), counts[2])
}

func BenchmarkGetTblRowCounts(b *testing.B) {
	const numTables = 1300

	th, src, drvr, _, db := testh.NewWith(b, testsrc.MiscDB)

	tblNames := createTypeTestTbls(th, src, numTables, true)

	testCases := []struct {
		name string
		fn   func(ctx context.Context, db sqlz.DB, tblNames []string) ([]int64, error)
	}{
		{name: "benchGetTblRowCountsBaseline", fn: benchGetTblRowCountsBaseline},
		{name: "getTblRowCounts", fn: sqlite3.GetTblRowCounts},
	}

	for _, tc := range testCases {
		b.Run(tc.name, func(b *testing.B) {
			for n := 0; n < b.N; n++ {
				counts, err := tc.fn(th.Context, db, tblNames)
				require.NoError(b, err)
				require.Len(b, counts, len(tblNames))
			}
		})
	}

	for _, tblName := range tblNames {
		require.NoError(b, drvr.DropTable(th.Context, db, tablefq.New(tblName), true))
	}
}

// benchGetTblRowCountsBaseline is a baseline impl of getTblRowCounts
// for benchmark comparison.
func benchGetTblRowCountsBaseline(ctx context.Context, db sqlz.DB, tblNames []string,
) ([]int64, error) {
	tblCounts := make([]int64, len(tblNames))

	for i := range tblNames {
		row := db.QueryRowContext(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %q", tblNames[i]))
		err := row.Scan(&tblCounts[i])
		if err != nil {
			return nil, errz.Err(err)
		}
	}

	return tblCounts, nil
}

// TestIndexes_ExpressionArity verifies that a functional/expression key
// position is preserved as an empty-string sentinel (so composite arity
// and position survive), and that an all-expression index is omitted.
func TestIndexes_ExpressionArity(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@idx_arity_sl3",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+tu.TempFile(t, "idx_arity.db")),
	}
	th.Add(src)
	grip := th.Open(src)
	ctx := context.Background()
	db, err := grip.DB(ctx)
	require.NoError(t, err)

	_, err = db.ExecContext(ctx, `CREATE TABLE t (a INT, b TEXT, c INT)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE INDEX ix_mixed ON t (a, lower(b), c)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE INDEX ix_allexpr ON t (lower(b))`)
	require.NoError(t, err)

	md, err := grip.TableMetadata(ctx, "t", driver.MetadataOpts{})
	require.NoError(t, err)

	idxByName := make(map[string]*metadata.Index, len(md.Indexes))
	for _, idx := range md.Indexes {
		idxByName[idx.Name] = idx
	}

	require.Contains(t, idxByName, "ix_mixed")
	require.Equal(t, []string{"a", "", "c"}, idxByName["ix_mixed"].Columns,
		"the lower(b) key position must be the empty-string sentinel")
	require.NotContains(t, idxByName, "ix_allexpr",
		"an all-expression index must be omitted")
}

// TestInspect_DDLMetadata exercises the DDL-derived inspect metadata that
// SQLite exposes nowhere but the CREATE statements in sqlite_master:
// generated columns (flag via pragma, expr via DDL), AUTOINCREMENT, CHECK
// constraints, triggers (timing + events), and view definitions. It uses a
// fresh temp DB so created objects can't leak into a shared fixture.
func TestInspect_DDLMetadata(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@inspect_ddl_sl3",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+tu.TempFile(t, "inspect_ddl.db")),
	}
	th.Add(src)
	grip := th.Open(src)
	ctx := th.Context
	db, err := grip.DB(ctx)
	require.NoError(t, err)

	// Statements are issued individually (not split on ";") because the
	// trigger body itself contains a semicolon.
	stmts := []string{
		`CREATE TABLE widget (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	price INTEGER NOT NULL CHECK (price > 0),
	discount INTEGER NOT NULL DEFAULT 0,
	dash_type "weird--type",
	block_type "foo/*bar*/baz",
	net INTEGER GENERATED ALWAYS AS (price - discount) STORED,
	CONSTRAINT chk_discount CHECK (discount < price)
)`,
		`CREATE TRIGGER widget_ai AFTER INSERT ON widget BEGIN SELECT 1; END`,
		`CREATE VIEW widget_view AS SELECT id, price FROM widget WHERE price > 10`,
	}
	for _, stmt := range stmts {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}

	t.Run("table_via_TableMetadata", func(t *testing.T) {
		t.Parallel()
		md, err := grip.TableMetadata(ctx, "widget", driver.MetadataOpts{})
		require.NoError(t, err)
		assertWidgetTable(t, md)
	})

	t.Run("view_via_TableMetadata", func(t *testing.T) {
		t.Parallel()
		md, err := grip.TableMetadata(ctx, "widget_view", driver.MetadataOpts{})
		require.NoError(t, err)
		require.Equal(t, sqlz.TableTypeView, md.TableType)
		require.NotEmpty(t, md.ViewDefinition)
		require.Contains(t, md.ViewDefinition, "SELECT")
	})

	t.Run("source_metadata", func(t *testing.T) {
		t.Parallel()
		md, err := grip.SourceMetadata(ctx, false, driver.MetadataOpts{})
		require.NoError(t, err)
		var widget, view *metadata.Table
		for _, tbl := range md.Tables {
			switch tbl.Name {
			case "widget":
				widget = tbl
			case "widget_view":
				view = tbl
			}
		}
		require.NotNil(t, widget, "widget table missing from source metadata")
		assertWidgetTable(t, widget)
		require.NotNil(t, view, "widget_view missing from source metadata")
		require.NotEmpty(t, view.ViewDefinition)
		require.Equal(t, int64(1), md.TableCount)
		require.Equal(t, int64(1), md.ViewCount)
	})
}

// assertWidgetTable asserts the DDL-derived metadata expected for the
// widget table created in TestInspect_DDLMetadata.
func assertWidgetTable(t *testing.T, md *metadata.Table) {
	t.Helper()

	colByName := make(map[string]*metadata.Column, len(md.Columns))
	for _, col := range md.Columns {
		colByName[col.Name] = col
	}

	require.True(t, colByName["id"].AutoIncrement, "id should be AUTOINCREMENT")
	require.True(t, colByName["net"].Generated, "net should be a generated column")
	require.Equal(t, "price - discount", colByName["net"].GeneratedExpr)
	require.False(t, colByName["price"].Generated)
	require.False(t, colByName["price"].AutoIncrement)
	require.Equal(t, "weird--type", colByName["dash_type"].BaseType)
	require.Equal(t, "foo/*bar*/baz", colByName["block_type"].BaseType)

	// Two CHECK constraints: one column-level (unnamed), one named table-level.
	require.Len(t, md.CheckConstraints, 2)
	var foundNamed bool
	for _, cc := range md.CheckConstraints {
		require.Equal(t, "widget", cc.Table)
		require.NotEmpty(t, cc.Clause)
		if cc.Name == "chk_discount" {
			foundNamed = true
			require.Contains(t, cc.Clause, "discount")
		}
	}
	require.True(t, foundNamed, "named CHECK constraint chk_discount not found")

	require.Len(t, md.Triggers, 1)
	trg := md.Triggers[0]
	require.Equal(t, "widget_ai", trg.Name)
	require.Equal(t, "widget", trg.Table)
	require.Equal(t, "AFTER", trg.Timing)
	require.Equal(t, []string{"INSERT"}, trg.Events)
	require.NotEmpty(t, trg.Definition)
	require.Nil(t, trg.Enabled, "SQLite triggers have no enabled state")
}

func TestInspect_DefaultReplay(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, columns, want string }{
		{"empty_name", `"" INTEGER DEFAULT (1 + 6)`, "(1 + 6)"},
		{"untyped_line_comment", "a DEFAULT (7 -- comment\n)", "(7 -- comment\n)"},
		// The bundled grammar predates digit separators. The other default
		// forces the parser fallback for the table.
		{
			"line_comment", "n INTEGER DEFAULT (1 + 6 -- comment\rmore\n), x INTEGER DEFAULT 1_2",
			"(1 + 6 -- comment\rmore\n)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			src := th.Add(&source.Source{
				Handle:   "@default_replay",
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+tu.TempFile(t, "default_replay.db")),
			})
			grip := th.Open(src)
			ctx := th.Context
			db, err := grip.DB(ctx)
			require.NoError(t, err)

			_, err = db.ExecContext(ctx, "CREATE TABLE original ("+tc.columns+")")
			require.NoError(t, err)
			tbl, err := grip.TableMetadata(ctx, "original", driver.MetadataOpts{})
			require.NoError(t, err)
			got := tbl.Columns[0].DefaultValue
			require.Equal(t, tc.want, got)

			decl := strings.TrimSpace("n " + tbl.Columns[0].ColumnType)
			_, err = db.ExecContext(ctx, "CREATE TABLE replay ("+decl+" DEFAULT "+got+")")
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, "INSERT INTO replay DEFAULT VALUES")
			require.NoError(t, err)
			var value int
			require.NoError(t, db.QueryRowContext(ctx, "SELECT n FROM replay").Scan(&value))
			require.Equal(t, 7, value)
			tbl, err = grip.TableMetadata(ctx, "replay", driver.MetadataOpts{})
			require.NoError(t, err)
			require.Equal(t, got, tbl.Columns[0].DefaultValue)

			srcMeta, err := grip.SourceMetadata(ctx, false, driver.MetadataOpts{})
			require.NoError(t, err)
			require.Equal(t, got, srcMeta.Table("original").Columns[0].DefaultValue)
			require.Equal(t, got, srcMeta.Table("replay").Columns[0].DefaultValue)
		})
	}
}

func TestInspect_CommentedTypeReplay(t *testing.T) {
	t.Parallel()
	for _, handle := range []string{sakila.SL3, sakila.RQ} {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()
			th := testh.New(t)
			var src *source.Source
			if handle == sakila.SL3 {
				src = th.Add(&source.Source{
					Handle:   "@commented_types",
					Location: location.Parse(drivertype.SQLite, "sqlite3://"+tu.TempFile(t, "commented_types.db")),
				})
			} else {
				src = th.Source(handle)
			}
			grip := th.Open(src)
			ctx := th.Context
			db, err := grip.DB(ctx)
			require.NoError(t, err)
			suffix := stringz.Uniq8()
			digits, unicode, replay, view := "digits_"+suffix, "unicode_"+suffix, "replay_"+suffix, "type_view_"+suffix
			t.Cleanup(func() {
				_, err := db.ExecContext(ctx, fmt.Sprintf("DROP VIEW IF EXISTS %q", view))
				require.NoError(t, err)
				for _, name := range []string{digits, unicode, replay} {
					_, err := db.ExecContext(ctx, fmt.Sprintf("DROP TABLE IF EXISTS %q", name))
					require.NoError(t, err)
				}
			})

			const decl = `a VARCHAR /* max */ (16), b "VARCHAR /* max */ (16)", c VARCHAR /* INT */ (16)`
			_, err = db.ExecContext(ctx, fmt.Sprintf("CREATE TABLE %q (%s, extra INT DEFAULT 1_000)", digits, decl))
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, fmt.Sprintf("CREATE TABLE %q (%s, é INT)", unicode, decl))
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, fmt.Sprintf("CREATE VIEW %q AS SELECT a, b FROM %q", view, digits))
			require.NoError(t, err)

			srcMeta, err := grip.SourceMetadata(ctx, false, driver.MetadataOpts{})
			require.NoError(t, err)
			for _, name := range []string{digits, unicode} {
				md, err := grip.TableMetadata(ctx, name, driver.MetadataOpts{})
				require.NoError(t, err)
				require.Equal(t, md.Columns, srcMeta.Table(name).Columns)
				require.Equal(t, "VARCHAR", md.Column("a").BaseType)
				require.Equal(t, &sqlz.TypeParams{Length: new(int64(16))}, md.Column("a").TypeParams)
				require.Equal(t, "VARCHAR /* max */ (16)", md.Column("a").ColumnType)
				require.Equal(t, md.Column("a").ColumnType, md.Column("b").BaseType)
				require.Nil(t, md.Column("b").TypeParams)
			}
			viewMeta, err := grip.TableMetadata(ctx, view, driver.MetadataOpts{})
			require.NoError(t, err)
			require.Equal(t, viewMeta.Columns, srcMeta.Table(view).Columns)
			for _, col := range viewMeta.Columns {
				require.Equal(t, "VARCHAR /* max */ (16)", col.BaseType)
				require.Nil(t, col.TypeParams)
			}

			col := srcMeta.Table(digits).Column("c")
			require.Equal(t, "VARCHAR /* INT */ (16)", col.ColumnType)
			canonical := sqlparser.RebuildColumnType(col.BaseType, col.TypeParams)
			require.Equal(t, "VARCHAR(16)", canonical)
			_, err = db.ExecContext(ctx, fmt.Sprintf("CREATE TABLE %q (raw %s, rebuilt %s)", replay, col.ColumnType, canonical))
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, fmt.Sprintf("INSERT INTO %q VALUES ('007', '007')", replay))
			require.NoError(t, err)
			var rawKind, rawValue, rebuiltKind, rebuiltValue string
			query := fmt.Sprintf("SELECT typeof(raw), quote(raw), typeof(rebuilt), quote(rebuilt) FROM %q", replay)
			require.NoError(t, db.QueryRowContext(ctx, query).Scan(&rawKind, &rawValue, &rebuiltKind, &rebuiltValue))
			require.Equal(t, []string{"integer", "7", "text", "'007'"}, []string{rawKind, rawValue, rebuiltKind, rebuiltValue})
		})
	}
}

func TestTableMetadata_CaseInsensitiveName(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@tblcase_sl3",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+tu.TempFile(t, "tblcase.db")),
	}
	th.Add(src)
	grip := th.Open(src)
	ctx := th.Context
	db, err := grip.DB(ctx)
	require.NoError(t, err)

	_, err = db.ExecContext(ctx, `
CREATE TABLE t (id INTEGER);
INSERT INTO t VALUES (1);
CREATE TRIGGER t_ai AFTER INSERT ON t BEGIN SELECT 1; END;
CREATE VIEW v AS SELECT id FROM t;
CREATE VIRTUAL TABLE vt USING fts4(content);`)
	require.NoError(t, err)

	md, err := grip.TableMetadata(ctx, "T", driver.MetadataOpts{})
	require.NoError(t, err)
	require.Equal(t, "t", md.Name)
	require.True(t, strings.HasSuffix(md.FQName, ".t"), md.FQName)
	require.Equal(t, sqlz.TableTypeTable, md.TableType)
	require.Equal(t, int64(1), md.RowCount)
	require.Len(t, md.Columns, 1)
	require.Equal(t, "id", md.Columns[0].Name)
	require.Len(t, md.Triggers, 1)
	require.Equal(t, "t_ai", md.Triggers[0].Name)

	md, err = grip.TableMetadata(ctx, "vT", driver.MetadataOpts{})
	require.NoError(t, err)
	require.Equal(t, "vt", md.Name)
	require.Equal(t, sqlz.TableTypeVirtual, md.TableType)

	md, err = grip.TableMetadata(ctx, "V", driver.MetadataOpts{})
	require.NoError(t, err)
	require.Equal(t, "v", md.Name)
	require.Equal(t, sqlz.TableTypeView, md.TableType)
	require.NotEmpty(t, md.ViewDefinition)

	md, err = grip.TableMetadata(ctx, "t", driver.MetadataOpts{})
	require.NoError(t, err)
	require.Equal(t, "t", md.Name)
	require.Equal(t, int64(1), md.RowCount)

	_, err = grip.TableMetadata(ctx, "missing", driver.MetadataOpts{})
	require.Error(t, err)
	require.True(t, errz.Has[*driver.NotExistError](err))
	require.NotContains(t, err.Error(), "Scan error")
	require.NotContains(t, err.Error(), "converting NULL")
}

// TestTableTriggers_CaseInsensitiveTableName verifies that a trigger whose
// ON clause names its table in a different case is still attached to that
// table. SQLite stores the ON clause's spelling in sqlite_master.tbl_name,
// so a trigger declared "ON Widget" has tbl_name "Widget" even though the
// table is "widget" (gh1311).
func TestTableTriggers_CaseInsensitiveTableName(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@trgcase_sl3",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+tu.TempFile(t, "trgcase.db")),
	}
	th.Add(src)
	grip := th.Open(src)
	ctx := th.Context
	db, err := grip.DB(ctx)
	require.NoError(t, err)

	// Statements are issued individually (not split on ";") because the
	// trigger bodies contain semicolons.
	stmts := []string{
		`CREATE TABLE widget (id INTEGER)`,
		`CREATE TRIGGER widget_ai AFTER INSERT ON Widget BEGIN SELECT 1; END`,
		`CREATE TRIGGER widget_bd BEFORE DELETE ON WIDGET BEGIN SELECT 1; END`,
		`CREATE VIEW widget_view AS SELECT id FROM widget`,
		`CREATE TRIGGER widget_view_ii INSTEAD OF INSERT ON Widget_View BEGIN SELECT 1; END`,
	}
	for _, stmt := range stmts {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}

	assertTriggers := func(t *testing.T, md *metadata.Table, wantTbl string, wantNames ...string) {
		t.Helper()
		require.NotNil(t, md)
		require.Len(t, md.Triggers, len(wantNames))
		for i, trg := range md.Triggers {
			require.Equal(t, wantNames[i], trg.Name)
			require.Equal(t, wantTbl, trg.Table)
		}
	}

	t.Run("table_via_TableMetadata", func(t *testing.T) {
		t.Parallel()
		for _, name := range []string{"widget", "WIDGET"} {
			md, err := grip.TableMetadata(ctx, name, driver.MetadataOpts{})
			require.NoError(t, err)
			assertTriggers(t, md, "widget", "widget_ai", "widget_bd")
		}
	})

	t.Run("view_via_TableMetadata", func(t *testing.T) {
		t.Parallel()
		md, err := grip.TableMetadata(ctx, "widget_view", driver.MetadataOpts{})
		require.NoError(t, err)
		assertTriggers(t, md, "widget_view", "widget_view_ii")
	})

	t.Run("source_metadata", func(t *testing.T) {
		t.Parallel()
		md, err := grip.SourceMetadata(ctx, false, driver.MetadataOpts{})
		require.NoError(t, err)
		assertTriggers(t, md.Table("widget"), "widget", "widget_ai", "widget_bd")
		assertTriggers(t, md.Table("widget_view"), "widget_view", "widget_view_ii")
	})
}

// TestTableMetadata_ProblematicTableNames reproduces gh777: getTableMetadata
// interpolated the table name with Go's %q, including into string-literal
// position. SQLite resolves a double-quoted token as an identifier first, so
// a table named after a sqlite_master column (name, type, sql) turned
// WHERE name = "name" into a tautology that matched the first sqlite_master
// row, and a table name containing a double quote was emitted with Go
// backslash escaping, which SQLite rejects outright.
func TestTableMetadata_ProblematicTableNames(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@tblnames_sl3",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+tu.TempFile(t, "tblnames.db")),
	}
	th.Add(src)
	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	// Create a view first so it occupies the first sqlite_master row. The
	// pre-fix tautology (WHERE name = "name") matched the first row of
	// sqlite_master, which would coincidentally report "table" if a table
	// happened to come first; a leading view makes the bug observable for
	// the "name" case too.
	_, err = db.ExecContext(th.Context, `CREATE VIEW aaa_view AS SELECT 1 AS x`)
	require.NoError(t, err)

	// A trigger may share a table's name in sqlite_master. Create the
	// trigger before the same-named table so the trigger row precedes the
	// table row: without the type filter in the metadata query, the
	// trigger row shadowed the table and the metadata was misreported.
	_, err = db.ExecContext(th.Context, `CREATE TABLE aab_other (x INTEGER)`)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context,
		`CREATE TRIGGER "shadowed" AFTER INSERT ON aab_other BEGIN SELECT 1; END`)
	require.NoError(t, err)

	tblNames := []string{"name", "type", "sql", `we"ird`, "shadowed"}
	for _, tblName := range tblNames {
		quoted := stringz.DoubleQuote(tblName)
		_, err = db.ExecContext(th.Context, fmt.Sprintf(
			"CREATE TABLE %s (id INTEGER PRIMARY KEY, val TEXT)", quoted,
		))
		require.NoError(t, err)
		_, err = db.ExecContext(th.Context, fmt.Sprintf(
			"INSERT INTO %s (val) VALUES ('a'), ('b')", quoted,
		))
		require.NoError(t, err)
	}

	for _, tblName := range tblNames {
		t.Run(tu.Name(tblName), func(t *testing.T) {
			t.Parallel()

			md, err := grip.TableMetadata(th.Context, tblName, driver.MetadataOpts{})
			require.NoError(t, err)
			require.Equal(t, tblName, md.Name)
			require.Equal(t, int64(2), md.RowCount)
			require.Equal(t, sqlz.TableTypeTable, md.TableType)
			require.Len(t, md.Columns, 2)
			require.Equal(t, "id", md.Columns[0].Name)
			require.Equal(t, "val", md.Columns[1].Name)
		})
	}
}

// TestTableMetadata_ForeignKeys_CaseInsensitiveRefTable verifies that a
// foreign key whose REFERENCES clause names its parent table in a different
// case is linked to that table. pragma_foreign_key_list reports the parent
// as spelled in the REFERENCES clause, so "REFERENCES PARENT" on table
// "parent" was reported with ref_table PARENT, and inspect of parent
// listed no incoming foreign key (gh1311).
func TestTableMetadata_ForeignKeys_CaseInsensitiveRefTable(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@fkcase_sl3",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+tu.TempFile(t, "fkcase.db")),
	}
	th.Add(src)
	grip := th.Open(src)
	ctx := th.Context
	db, err := grip.DB(ctx)
	require.NoError(t, err)

	_, err = db.ExecContext(ctx, `
CREATE TABLE parent (id INTEGER PRIMARY KEY);
CREATE TABLE child (id INTEGER PRIMARY KEY, pid INTEGER REFERENCES PARENT (id));`)
	require.NoError(t, err)

	assertChildOutgoing := func(t *testing.T, md *metadata.Table) {
		t.Helper()
		require.NotNil(t, md)
		require.NotNil(t, md.FK)
		require.Len(t, md.FK.Outgoing, 1)
		require.Equal(t, "child", md.FK.Outgoing[0].Table)
		require.Equal(t, "parent", md.FK.Outgoing[0].RefTable)
	}
	assertParentIncoming := func(t *testing.T, md *metadata.Table) {
		t.Helper()
		require.NotNil(t, md)
		require.NotNil(t, md.FK, "parent should have an incoming foreign key")
		require.Len(t, md.FK.Incoming, 1)
		require.Equal(t, "child", md.FK.Incoming[0].Table)
		require.Equal(t, "parent", md.FK.Incoming[0].RefTable)
	}

	t.Run("table_via_TableMetadata", func(t *testing.T) {
		t.Parallel()
		md, err := grip.TableMetadata(ctx, "child", driver.MetadataOpts{})
		require.NoError(t, err)
		assertChildOutgoing(t, md)

		for _, name := range []string{"parent", "PARENT"} {
			md, err = grip.TableMetadata(ctx, name, driver.MetadataOpts{})
			require.NoError(t, err)
			assertParentIncoming(t, md)
		}
	})

	t.Run("source_metadata", func(t *testing.T) {
		t.Parallel()
		md, err := grip.SourceMetadata(ctx, false, driver.MetadataOpts{})
		require.NoError(t, err)
		assertChildOutgoing(t, md.Table("child"))
		assertParentIncoming(t, md.Table("parent"))
	})
}

// TestColumnNullable_RowidAlias verifies that a primary key column that is
// the table's rowid alias reports Nullable=false even without an explicit NOT
// NULL, while any other primary key column without NOT NULL stays nullable:
// SQLite allows NULL in every primary key column except the rowid alias.
// Both the single-table and whole-source metadata paths are checked.
func TestColumnNullable_RowidAlias(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@rowid_alias_sl3",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+tu.TempFile(t, "rowid_alias.db")),
	}
	th.Add(src)
	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	testCases := []struct {
		tbl          string
		ddl          string
		wantNullable map[string]bool // key column name to want Nullable
	}{
		{"t_integer", `CREATE TABLE t_integer (id INTEGER PRIMARY KEY, v TEXT)`, map[string]bool{"id": false}},
		{"t_lower", `CREATE TABLE t_lower (id integer primary key, v TEXT)`, map[string]bool{"id": false}},
		{"t_tbl_pk", `CREATE TABLE t_tbl_pk (id INTEGER, v TEXT, PRIMARY KEY (id))`, map[string]bool{"id": false}},
		// The table-constraint DESC form is still a rowid alias.
		{
			"t_tbl_pk_desc", `CREATE TABLE t_tbl_pk_desc (id INTEGER, v TEXT, PRIMARY KEY (id DESC))`,
			map[string]bool{"id": false},
		},
		// The column-constraint DESC form is not a rowid alias (SQLite quirk).
		{
			"t_col_pk_desc", `CREATE TABLE t_col_pk_desc (id INTEGER PRIMARY KEY DESC, v TEXT)`,
			map[string]bool{"id": true},
		},
		{"t_int", `CREATE TABLE t_int (id INT PRIMARY KEY, v TEXT)`, map[string]bool{"id": true}},
		{"t_bigint", `CREATE TABLE t_bigint (id BIGINT PRIMARY KEY, v TEXT)`, map[string]bool{"id": true}},
		{
			"t_composite", `CREATE TABLE t_composite (a INTEGER, b INTEGER, PRIMARY KEY (a, b))`,
			map[string]bool{"a": true, "b": true},
		},
		{"t_not_null", `CREATE TABLE t_not_null (id INT PRIMARY KEY NOT NULL, v TEXT)`, map[string]bool{"id": false}},
		{
			"t_without_rowid", `CREATE TABLE t_without_rowid (id INTEGER PRIMARY KEY, v TEXT) WITHOUT ROWID`,
			map[string]bool{"id": false},
		},
	}

	for _, tc := range testCases {
		_, err = db.ExecContext(th.Context, tc.ddl)
		require.NoError(t, err)
	}

	srcMeta, err := grip.SourceMetadata(th.Context, false, driver.MetadataOpts{})
	require.NoError(t, err)

	for _, tc := range testCases {
		t.Run(tc.tbl, func(t *testing.T) {
			t.Parallel()

			tblMeta, err := grip.TableMetadata(th.Context, tc.tbl, driver.MetadataOpts{})
			require.NoError(t, err)

			srcTblMeta := srcMeta.Table(tc.tbl)
			require.NotNil(t, srcTblMeta)

			for colName, wantNullable := range tc.wantNullable {
				col := tblMeta.Column(colName)
				require.NotNil(t, col)
				require.True(t, col.PrimaryKey)
				require.Equal(t, wantNullable, col.Nullable, "TableMetadata: %s.%s", tc.tbl, colName)

				col = srcTblMeta.Column(colName)
				require.NotNil(t, col)
				require.Equal(t, wantNullable, col.Nullable, "SourceMetadata: %s.%s", tc.tbl, colName)
			}

			// The non-key column is unaffected.
			if col := tblMeta.Column("v"); col != nil {
				require.True(t, col.Nullable)
			}
		})
	}
}

// TestListTableNames_SqlitePrefix verifies that only SQLite's internal tables,
// whose names start with "sqlite_", are filtered from the table listing. The
// filter was NOT LIKE 'sqlite_%', in which "_" matches any character, and
// LIKE ignores ASCII case, so it also dropped user tables and views such as
// "sqlite1data", "sqliteXview" and "SQLiteInfo". The incoming foreign-key lookup had the same filter, so a foreign key
// declared on "sqlite1child" was missing from its parent's metadata. See
// #1534.
func TestListTableNames_SqlitePrefix(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{
		Handle:   "@sqlite_prefix_sl3",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+tu.TempFile(t, "sqlite_prefix.db")),
	}
	th.Add(src)
	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	for _, stmt := range []string{
		// AUTOINCREMENT, plus a row, creates sqlite_sequence; ANALYZE creates
		// sqlite_stat1. Both are internal tables that must stay filtered.
		`CREATE TABLE parent (id INTEGER PRIMARY KEY AUTOINCREMENT)`,
		`INSERT INTO parent DEFAULT VALUES`,
		`CREATE TABLE sqlite1data (v INTEGER)`,
		`CREATE TABLE SQLiteInfo (v INTEGER)`,
		`CREATE TABLE sqlite1child (pid INTEGER REFERENCES parent (id))`,
		`CREATE VIEW sqliteXview AS SELECT 1 AS x`,
		`ANALYZE`,
	} {
		_, err = db.ExecContext(th.Context, stmt)
		require.NoError(t, err, stmt)
	}

	rows, err := db.QueryContext(th.Context,
		`SELECT name FROM sqlite_master WHERE substr(name, 1, 7) = 'sqlite_' ORDER BY name`)
	require.NoError(t, err)
	internal, err := sqlz.RowsScanColumn[string](th.Context, rows)
	require.NoError(t, err)
	// With the sqlite_stat4 build tag, ANALYZE also creates sqlite_stat4.
	require.Subset(t, internal, []string{"sqlite_sequence", "sqlite_stat1"},
		"test setup must create internal tables, to check that they're filtered")

	drvr := grip.SQLDriver()

	got, err := drvr.ListTableNames(th.Context, db, "", true, true)
	require.NoError(t, err)
	require.Equal(t, []string{"SQLiteInfo", "parent", "sqlite1child", "sqlite1data", "sqliteXview"}, got)

	got, err = drvr.ListTableNames(th.Context, db, "", true, false)
	require.NoError(t, err)
	require.Equal(t, []string{"SQLiteInfo", "parent", "sqlite1child", "sqlite1data"}, got)

	got, err = drvr.ListTableNames(th.Context, db, "", false, true)
	require.NoError(t, err)
	require.Equal(t, []string{"sqliteXview"}, got)

	md, err := grip.TableMetadata(th.Context, "parent", driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotNil(t, md.FK, "parent must have an incoming foreign key")
	require.Len(t, md.FK.Incoming, 1)
	require.Equal(t, "sqlite1child", md.FK.Incoming[0].Table)
	require.Equal(t, "parent", md.FK.Incoming[0].RefTable)
}

// TestMetadata_UntypedColumn_MaxOpenOne verifies that TableMetadata and
// SourceMetadata do not hang when conn.max-open is 1 and tables, views, or
// virtual tables have columns with no declared type. Previously, both
// getTableMetadata and getAllTableMetadata ran SELECT typeof(...) on the same
// *sql.DB while the pragma_table_xinfo rows were still open, deadlocking on a
// single-connection pool. See #1758.
func TestMetadata_UntypedColumn_MaxOpenOne(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := &source.Source{
		Handle:   "@untyped_max_open_one_sl3",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+tu.TempFile(t, "untyped_max_open_one.db")),
		Options: options.Options{
			driver.OptConnMaxOpen.Key(): 1,
		},
	}
	th.Add(src)
	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	for _, stmt := range []string{
		`CREATE TABLE t_single (v)`,
		`INSERT INTO t_single VALUES (1), (2)`,
		`CREATE TABLE t_multi (id INTEGER PRIMARY KEY, a, label TEXT, b, "c ""q""", d DEFAULT null)`,
		`INSERT INTO t_multi (id, a, label, b, "c ""q""") VALUES (1, 'hello', 'lbl', 3.5, X'CAFE')`,
		`CREATE TABLE t_empty (x, y)`,
		`CREATE VIEW v_untyped AS SELECT 42 AS n, 'ok' AS s, a FROM t_multi`,
		`CREATE VIRTUAL TABLE vt_fts USING fts4(title, body)`,
		`INSERT INTO vt_fts VALUES ('hello', 'world')`,
	} {
		_, err = db.ExecContext(th.Context, stmt)
		require.NoError(t, err, stmt)
	}

	// Each metadata call gets its own deadline, so a hang shows as a
	// failure of the call that hung, and a slow runner doesn't add up the
	// time of all the calls against one deadline.
	callCtx := func() context.Context {
		ctx, cancel := context.WithTimeout(th.Context, 10*time.Second)
		t.Cleanup(cancel)
		return ctx
	}

	type wantCol struct {
		name         string
		baseType     string
		defaultValue string
		kind         kind.Kind
	}

	wantTables := map[string]struct {
		tableType string
		rowCount  int64
		cols      []wantCol
	}{
		"t_single": {
			tableType: sqlz.TableTypeTable,
			rowCount:  2,
			cols: []wantCol{
				{name: "v", kind: kind.Int},
			},
		},
		"t_multi": {
			tableType: sqlz.TableTypeTable,
			rowCount:  1,
			cols: []wantCol{
				{name: "id", baseType: "INTEGER", kind: kind.Int},
				{name: "a", kind: kind.Text},
				{name: "label", baseType: "TEXT", kind: kind.Text},
				{name: "b", kind: kind.Float},
				{name: `c "q"`, kind: kind.Bytes},
				{name: "d", defaultValue: "null", kind: kind.Unknown},
			},
		},
		"t_empty": {
			tableType: sqlz.TableTypeTable,
			rowCount:  0,
			cols: []wantCol{
				{name: "x", baseType: "", kind: kind.Bytes},
				{name: "y", baseType: "", kind: kind.Bytes},
			},
		},
		"v_untyped": {
			tableType: sqlz.TableTypeView,
			rowCount:  1,
			cols: []wantCol{
				{name: "n", kind: kind.Int},
				{name: "s", kind: kind.Text},
				{name: "a", baseType: "BLOB", kind: kind.Bytes},
			},
		},
		"vt_fts": {
			tableType: sqlz.TableTypeVirtual,
			rowCount:  1,
			cols: []wantCol{
				{name: "title", kind: kind.Text},
				{name: "body", kind: kind.Text},
			},
		},
	}

	assertTable := func(t *testing.T, label string, got *metadata.Table) {
		t.Helper()
		want, ok := wantTables[got.Name]
		require.True(t, ok, "%s: unexpected table %q", label, got.Name)
		require.Equal(t, want.tableType, got.TableType, "%s: table %s TableType", label, got.Name)
		require.Equal(t, want.rowCount, got.RowCount, "%s: table %s RowCount", label, got.Name)
		require.Len(t, got.Columns, len(want.cols), "%s: table %s column count", label, got.Name)
		for i, wc := range want.cols {
			col := got.Columns[i]
			require.Equal(t, wc.name, col.Name, "%s: %s col %d name", label, got.Name, i)
			require.Equal(t, wc.baseType, col.BaseType, "%s: %s.%s BaseType", label, got.Name, wc.name)
			require.Equal(t, wc.baseType, col.ColumnType, "%s: %s.%s ColumnType", label, got.Name, wc.name)
			require.Equal(t, wc.defaultValue, col.DefaultValue, "%s: %s.%s DefaultValue", label, got.Name, wc.name)
			require.Equal(t, int64(i+1), col.Position, "%s: %s.%s Position", label, got.Name, wc.name)
			require.Equal(t, wc.kind, col.Kind, "%s: %s.%s Kind", label, got.Name, wc.name)
		}
	}

	for tblName := range wantTables {
		tblMeta, err := grip.TableMetadata(callCtx(), tblName, driver.MetadataOpts{})
		require.NoError(t, err, "TableMetadata(%s)", tblName)
		assertTable(t, "TableMetadata", tblMeta)
	}

	srcMeta, err := grip.SourceMetadata(callCtx(), false, driver.MetadataOpts{})
	require.NoError(t, err, "SourceMetadata")
	for tblName := range wantTables {
		tblMeta := srcMeta.Table(tblName)
		require.NotNil(t, tblMeta, "SourceMetadata missing table %s", tblName)
		assertTable(t, "SourceMetadata", tblMeta)
	}
}

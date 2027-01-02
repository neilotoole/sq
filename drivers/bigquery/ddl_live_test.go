package bigquery_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/bigquery/bqfixture"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// liveDB is the run dataset, for a test that writes to it.
type liveDB struct {
	t    *testing.T
	ctx  context.Context
	th   *testh.Helper
	drvr driver.SQLDriver
	grip driver.Grip
	db   *sql.DB
}

// newLiveDB returns the run dataset. It skips the test if there's none.
func newLiveDB(t *testing.T) *liveDB {
	t.Helper()
	th := testh.New(t)
	src := th.Source(sakila.BQ)
	th.BQWritable()
	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	return &liveDB{t: t, ctx: th.Context, th: th, drvr: grip.SQLDriver(), grip: grip, db: db}
}

// newTable returns a unique table name, and drops any table of that name when
// the test ends.
func (l *liveDB) newTable(prefix string) string {
	l.t.Helper()
	name := stringz.UniqTableName(prefix)
	l.t.Cleanup(func() {
		require.NoError(l.t, l.drvr.DropTable(context.WithoutCancel(l.ctx), l.db, tablefq.New(name), true))
	})
	return name
}

// exec runs a statement, and returns the affected count.
func (l *liveDB) exec(query string) int64 {
	l.t.Helper()
	res, err := l.db.ExecContext(l.ctx, query)
	require.NoError(l.t, err, query)
	n, err := res.RowsAffected()
	require.NoError(l.t, err)
	return n
}

// count returns the number of rows that query, which starts with FROM, reads.
func (l *liveDB) count(query string) int64 {
	l.t.Helper()
	var n int64
	require.NoError(l.t, l.db.QueryRowContext(l.ctx, "SELECT COUNT(*) "+query).Scan(&n))
	return n
}

// metadata returns the metadata of tbl.
func (l *liveDB) metadata(tbl string) *metadata.Table {
	l.t.Helper()
	md, err := l.grip.TableMetadata(l.ctx, tbl, driver.WithRowCounts)
	require.NoError(l.t, err)
	return md
}

// exists returns true if tbl exists.
func (l *liveDB) exists(tbl string) bool {
	l.t.Helper()
	ok, err := l.drvr.TableExists(l.ctx, l.db, tbl)
	require.NoError(l.t, err)
	return ok
}

// insert inserts recs into names, columns of tbl, with a load job.
func (l *liveDB) insert(tbl string, names []string, recs ...record.Record) {
	l.t.Helper()
	conn, err := l.db.Conn(l.ctx)
	require.NoError(l.t, err)
	defer func() { require.NoError(l.t, conn.Close()) }()
	bi, err := l.drvr.NewBatchInsert(l.ctx, "Insert", conn, conn, l.grip.Source(), tbl, names)
	require.NoError(l.t, err)
	for _, rec := range recs {
		require.NoError(l.t, bi.Munge(rec))
		bi.RecordCh <- rec
	}
	close(bi.RecordCh)
	require.NoError(l.t, <-bi.ErrCh)
	require.Equal(l.t, int64(len(recs)), bi.Written())
}

// TestLive_CreateTable checks the columns of a new table, and that a load job
// can write to it straight away.
func TestLive_CreateTable(t *testing.T) {
	t.Parallel()
	l := newLiveDB(t)

	day := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	cols := []struct {
		name     string
		stored   string
		typ      string
		val      any
		knd      kind.Kind
		readKind kind.Kind
	}{
		{"id", "id", "INT64", int64(1), kind.Int, kind.Int},
		{"Price ($)", "Price ____1", "BIGNUMERIC", decimal.RequireFromString("1.5"), kind.Decimal, kind.Decimal},
		{"price ___", "price ___", "FLOAT64", 2.5, kind.Float, kind.Float},
		{"a.b", "a_b", "BOOL", true, kind.Bool, kind.Bool},
		{"Größe", "Größe", "STRING", "x", kind.Text, kind.Text},
		{"day", "day", "DATE", day, kind.Date, kind.Date},
		{"at", "at", "TIME", time.Date(1, 1, 1, 3, 4, 5, 0, time.UTC), kind.Time, kind.Time},
		{"when", "when", "DATETIME", day, kind.Datetime, kind.Datetime},
		{"raw", "raw", "BYTES", []byte{0, 255}, kind.Bytes, kind.Bytes},
		{"uuid", "uuid", "STRING", "x", kind.UUID, kind.Text},
		{"nothing", "nothing", "STRING", nil, kind.Null, kind.Text},
		{"unknown", "unknown", "STRING", nil, kind.Unknown, kind.Text},
	}
	tbl := l.newTable("create")
	tblDef := &schema.Table{Name: tbl, PKColName: "id"}
	rec := make(record.Record, len(cols))
	for i, c := range cols {
		// Unlike the primary key, "a.b" is NOT NULL.
		tblDef.Cols = append(tblDef.Cols, &schema.Column{Name: c.name, Kind: c.knd, NotNull: c.name == "a.b"})
		rec[i] = c.val
	}
	require.NoError(t, l.drvr.CreateTable(l.ctx, l.db, tblDef))
	l.insert(tbl, tblDef.ColNames(), rec)

	md := l.metadata(tbl)
	require.Equal(t, new(int64(1)), md.RowCount)
	require.Len(t, md.PKCols(), 1)
	require.Equal(t, "id", md.PKCols()[0].Name)
	for i, c := range cols {
		got := md.Columns[i]
		require.Equal(t, c.stored, got.Name)
		require.Equal(t, c.typ, got.ColumnType, c.name)
		require.Equal(t, c.readKind, got.Kind, c.name)
		require.Equal(t, c.name != "a.b", got.Nullable, c.name)
		if c.name == c.stored {
			require.Empty(t, got.Comment)
		} else {
			require.Equal(t, c.name, got.Comment)
		}
	}

	sink, err := l.th.QuerySQL(l.grip.Source(), nil, "SELECT * FROM "+tbl)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
	for i, c := range cols {
		if want, ok := c.val.(decimal.Decimal); ok {
			require.True(t, want.Equal(sink.Recs[0][i].(decimal.Decimal)), c.name)
			continue
		}
		require.Equal(t, c.val, sink.Recs[0][i], c.name)
	}

	// The table exists, and stays as it was.
	err = l.drvr.CreateTable(l.ctx, l.db, tblDef)
	require.ErrorContains(t, err, "Already Exists")
	require.Equal(t, driver.ExecErrRejected, driver.ExecErrClassifierFor(l.drvr)(err, true))
	require.Equal(t, int64(1), l.count("FROM "+tbl))
}

func TestLive_CopyTable(t *testing.T) {
	t.Parallel()
	for _, src := range []string{sakila.TblActor, sakila.TblFilm, "customer_list"} {
		for _, copyData := range []bool{true, false} {
			name := src + "_empty"
			if copyData {
				name = src + "_data"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				l := newLiveDB(t)
				var wantRows int64
				if copyData {
					wantRows = l.count("FROM " + src)
				}
				if name == "actor_data" {
					require.Equal(t, int64(sakila.TblActorCount), wantRows)
				}

				dest := l.newTable(name)
				n, err := l.drvr.CopyTable(l.ctx, l.db, tablefq.New(src), tablefq.New(dest), copyData)
				require.NoError(t, err)
				require.Equal(t, wantRows, n)
				require.Equal(t, wantRows, l.count("FROM "+dest))

				srcMD, got := l.metadata(src), l.metadata(dest)
				require.Equal(t, "TABLE", got.DBTableType)
				require.Len(t, got.Columns, len(srcMD.Columns))
				for i, col := range srcMD.Columns {
					require.Equal(t, col, got.Columns[i]) // Including the primary key.
				}
				require.Equal(t, srcMD.FK == nil, got.FK == nil)
				if srcMD.FK != nil {
					require.Len(t, got.FK.Outgoing, len(srcMD.FK.Outgoing))
				}

				_, err = l.drvr.CopyTable(l.ctx, l.db, tablefq.New(sakila.TblActor), tablefq.New(dest), copyData)
				require.ErrorContains(t, err, "already exists")
				require.Equal(t, wantRows, l.count("FROM "+dest))
			})
		}
	}
}

func TestLive_Truncate(t *testing.T) {
	t.Parallel()
	l := newLiveDB(t)
	tbl := l.newTable("truncate")
	l.exec("CREATE TABLE " + tbl + " AS SELECT * FROM UNNEST([1, 2, 3]) AS x")

	n, err := l.drvr.Truncate(l.ctx, l.grip.Source(), tbl, true)
	require.NoError(t, err)
	require.Equal(t, int64(3), n)
	require.Zero(t, l.count("FROM "+tbl))

	_, err = l.drvr.Truncate(l.ctx, l.grip.Source(), tbl+"_nope", true)
	require.True(t, errz.Has[*driver.NotExistError](err), "%v", err)
}

func TestLive_AlterAndDrop(t *testing.T) {
	t.Parallel()
	l := newLiveDB(t)
	tbl, renamed := l.newTable("alter"), l.newTable("alter_renamed")
	require.NoError(t, l.drvr.CreateTable(l.ctx, l.db, schema.NewTable(tbl, []string{"a"}, []kind.Kind{kind.Int})))

	require.NoError(t, l.drvr.AlterTableRename(l.ctx, l.db, tbl, renamed))
	require.False(t, l.exists(tbl))
	require.True(t, l.exists(renamed))

	require.NoError(t, l.drvr.AlterTableAddColumn(l.ctx, l.db, renamed, "It's ($)", kind.Decimal))
	require.NoError(t, l.drvr.AlterTableRenameColumn(l.ctx, l.db, renamed, "A", "b.c"))
	cols := l.metadata(renamed).Columns
	require.Len(t, cols, 2)
	require.Equal(t, "b_c", cols[0].Name)
	require.Equal(t, "It's ___", cols[1].Name)
	require.Equal(t, "It's ($)", cols[1].Comment)
	require.Equal(t, "BIGNUMERIC", cols[1].ColumnType)

	require.NoError(t, l.drvr.DropTable(l.ctx, l.db, tablefq.New(renamed), false))
	require.False(t, l.exists(renamed))
	require.NoError(t, l.drvr.DropTable(l.ctx, l.db, tablefq.New(renamed), true))
	err := l.drvr.DropTable(l.ctx, l.db, tablefq.New(renamed), false)
	require.True(t, errz.Has[*driver.NotExistError](err), "%v", err)

	withPK := l.newTable("alter_pk")
	def := schema.NewTable(withPK, []string{"id"}, []kind.Kind{kind.Int})
	def.PKColName = "id"
	require.NoError(t, l.drvr.CreateTable(l.ctx, l.db, def))
	err = l.drvr.AlterTableRename(l.ctx, l.db, withPK, l.newTable("alter_pk_renamed"))
	require.EqualError(t, err, "bigquery: Cannot rename a table with Primary Key constraints.")
	require.True(t, l.exists(withPK))
}

// TestLive_Schema creates a dataset, and drops it although it has a table.
func TestLive_Schema(t *testing.T) {
	t.Parallel()
	l := newLiveDB(t)
	name := stringz.UniqTableName("sq_test_run_schema")
	project, _ := l.th.BQDataset()
	dropped := false
	t.Cleanup(func() {
		if dropped {
			// An account that can delete only its own datasets, such as CI's,
			// gets "access denied" for one that doesn't exist, despite IF EXISTS.
			return
		}
		stmt := "DROP SCHEMA IF EXISTS `" + project + "`.`" + name + "` CASCADE"
		_, err := l.db.ExecContext(context.WithoutCancel(l.ctx), stmt)
		require.NoError(t, err)
	})

	require.NoError(t, l.drvr.CreateSchema(l.ctx, l.db, name))
	// With the label, a later run's sweep deletes the dataset if this run is
	// interrupted.
	l.exec("ALTER SCHEMA `" + project + "`.`" + name +
		"` SET OPTIONS (labels = [('" + bqfixture.Label + "', 'building')])")
	exists, err := l.drvr.SchemaExists(l.ctx, l.db, name)
	require.NoError(t, err)
	require.True(t, exists)

	dest := tablefq.T{Schema: name, Table: "copied"}
	n, err := l.drvr.CopyTable(l.ctx, l.db, tablefq.New(sakila.TblActor), dest, true)
	require.NoError(t, err)
	require.Equal(t, int64(sakila.TblActorCount), n)
	require.NoError(t, l.drvr.DropTable(l.ctx, l.db, dest, false))
	_, err = l.drvr.CopyTable(l.ctx, l.db, tablefq.New(sakila.TblActor), dest, false)
	require.NoError(t, err)

	require.NoError(t, l.drvr.DropSchema(l.ctx, l.db, name))
	exists, err = l.drvr.SchemaExists(l.ctx, l.db, name)
	require.NoError(t, err)
	require.False(t, exists)
	dropped = true
	require.True(t, l.exists(sakila.TblActor))
}

func TestLive_PreparedStmts(t *testing.T) {
	t.Parallel()
	l := newLiveDB(t)
	tbl := l.newTable("prepared")
	names := []string{"id", "Price ($)", "note", "day"}
	require.NoError(t, l.drvr.CreateTable(l.ctx, l.db,
		schema.NewTable(tbl, names, []kind.Kind{kind.Int, kind.Decimal, kind.Text, kind.Date})))

	insert, err := l.drvr.PrepareInsertStmt(l.ctx, l.db, tbl, names, 3)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, insert.Close()) })
	n, err := insert.Exec(l.ctx,
		int64(1), decimal.RequireFromString("0.1234567890123456789"), "a", "2024-01-02",
		int64(2), nil, nil, nil,
		nil, "7", "", time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	require.Equal(t, int64(3), n)

	update, err := l.drvr.PrepareUpdateStmt(l.ctx, l.db, tbl, []string{"note", "day"}, "id = ? OR note = ?")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, update.Close()) })
	n, err = update.Exec(l.ctx, "changed", nil, int64(2), "a")
	require.NoError(t, err)
	require.Equal(t, int64(2), n)

	require.Equal(t, int64(3), l.count("FROM "+tbl))
	require.Equal(t, int64(1), l.count("FROM "+tbl+
		" WHERE id = 1 AND `Price ___` = BIGNUMERIC '0.1234567890123456789' AND note = 'changed' AND day IS NULL"))
	require.Equal(t, int64(1), l.count("FROM "+tbl+
		" WHERE id = 2 AND `Price ___` IS NULL AND note = 'changed' AND day IS NULL"))
	require.Equal(t, int64(1), l.count("FROM "+tbl+
		" WHERE id IS NULL AND `Price ___` = 7 AND note = '' AND day = DATE '2024-01-03'"))
}

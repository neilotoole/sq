package mysql_test

import (
	"context"
	"errors"
	"testing"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/mysql"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

func TestKindFromDBTypeName(t *testing.T) {
	t.Parallel()

	ctx := lg.NewContext(context.Background(), lgt.New(t))

	testCases := map[string]kind.Kind{
		"":                 kind.Unknown,
		"INTEGER":          kind.Int,
		"INT":              kind.Int,
		"SMALLINT":         kind.Int,
		"TINYINT":          kind.Int,
		"MEDIUMINT":        kind.Int,
		"BIGINT":           kind.Int,
		"BIT":              kind.Int,
		"DECIMAL":          kind.Decimal,
		"DECIMAL(5,2)":     kind.Decimal,
		"NUMERIC":          kind.Decimal,
		"FLOAT":            kind.Float,
		"FLOAT(8)":         kind.Float,
		"FLOAT(7,4)":       kind.Float,
		"REAL":             kind.Float,
		"DOUBLE":           kind.Float,
		"DOUBLE PRECISION": kind.Float,
		"DATE":             kind.Date,
		"DATETIME":         kind.Datetime,
		"TIMESTAMP":        kind.Datetime,
		"TIME":             kind.Time,
		"YEAR":             kind.Int,
		"CHAR":             kind.Text,
		"VARCHAR":          kind.Text,
		"VARCHAR(64)":      kind.Text,
		"TINYTEXT":         kind.Text,
		"TEXT":             kind.Text,
		"MEDIUMTEXT":       kind.Text,
		"LONGTEXT":         kind.Text,
		"BINARY":           kind.Bytes,
		"BINARY(4)":        kind.Bytes,
		"VARBINARY":        kind.Bytes,
		"BLOB":             kind.Bytes,
		"MEDIUMBLOB":       kind.Bytes,
		"LONGBLOB":         kind.Bytes,
		"ENUM":             kind.Text,
		"SET":              kind.Text,
		"BOOL":             kind.Bool,
		"BOOLEAN":          kind.Bool,
	}

	for dbTypeName, wantKind := range testCases {
		gotKind := mysql.KindFromDBTypeName(ctx, "col", dbTypeName)
		require.Equal(t, wantKind, gotKind, "{%s} should produce %s but got %s", dbTypeName, wantKind, gotKind)
	}
}

func TestDatabase_SourceMetadata_MySQL(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, _, _, grip, _ := testh.NewWith(t, handle)
			md, err := grip.SourceMetadata(th.Context, false, driver.WithRowCounts)
			require.NoError(t, err)
			require.Equal(t, "sakila", md.Name)
			require.Equal(t, handle, md.Handle)

			tblActor := md.Tables[0]
			require.Equal(t, sakila.TblActor, tblActor.Name)
			require.Equal(t, new(int64(sakila.TblActorCount)), tblActor.RowCount)
			require.Equal(t, len(sakila.TblActorCols()), len(tblActor.Columns))
		})
	}
}

// TestSetTableRowCounts_Dropped verifies that the row count of a table that was
// dropped after it was listed is unknown, rather than zero.
func TestSetTableRowCounts_Dropped(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			db := th.OpenDB(th.Source(handle))
			actor := &metadata.Table{Name: sakila.TblActor}
			dropped := &metadata.Table{Name: stringz.UniqTableName("dropped")}
			err := mysql.SetTableRowCounts(th.Context, db, []*metadata.Table{dropped, actor}, driver.WithRowCounts)
			require.NoError(t, err)
			require.Nil(t, dropped.RowCount)
			require.Equal(t, new(int64(sakila.TblActorCount)), actor.RowCount)
		})
	}
}

func TestDatabase_TableMetadata(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, _, _, grip, _ := testh.NewWith(t, handle)
			md, err := grip.TableMetadata(th.Context, sakila.TblActor, driver.WithRowCounts)
			require.NoError(t, err)
			require.Equal(t, sakila.TblActor, md.Name)
		})
	}
}

func TestGetTableRowCounts(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, _, _, _, db := testh.NewWith(t, handle)

			counts, err := mysql.GetTableRowCountsBatch(th.Context, db, []string{sakila.TblActor, sakila.TblFilm})
			require.NoError(t, err)
			require.Len(t, counts, 2)
			require.Equal(t, int64(sakila.TblActorCount), counts[sakila.TblActor])
			require.Equal(t, int64(sakila.TblFilmCount), counts[sakila.TblFilm])
		})
	}
}

// TestGetTableRowCounts_Backslash verifies the row count of a table that has a
// backslash in its name.
func TestGetTableRowCounts_Backslash(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			st := newScriptTest(t, handle)
			_, err := st.exec("CREATE TABLE `a\\b` AS SELECT 1 AS id")
			require.NoError(t, err)

			md := st.sourceMetadata(t)
			require.Len(t, md.Tables, 1)
			require.Equal(t, `a\b`, md.Tables[0].Name)
			require.Equal(t, new(int64(1)), md.Tables[0].RowCount)
		})
	}
}

// TestSourceMetadata_NamesDifferInCase verifies that two tables whose names differ
// only in case are each listed once, with their own columns, keys and row count.
// MariaDB and old versions of MySQL ignore case when they compare names in
// information_schema.
func TestSourceMetadata_NamesDifferInCase(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			st := newScriptTest(t, handle)
			db, err := st.grip.DB(st.th.Context)
			require.NoError(t, err)
			var lowerCase int
			require.NoError(t, db.QueryRowContext(st.th.Context, "SELECT @@lower_case_table_names").Scan(&lowerCase))
			if lowerCase != 0 {
				t.Skip("the server ignores case in table names")
			}

			// The tables have the same number of rows, and a key with the same name.
			_, err = st.exec("CREATE TABLE `Sales` (id INT, a INT, CONSTRAINT uq UNIQUE (a)); " +
				"CREATE TABLE `sales` (id INT, b INT, c INT, CONSTRAINT uq UNIQUE (b, c)); " +
				"INSERT INTO `Sales` (id) VALUES (1), (2); " +
				"INSERT INTO `sales` (id) VALUES (1), (2)")
			require.NoError(t, err)

			md := st.sourceMetadata(t)
			require.Equal(t, int64(2), md.TableCount)
			require.Len(t, md.Tables, 2)
			for name, want := range map[string]struct{ cols, key []string }{
				"Sales": {cols: []string{"id", "a"}, key: []string{"a"}},
				"sales": {cols: []string{"id", "b", "c"}, key: []string{"b", "c"}},
			} {
				tbl := md.Table(name)
				require.NotNil(t, tbl, name)
				require.Equal(t, new(int64(2)), tbl.RowCount, name)
				var cols []string
				for _, col := range tbl.Columns {
					cols = append(cols, col.Name)
				}
				require.Equal(t, want.cols, cols, name)
				require.Len(t, tbl.UniqueConstraints, 1, name)
				require.Equal(t, want.key, tbl.UniqueConstraints[0].Columns, name)
			}
		})
	}
}

// TestIndexes_ExpressionArity_MySQL verifies that MySQL 8 functional
// index keys (COLUMN_NAME NULL in INFORMATION_SCHEMA.STATISTICS) are
// preserved as empty-string sentinels, keeping composite arity/position.
func TestIndexes_ExpressionArity_MySQL(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			if handle == sakila.Maria {
				t.Skip("MariaDB has no functional (expression) indexes")
			}
			th := testh.New(t)
			// TestIndexes_ExpressionArity_MySQL: expression indexes require MySQL 8.0.13+.
			if !th.DBSemverAtLeast(handle, "v8.0.13") {
				t.Skip("expression indexes require MySQL >= 8.0.13")
			}
			src := th.Source(handle)
			db := th.OpenDB(src)

			tbl := stringz.UniqTableName("idx_arity")
			_, err := db.ExecContext(th.Context,
				"CREATE TABLE "+tbl+" (a INT, b VARCHAR(64), c INT)")
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

			_, err = db.ExecContext(th.Context,
				"CREATE INDEX ix_mixed ON "+tbl+" (a, (LOWER(b)), c)")
			require.NoError(t, err)
			_, err = db.ExecContext(th.Context,
				"CREATE INDEX ix_allexpr ON "+tbl+" ((LOWER(b)))")
			require.NoError(t, err)

			md, err := th.Open(src).TableMetadata(th.Context, tbl, driver.WithRowCounts)
			require.NoError(t, err)

			var mixed *metadata.Index
			for _, idx := range md.Indexes {
				require.NotEqual(t, "ix_allexpr", idx.Name,
					"an all-expression index must be omitted")
				if idx.Name == "ix_mixed" {
					mixed = idx
				}
			}
			require.NotNil(t, mixed, "ix_mixed should be reported")
			require.Equal(t, []string{"a", "", "c"}, mixed.Columns,
				"the (LOWER(b)) key position must be the empty-string sentinel")
		})
	}
}

// TestForeignKey_CompositeOrdering_MySQL verifies that a composite FK
// preserves the declared column pairing across (Columns, RefColumns).
// The parent PK uses (b, a) descending while the child FK uses
// (x, y) ascending so any loader bug that sorts either side
// independently — or pairs by name rather than by position — is
// caught (an alphabetic-on-both-sides fixture would let such a bug
// slip past). INFORMATION_SCHEMA column casing has historically
// differed between MySQL versions (5.6/5.7 vs 8.0), a real regression
// vector for this loader; the test runs against whichever MySQL version
// the CI matrix targets (gh #958).
func TestForeignKey_CompositeOrdering_MySQL(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			db := th.OpenDB(src)

			parent := stringz.UniqTableName("fk_comp_parent")
			child := stringz.UniqTableName("fk_comp_child")
			_, err := db.ExecContext(th.Context,
				"CREATE TABLE "+parent+" (a INT, b INT, PRIMARY KEY (b, a)) ENGINE=InnoDB")
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(parent)) })
			_, err = db.ExecContext(th.Context,
				"CREATE TABLE "+child+" (x INT, y INT, FOREIGN KEY (x, y) REFERENCES "+parent+
					" (b, a)) ENGINE=InnoDB")
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(child)) })

			md, err := th.Open(src).TableMetadata(th.Context, child, driver.WithRowCounts)
			require.NoError(t, err)
			require.NotNil(t, md.FK)
			require.Len(t, md.FK.Outgoing, 1)
			fk := md.FK.Outgoing[0]
			require.Equal(t, parent, fk.RefTable)
			require.Equal(t, []string{"x", "y"}, fk.Columns)
			require.Equal(t, []string{"b", "a"}, fk.RefColumns)
		})
	}
}

// TestMySQL_CheckConstraints verifies that named CHECK constraints are
// returned by the per-table and source-wide metadata paths on MySQL 8.
func TestMySQL_CheckConstraints(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			// TestMySQL_CheckConstraints: CHECK constraints require MySQL 8.0.16+.
			if !th.DBSemverAtLeast(handle, "v8.0.16") {
				t.Skip("CHECK constraints require MySQL >= 8.0.16")
			}
			src := th.Source(handle)
			db := th.OpenDB(src)

			tbl := stringz.UniqTableName("chk_constr")
			_, err := db.ExecContext(th.Context, `CREATE TABLE `+tbl+` (
  id    INT PRIMARY KEY,
  score INT NOT NULL,
  CONSTRAINT chk_score_positive CHECK (score > 0)
) ENGINE=InnoDB`)
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

			// Per-table path.
			md, err := th.Open(src).TableMetadata(th.Context, tbl, driver.WithRowCounts)
			require.NoError(t, err)
			require.NotEmpty(t, md.CheckConstraints, "expected at least one CHECK constraint")

			var found *metadata.CheckConstraint
			for _, cc := range md.CheckConstraints {
				if cc.Name == "chk_score_positive" {
					found = cc
					break
				}
			}
			require.NotNil(t, found, "chk_score_positive should be present")
			require.Equal(t, tbl, found.Table)
			require.NotEmpty(t, found.Clause)

			// Source-wide path.
			srcMd, err := th.Open(src).SourceMetadata(th.Context, false, driver.WithRowCounts)
			require.NoError(t, err)
			var srcTbl *metadata.Table
			for _, t2 := range srcMd.Tables {
				if t2.Name == tbl {
					srcTbl = t2
					break
				}
			}
			require.NotNil(t, srcTbl)
			var found2 *metadata.CheckConstraint
			for _, cc := range srcTbl.CheckConstraints {
				if cc.Name == "chk_score_positive" {
					found2 = cc
					break
				}
			}
			require.NotNil(t, found2, "chk_score_positive should appear in source-wide metadata")
		})
	}
}

// TestMySQL_Triggers verifies that trigger metadata (Timing, Events,
// Definition) is populated, and that Enabled is nil (MySQL has no
// per-trigger enabled/disabled state).
func TestMySQL_Triggers(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			db := th.OpenDB(src)

			tbl := stringz.UniqTableName("trig_tbl")
			_, err := db.ExecContext(th.Context, `CREATE TABLE `+tbl+` (
  id   INT AUTO_INCREMENT PRIMARY KEY,
  val  INT NOT NULL DEFAULT 0
) ENGINE=InnoDB`)
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

			_, err = db.ExecContext(th.Context,
				`CREATE TRIGGER trg_`+tbl+` BEFORE INSERT ON `+tbl+` FOR EACH ROW SET NEW.val = ABS(NEW.val)`)
			require.NoError(t, err)

			// Per-table path.
			md, err := th.Open(src).TableMetadata(th.Context, tbl, driver.WithRowCounts)
			require.NoError(t, err)
			require.NotEmpty(t, md.Triggers, "expected at least one trigger")

			trig := md.Triggers[0]
			require.Equal(t, "BEFORE", trig.Timing)
			require.Equal(t, []string{"INSERT"}, trig.Events)
			require.NotEmpty(t, trig.Definition)
			require.Nil(t, trig.Enabled, "MySQL has no per-trigger enabled state; Enabled must be nil")

			// Source-wide path.
			srcMd, err := th.Open(src).SourceMetadata(th.Context, false, driver.WithRowCounts)
			require.NoError(t, err)
			var srcTbl *metadata.Table
			for _, t2 := range srcMd.Tables {
				if t2.Name == tbl {
					srcTbl = t2
					break
				}
			}
			require.NotNil(t, srcTbl)
			require.NotEmpty(t, srcTbl.Triggers)
			require.Nil(t, srcTbl.Triggers[0].Enabled)
		})
	}
}

// TestMySQL_ViewDefinition verifies that view definition SQL is populated
// for view-typed tables, via both the per-table and source-wide paths.
func TestMySQL_ViewDefinition(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			db := th.OpenDB(src)

			tbl := stringz.UniqTableName("vdef_base")
			view := stringz.UniqTableName("vdef_view")

			_, err := db.ExecContext(th.Context,
				`CREATE TABLE `+tbl+` (id INT PRIMARY KEY, label VARCHAR(50)) ENGINE=InnoDB`)
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

			_, err = db.ExecContext(th.Context,
				`CREATE VIEW `+view+` AS SELECT id, label FROM `+tbl+` WHERE id > 0`)
			require.NoError(t, err)
			// Use DROP VIEW (not th.DropTable, which issues DROP TABLE and does
			// NOT drop a MySQL view). Registered after the base-table cleanup so
			// LIFO ordering drops the view first, leaving no dangling view that
			// would break a concurrent SourceMetadata's getTableRowCounts.
			t.Cleanup(func() {
				_, _ = db.ExecContext(th.Context, "DROP VIEW IF EXISTS "+view)
			})

			// Per-table path.
			md, err := th.Open(src).TableMetadata(th.Context, view, driver.WithRowCounts)
			require.NoError(t, err)
			require.NotEmpty(t, md.ViewDefinition, "ViewDefinition must be set for a view")

			// Source-wide path.
			srcMd, err := th.Open(src).SourceMetadata(th.Context, false, driver.WithRowCounts)
			require.NoError(t, err)
			var srcView *metadata.Table
			for _, t2 := range srcMd.Tables {
				if t2.Name == view {
					srcView = t2
					break
				}
			}
			require.NotNil(t, srcView)
			require.NotEmpty(t, srcView.ViewDefinition, "ViewDefinition must be set in source-wide metadata")
		})
	}
}

// TestForeignKey_OnDeleteOnUpdate_MySQL pins that the loader populates
// OnDelete / OnUpdate from INFORMATION_SCHEMA.REFERENTIAL_CONSTRAINTS
// with the explicit non-default actions ("CASCADE" / "SET NULL").
// MySQL only enforces FKs under InnoDB (the DDL pins ENGINE=InnoDB
// explicitly), and the REFERENTIAL_CONSTRAINTS view's column casing has
// shifted between MySQL versions (5.6/5.7 vs 8.0), so a per-version
// regression in the loader's column-name unmarshaling would surface
// here, against whichever version the CI matrix runs (gh #958).
func TestForeignKey_OnDeleteOnUpdate_MySQL(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			db := th.OpenDB(src)

			parent := stringz.UniqTableName("fk_act_parent")
			child := stringz.UniqTableName("fk_act_child")
			_, err := db.ExecContext(th.Context,
				"CREATE TABLE "+parent+" (id INT PRIMARY KEY) ENGINE=InnoDB")
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(parent)) })
			_, err = db.ExecContext(th.Context,
				"CREATE TABLE "+child+" (parent_id INT, FOREIGN KEY (parent_id) REFERENCES "+parent+
					" (id) ON DELETE CASCADE ON UPDATE SET NULL) ENGINE=InnoDB")
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(child)) })

			md, err := th.Open(src).TableMetadata(th.Context, child, driver.WithRowCounts)
			require.NoError(t, err)
			require.Len(t, md.FK.Outgoing, 1)
			fk := md.FK.Outgoing[0]
			require.Equal(t, "CASCADE", fk.OnDelete)
			require.Equal(t, "SET NULL", fk.OnUpdate)
		})
	}
}

// TestForeignKey_UnnamedPerTable_MySQL is a regression test for gh #1422.
// MariaDB 12 auto-names an unnamed foreign key "1", "2", ... per table, so
// two tables that each declare an unnamed FK share the constraint name "1".
// The FK loaders must therefore join REFERENTIAL_CONSTRAINTS to
// KEY_COLUMN_USAGE on the table name as well as the constraint name;
// otherwise each table's FK picks up the other's rows, which shows up as
// duplicated columns and the wrong ON DELETE / ON UPDATE rule. MySQL names
// unnamed FKs <table>_ibfk_N, so the test passes there with or without the
// fix, but it must keep passing.
func TestForeignKey_UnnamedPerTable_MySQL(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			db := th.OpenDB(src)

			parent := stringz.UniqTableName("fk_unnamed_parent")
			child1 := stringz.UniqTableName("fk_unnamed_child1")
			child2 := stringz.UniqTableName("fk_unnamed_child2")

			_, err := db.ExecContext(th.Context,
				"CREATE TABLE "+parent+" (id INT PRIMARY KEY) ENGINE=InnoDB")
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(parent)) })

			_, err = db.ExecContext(th.Context,
				"CREATE TABLE "+child1+" (c1 INT, FOREIGN KEY (c1) REFERENCES "+parent+
					" (id) ON DELETE CASCADE ON UPDATE CASCADE) ENGINE=InnoDB")
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(child1)) })

			_, err = db.ExecContext(th.Context,
				"CREATE TABLE "+child2+" (c2 INT, FOREIGN KEY (c2) REFERENCES "+parent+
					" (id) ON DELETE SET NULL ON UPDATE RESTRICT) ENGINE=InnoDB")
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(child2)) })

			grip := th.Open(src)

			wantOutgoing := map[string]struct {
				col, onDelete, onUpdate string
			}{
				child1: {col: "c1", onDelete: "CASCADE", onUpdate: "CASCADE"},
				child2: {col: "c2", onDelete: "SET NULL", onUpdate: "RESTRICT"},
			}

			for tbl, want := range wantOutgoing {
				md, err := grip.TableMetadata(th.Context, tbl, driver.WithRowCounts)
				require.NoError(t, err)
				require.NotNil(t, md.FK)
				require.Len(t, md.FK.Outgoing, 1, tbl)
				fk := md.FK.Outgoing[0]
				require.Equal(t, tbl, fk.Table)
				require.Equal(t, parent, fk.RefTable)
				require.Equal(t, []string{want.col}, fk.Columns, tbl)
				require.Equal(t, []string{"id"}, fk.RefColumns, tbl)
				require.Equal(t, want.onDelete, fk.OnDelete, tbl)
				require.Equal(t, want.onUpdate, fk.OnUpdate, tbl)
			}

			// The incoming path (getMySQLIncomingFKs) has the same join.
			md, err := grip.TableMetadata(th.Context, parent, driver.WithRowCounts)
			require.NoError(t, err)
			require.NotNil(t, md.FK)
			require.Len(t, md.FK.Incoming, 2)
			for _, fk := range md.FK.Incoming {
				want, ok := wantOutgoing[fk.Table]
				require.True(t, ok, "unexpected incoming FK from %s", fk.Table)
				require.Equal(t, []string{want.col}, fk.Columns, fk.Table)
				require.Equal(t, []string{"id"}, fk.RefColumns, fk.Table)
				require.Equal(t, want.onDelete, fk.OnDelete, fk.Table)
				require.Equal(t, want.onUpdate, fk.OnUpdate, fk.Table)
			}
		})
	}
}

// TestForeignKey_SameNameAsUniqueKey_MySQL verifies the FK and unique
// constraint loaders when a table's UNIQUE key and FK have the same name, as
// in UNIQUE KEY fk_a (a), CONSTRAINT fk_a FOREIGN KEY (a) ..., a common way
// to declare a one-to-one relationship. KEY_COLUMN_USAGE then has a row for
// each constraint, and only the FK's references a table. A loader that joins
// on the name alone gets both rows: the FK loader failed scanning the UNIQUE
// key's NULL referenced table, which failed inspect of the whole source, and
// the unique constraint loader repeated the key's column.
func TestForeignKey_SameNameAsUniqueKey_MySQL(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			db := th.OpenDB(src)

			parent := stringz.UniqTableName("fk_uk_parent")
			child := stringz.UniqTableName("fk_uk_child")
			name := stringz.UniqTableName("fk_uk")

			_, err := db.ExecContext(th.Context,
				"CREATE TABLE "+parent+" (id INT PRIMARY KEY) ENGINE=InnoDB")
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(parent)) })

			_, err = db.ExecContext(th.Context, "CREATE TABLE "+child+
				" (id INT PRIMARY KEY, a INT, UNIQUE KEY "+name+" (a), CONSTRAINT "+name+
				" FOREIGN KEY (a) REFERENCES "+parent+" (id)) ENGINE=InnoDB")
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(child)) })

			check := func(path string, tblMeta *metadata.Table) {
				require.NotNil(t, tblMeta, path)
				require.NotNil(t, tblMeta.FK, path)
				require.Len(t, tblMeta.FK.Outgoing, 1, path)
				fk := tblMeta.FK.Outgoing[0]
				require.Equal(t, name, fk.Name, path)
				require.Equal(t, parent, fk.RefTable, path)
				require.Equal(t, []string{"a"}, fk.Columns, path)
				require.Equal(t, []string{"id"}, fk.RefColumns, path)

				require.Len(t, tblMeta.UniqueConstraints, 1, path)
				uc := tblMeta.UniqueConstraints[0]
				require.Equal(t, name, uc.Name, path)
				require.Equal(t, []string{"a"}, uc.Columns, path)
			}

			grip := th.Open(src)
			md, err := grip.TableMetadata(th.Context, child, driver.WithRowCounts)
			require.NoError(t, err)
			check("TableMetadata", md)

			srcMd, err := grip.SourceMetadata(th.Context, false, driver.WithRowCounts)
			require.NoError(t, err)
			check("SourceMetadata", srcMd.Table(child))

			md, err = grip.TableMetadata(th.Context, parent, driver.WithRowCounts)
			require.NoError(t, err)
			require.NotNil(t, md.FK)
			require.Len(t, md.FK.Incoming, 1)
			require.Equal(t, child, md.FK.Incoming[0].Table)
		})
	}
}

// TestCheckConstraints_ColumnAndTableSameName_MariaDB verifies the CHECK
// constraint loader when a column constraint and a table constraint on one
// table have the same name, which some MariaDB releases (11.8.8 among them)
// allow. CHECK_CONSTRAINTS then has two rows of that name, and a loader that
// joins them to TABLE_CONSTRAINTS on the name gets each twice. A server that
// rejects the table can't have the problem, so the test skips there.
//
// When this test was written, every image CI tests rejected it with error
// 1826 (MariaDB 10.11.20, 11.8.10 and 12.3.4). The images are floating major
// tags, and sakiladb/mariadb publishes no older patch releases, so the test
// can be expected to skip in CI. It runs only against a release that allows
// the table, such as 11.8.8, which is where the fix was verified.
func TestCheckConstraints_ColumnAndTableSameName_MariaDB(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Maria)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("chk_col_tbl")
	_, err := db.ExecContext(th.Context, "CREATE TABLE "+tbl+
		" (a INT CHECK (a > 2), CONSTRAINT a CHECK (a < 5)) ENGINE=InnoDB")
	// ER_DUP_CONSTRAINT_NAME: "Duplicate CHECK constraint name 'a'".
	const errNumDupConstraintName = 1826
	if myErr := (*gomysql.MySQLError)(nil); errors.As(err, &myErr) && myErr.Number == errNumDupConstraintName {
		t.Skipf("server rejects a column and a table CHECK of one name: %v", err)
	}
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

	check := func(path string, tblMeta *metadata.Table) {
		require.NotNil(t, tblMeta, path)
		require.Len(t, tblMeta.CheckConstraints, 2, path)
		var clauses []string
		for _, cc := range tblMeta.CheckConstraints {
			require.Equal(t, "a", cc.Name, path)
			require.Equal(t, tbl, cc.Table, path)
			clauses = append(clauses, cc.Clause)
		}
		require.ElementsMatch(t, []string{"`a` > 2", "`a` < 5"}, clauses, path)
	}

	grip := th.Open(src)
	md, err := grip.TableMetadata(th.Context, tbl, driver.WithRowCounts)
	require.NoError(t, err)
	check("TableMetadata", md)

	srcMd, err := grip.SourceMetadata(th.Context, false, driver.WithRowCounts)
	require.NoError(t, err)
	check("SourceMetadata", srcMd.Table(tbl))
}

// TestCheckConstraints_SameNamePerTable_MySQL verifies that each table gets
// only its own CHECK constraints when another table has a constraint of the
// same name. MariaDB scopes a CHECK constraint's name to its table, so two
// tables can each have a constraint chk_n (and a JSON column's implicit
// json_valid constraint is named after the column). A loader that joins on
// the constraint name alone gives each table the other's constraints too.
// MySQL requires the names to be unique within the schema, so there the
// tables use distinct names, and the test checks the same result.
func TestCheckConstraints_SameNamePerTable_MySQL(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			if !th.DBSemverAtLeast(handle, "v8.0.16") {
				t.Skip("CHECK constraints require MySQL >= 8.0.16")
			}
			src := th.Source(handle)
			db := th.OpenDB(src)

			tbl1 := stringz.UniqTableName("chk_same1")
			tbl2 := stringz.UniqTableName("chk_same2")
			name1, name2 := "chk_n", "chk_n"
			if handle == sakila.My {
				name1, name2 = tbl1+"_chk", tbl2+"_chk"
			}
			for _, tc := range []struct{ tbl, name, clause string }{
				{tbl: tbl1, name: name1, clause: "n > 1"},
				{tbl: tbl2, name: name2, clause: "n > 2"},
			} {
				_, err := db.ExecContext(th.Context, "CREATE TABLE "+tc.tbl+
					" (n INT, CONSTRAINT "+tc.name+" CHECK ("+tc.clause+")) ENGINE=InnoDB")
				require.NoError(t, err)
				t.Cleanup(func() { th.DropTable(src, tablefq.New(tc.tbl)) })
			}

			want := map[string]struct{ name, clause string }{
				tbl1: {name: name1, clause: "> 1"},
				tbl2: {name: name2, clause: "> 2"},
			}
			check := func(path string, tblMeta *metadata.Table) {
				require.NotNil(t, tblMeta, path)
				w := want[tblMeta.Name]
				require.Len(t, tblMeta.CheckConstraints, 1, "%s: %s", path, tblMeta.Name)
				cc := tblMeta.CheckConstraints[0]
				require.Equal(t, w.name, cc.Name, path)
				require.Equal(t, tblMeta.Name, cc.Table, path)
				require.Contains(t, cc.Clause, w.clause, path)
			}

			grip := th.Open(src)
			srcMd, err := grip.SourceMetadata(th.Context, false, driver.WithRowCounts)
			require.NoError(t, err)
			for tbl := range want {
				md, err := grip.TableMetadata(th.Context, tbl, driver.WithRowCounts)
				require.NoError(t, err)
				check("TableMetadata", md)
				check("SourceMetadata", srcMd.Table(tbl))
			}
		})
	}
}

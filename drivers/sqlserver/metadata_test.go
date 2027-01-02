package sqlserver_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlserver"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestInspect_CheckConstraints_SQLServer verifies that CHECK constraints
// are reported in table metadata with the engine-formatted clause text.
func TestInspect_CheckConstraints_SQLServer(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.MS)
	db := th.OpenDB(src)

	tblName := stringz.UniqTableName("chk_test")
	// SQL Server constraint names are database-scoped (not table-scoped),
	// so we use a unique name to avoid conflicts across parallel test runs.
	checkName := stringz.UniqTableName("chk_age")
	_, err := db.ExecContext(th.Context, `CREATE TABLE `+tblName+` (
		id  INT NOT NULL PRIMARY KEY,
		age INT NOT NULL,
		CONSTRAINT `+checkName+` CHECK (age >= 0)
	)`)
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tblName)) })

	md, err := th.Open(src).TableMetadata(th.Context, tblName, driver.WithRowCounts)
	require.NoError(t, err)
	require.Len(t, md.CheckConstraints, 1,
		"expected exactly one check constraint")
	cc := md.CheckConstraints[0]
	require.Equal(t, checkName, cc.Name)
	require.NotEmpty(t, cc.Clause, "check constraint clause must be non-empty")
}

// TestInspect_Triggers_SQLServer verifies that DML triggers attached to a
// table are reported with correct timing, events, and enabled state.
func TestInspect_Triggers_SQLServer(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.MS)
	db := th.OpenDB(src)

	tblName := stringz.UniqTableName("trig_test")
	trigName := tblName + "_trig"
	_, err := db.ExecContext(th.Context, `CREATE TABLE `+tblName+` (
		id  INT NOT NULL PRIMARY KEY,
		val INT NOT NULL
	)`)
	require.NoError(t, err)
	// Trigger is dropped automatically when its parent table is dropped;
	// no separate trigger cleanup is needed.
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tblName)) })

	_, err = db.ExecContext(th.Context, `CREATE TRIGGER `+trigName+`
ON `+tblName+` AFTER INSERT
AS BEGIN
    SELECT 1
END`)
	require.NoError(t, err)

	md, err := th.Open(src).TableMetadata(th.Context, tblName, driver.WithRowCounts)
	require.NoError(t, err)
	require.Len(t, md.Triggers, 1)
	tr := md.Triggers[0]
	require.Equal(t, trigName, tr.Name)
	require.Equal(t, "AFTER", tr.Timing)
	require.Contains(t, tr.Events, "INSERT")
	require.NotNil(t, tr.Enabled, "SQL Server triggers have an enabled/disabled state")
	require.True(t, *tr.Enabled, "newly-created trigger must be enabled")
	require.NotEmpty(t, tr.Definition)
}

// TestInspect_HiddenDefinitions_SQLServer checks that inspect succeeds, and
// still reports the check constraint or trigger, when SQL Server returns NULL
// for its definition. That happens for a trigger created WITH ENCRYPTION, and
// for a user without permission to view definitions. See gh2286.
func TestInspect_HiddenDefinitions_SQLServer(t *testing.T) {
	tu.SkipShort(t, true)

	th, src, _, _, db := testh.NewWith(t, sakila.MS)
	tblName := stringz.UniqTableName("gh2286_def")
	plain, encrypted, user := tblName+"_a_plain", tblName+"_b_enc", tblName+"_user"

	t.Cleanup(func() {
		for _, stmt := range []string{"DROP TABLE IF EXISTS " + tblName, "DROP USER IF EXISTS " + user} {
			_, err := db.ExecContext(th.Context, stmt)
			assert.NoError(t, err)
		}
	})
	for _, stmt := range []string{
		"CREATE TABLE " + tblName + " (a INT PRIMARY KEY DEFAULT (7), b AS (a + 1), CONSTRAINT " +
			tblName + "_ck CHECK (a > 0))",
		"CREATE TRIGGER " + plain + " ON " + tblName + " AFTER INSERT AS SELECT 1",
		"CREATE TRIGGER " + encrypted + " ON " + tblName + " WITH ENCRYPTION AFTER UPDATE AS SELECT 1",
		"CREATE USER " + user + " WITHOUT LOGIN",
		"GRANT SELECT ON " + tblName + " TO " + user,
	} {
		_, err := db.ExecContext(th.Context, stmt)
		require.NoError(t, err)
	}

	requireNames := func(t *testing.T, md *metadata.Table) {
		t.Helper()
		require.Len(t, md.CheckConstraints, 1)
		require.Equal(t, tblName+"_ck", md.CheckConstraints[0].Name)
		require.Len(t, md.Triggers, 2)
		require.Equal(t, plain, md.Triggers[0].Name)
		require.Equal(t, []string{"INSERT"}, md.Triggers[0].Events)
		require.Equal(t, encrypted, md.Triggers[1].Name)
		require.Equal(t, []string{"UPDATE"}, md.Triggers[1].Events)
		require.Empty(t, md.Triggers[1].Definition)
	}

	t.Run("table", func(t *testing.T) {
		md, err := th.Open(src).TableMetadata(th.Context, tblName, driver.WithRowCounts)
		require.NoError(t, err)
		requireNames(t, md)
		require.NotEmpty(t, md.CheckConstraints[0].Clause)
		require.NotEmpty(t, md.Triggers[0].Definition)
	})

	t.Run("source", func(t *testing.T) {
		srcMeta, err := th.Open(src).SourceMetadata(th.Context, false, driver.WithRowCounts)
		require.NoError(t, err)
		md := srcMeta.Table(tblName)
		require.NotNil(t, md)
		requireNames(t, md)
		require.NotEmpty(t, md.CheckConstraints[0].Clause)
		require.NotEmpty(t, md.Triggers[0].Definition)
	})

	userDB := openAs(t, src, "USER", user)
	requireHidden := func(t *testing.T, md *metadata.Table) {
		t.Helper()
		requireNames(t, md)
		require.Empty(t, md.CheckConstraints[0].Clause)
		require.Empty(t, md.Triggers[0].Definition)
	}

	t.Run("select_only_user_table", func(t *testing.T) {
		var catalog string
		require.NoError(t, userDB.QueryRowContext(th.Context, "SELECT DB_NAME()").Scan(&catalog))
		md, err := sqlserver.GetTableMetadata(
			th.Context, userDB, catalog, "dbo", tblName, "BASE TABLE", true, driver.WithRowCounts,
		)
		require.NoError(t, err)
		requireHidden(t, md)
	})

	t.Run("select_only_user_source", func(t *testing.T) {
		srcMeta, err := sqlserver.GetSourceMetadata(th.Context, src, userDB, false, driver.WithRowCounts)
		require.NoError(t, err)
		md := srcMeta.Table(tblName)
		require.NotNil(t, md)
		requireHidden(t, md)
	})
}

// openAs opens a DB whose connections impersonate the named principal, whose
// type is "LOGIN" or "USER". It doesn't reuse connections, because SQL Server
// can't reset a session that is impersonating.
func openAs(t *testing.T, src *source.Source, principalType, name string) *sql.DB {
	t.Helper()
	connector, err := mssql.NewConnector(src.Location.Reveal())
	require.NoError(t, err)
	connector.SessionInitSQL = "EXECUTE AS " + principalType + " = '" + name + "'"
	db := sql.OpenDB(connector)
	db.SetMaxIdleConns(-1)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })

	var got string
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT USER_NAME()").Scan(&got))
	require.Equal(t, name, got)
	return db
}

// TestInspect_UnreadableView_SQLServer checks that inspect succeeds, and
// reports an unknown row count, for a view that the user can see but isn't
// allowed to count the rows of. See gh2286.
func TestInspect_UnreadableView_SQLServer(t *testing.T) {
	tu.SkipShort(t, true)

	th, src, _, _, db := testh.NewWith(t, sakila.MS)
	tblName := stringz.UniqTableName("gh2286_vw")
	user := tblName + "_user"
	// The unique suffix must come last, so that a test of another package that
	// counts the views leaves these out.
	partial, denied := stringz.UniqTableName("gh2286_partial"), stringz.UniqTableName("gh2286_denied")
	otherDB, dmv := stringz.UniqTableName("gh2286_otherdb"), stringz.UniqTableName("gh2286_dmv")
	views := []string{partial, denied, otherDB, dmv}

	t.Cleanup(func() {
		for _, stmt := range []string{
			"DROP VIEW IF EXISTS " + strings.Join(views, ", "),
			"DROP TABLE IF EXISTS " + tblName,
			"DROP USER IF EXISTS " + user,
			"IF SUSER_ID('" + user + "') IS NOT NULL DROP LOGIN " + user,
		} {
			_, err := db.ExecContext(th.Context, stmt)
			assert.NoError(t, err)
		}
	})
	for _, stmt := range []string{
		"CREATE TABLE " + tblName + " (a INT, b INT)",
		"CREATE VIEW " + partial + " AS SELECT a, b FROM " + tblName,
		"CREATE VIEW " + denied + " AS SELECT a, b FROM " + tblName,
		"CREATE VIEW " + otherDB + " AS SELECT name FROM model.sys.objects",
		"CREATE VIEW " + dmv + " AS SELECT session_id FROM sys.dm_exec_connections",
		"CREATE LOGIN " + user + " WITH PASSWORD = '" + stringz.UniqSuffix("Aa1_") + "', CHECK_POLICY = OFF",
		"CREATE USER " + user + " FOR LOGIN " + user,
		"GRANT SELECT ON " + partial + " (a) TO " + user,     // Error 230.
		"GRANT VIEW DEFINITION ON " + denied + " TO " + user, // Error 229.
		"GRANT SELECT ON " + otherDB + " TO " + user,         // Error 916.
		"GRANT SELECT ON " + dmv + " TO " + user,             // Error 297.
	} {
		_, err := db.ExecContext(th.Context, stmt)
		require.NoError(t, err)
	}

	// Impersonate the login, not the user: SQL Server confines an impersonated
	// user to the database, so reading outside it fails with a different error.
	userDB := openAs(t, src, "LOGIN", user)
	srcMeta, err := sqlserver.GetSourceMetadata(th.Context, src, userDB, false, driver.WithRowCounts)
	require.NoError(t, err)
	for _, name := range views {
		fromSrc := srcMeta.Table(name)
		require.NotNil(t, fromSrc, name)
		fromTbl, err := sqlserver.GetTableMetadata(
			th.Context, userDB, srcMeta.Catalog, "dbo", name, "VIEW", true, driver.WithRowCounts,
		)
		require.NoError(t, err, name)
		for _, md := range []*metadata.Table{fromSrc, fromTbl} {
			require.Equal(t, int64(-1), md.RowCount, name)
			require.NotEmpty(t, md.Columns, name)
		}
	}
}

// TestInspect_ViewCountError_SQLServer checks that inspect succeeds, and
// reports an unknown row count, for a view whose COUNT_BIG(*) fails with an
// error such as divide-by-zero. The view must stay visible alongside the
// rest of the source. See gh2302.
func TestInspect_ViewCountError_SQLServer(t *testing.T) {
	tu.SkipShort(t, true)

	th, src, _, _, db := testh.NewWith(t, sakila.MS)
	tblName := stringz.UniqTableName("gh2302_tbl")
	viewName := stringz.UniqTableName("gh2302_view")

	t.Cleanup(func() {
		for _, stmt := range []string{
			"DROP VIEW IF EXISTS " + viewName,
			"DROP TABLE IF EXISTS " + tblName,
		} {
			_, err := db.ExecContext(th.Context, stmt)
			assert.NoError(t, err)
		}
	})
	for _, stmt := range []string{
		"CREATE TABLE " + tblName + " (qty INT, amount INT)",
		"INSERT INTO " + tblName + " (qty, amount) VALUES (0, 10)",
		"CREATE VIEW " + viewName + " AS SELECT DISTINCT amount / qty AS price FROM " + tblName,
	} {
		_, err := db.ExecContext(th.Context, stmt)
		require.NoError(t, err)
	}

	grip := th.Open(src)
	srcMeta, err := grip.SourceMetadata(th.Context, false, driver.WithRowCounts)
	require.NoError(t, err)
	fromSrc := srcMeta.Table(viewName)
	require.NotNil(t, fromSrc, "view must appear in source metadata")
	require.Equal(t, int64(-1), fromSrc.RowCount, "unknown row count for an uncountable view")

	fromTbl, err := grip.TableMetadata(th.Context, viewName, driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, int64(-1), fromTbl.RowCount, "unknown row count for an uncountable view")
}

// TestInspect_PartitionedIndexColumns_SQLServer checks that an index on a
// partitioned table reports only its own key columns. SQL Server adds the
// partitioning column to an index that is partitioned the same way as its
// table, if it isn't already in the key. See gh2286.
func TestInspect_PartitionedIndexColumns_SQLServer(t *testing.T) {
	tu.SkipShort(t, true)

	th, src, _, _, db := testh.NewWith(t, sakila.MS)
	tblName := stringz.UniqTableName("gh2286_part")
	pf, ps := tblName+"_pf", tblName+"_ps"

	t.Cleanup(func() {
		for _, stmt := range []string{
			"DROP TABLE IF EXISTS " + tblName,
			"IF EXISTS (SELECT 1 FROM sys.partition_schemes WHERE name = '" + ps + "') DROP PARTITION SCHEME " + ps,
			"IF EXISTS (SELECT 1 FROM sys.partition_functions WHERE name = '" + pf + "') DROP PARTITION FUNCTION " + pf,
		} {
			_, err := db.ExecContext(th.Context, stmt)
			assert.NoError(t, err)
		}
	})
	on := " ON " + ps + " (a)"
	for _, stmt := range []string{
		"CREATE PARTITION FUNCTION " + pf + " (INT) AS RANGE LEFT FOR VALUES (10)",
		"CREATE PARTITION SCHEME " + ps + " AS PARTITION " + pf + " ALL TO ([PRIMARY])",
		"CREATE TABLE " + tblName + " (a INT NOT NULL, b INT NOT NULL, c INT, x XML, CONSTRAINT " +
			tblName + "_pk PRIMARY KEY CLUSTERED (b, a)" + on + ")" + on,
		"CREATE INDEX ix_c ON " + tblName + " (c) INCLUDE (b)" + on,
		"CREATE INDEX ix_ca ON " + tblName + " (c, a)" + on,
		"CREATE PRIMARY XML INDEX ix_x ON " + tblName + " (x)",
	} {
		_, err := db.ExecContext(th.Context, stmt)
		require.NoError(t, err)
	}

	md, err := th.Open(src).TableMetadata(th.Context, tblName, driver.WithRowCounts)
	require.NoError(t, err)
	got := map[string][]string{}
	for _, idx := range md.Indexes {
		got[idx.Name] = idx.Columns
	}
	require.Equal(t, map[string][]string{
		tblName + "_pk": {"b", "a"},
		"ix_c":          {"c"},
		"ix_ca":         {"c", "a"},
		"ix_x":          {"x"},
	}, got)
}

// TestInspect_ColumnstoreAndViewIndexes_SQLServer checks both inspect paths.
// The clustered columnstore includes the partitioning column. The nonclustered
// one omits it and lists its columns in reverse table order. See gh2290.
func TestInspect_ColumnstoreAndViewIndexes_SQLServer(t *testing.T) {
	tu.SkipShort(t, true)

	th, _, _, grip, db := testh.NewWith(t, sakila.MS)
	events := stringz.UniqTableName("gh2290_events")
	orders := stringz.UniqTableName("gh2290_orders")
	view := stringz.UniqTableName("gh2290_view")
	pf, ps := events+"_pf", events+"_ps"

	t.Cleanup(func() {
		for _, stmt := range []string{
			"DROP VIEW IF EXISTS dbo." + view,
			"DROP TABLE IF EXISTS dbo." + events + ", dbo." + orders,
			"IF EXISTS (SELECT 1 FROM sys.partition_schemes WHERE name = '" + ps + "') DROP PARTITION SCHEME " + ps,
			"IF EXISTS (SELECT 1 FROM sys.partition_functions WHERE name = '" + pf + "') DROP PARTITION FUNCTION " + pf,
		} {
			_, err := db.ExecContext(th.Context, stmt)
			assert.NoError(t, err)
		}
	})
	on := " ON " + ps + " (region)"
	for _, stmt := range []string{
		"CREATE PARTITION FUNCTION " + pf + " (INT) AS RANGE LEFT FOR VALUES (10)",
		"CREATE PARTITION SCHEME " + ps + " AS PARTITION " + pf + " ALL TO ([PRIMARY])",
		"CREATE TABLE dbo." + events + " (id INT, region INT, kind INT)" + on,
		"CREATE CLUSTERED COLUMNSTORE INDEX cci_events ON dbo." + events + on,
		"CREATE TABLE dbo." + orders + " (id INT NOT NULL, region INT, total INT)" + on,
		"CREATE NONCLUSTERED COLUMNSTORE INDEX ncci_orders ON dbo." + orders + " (total, id)" + on,
		"CREATE INDEX ix_id ON dbo." + orders + " (id) INCLUDE (total)" + on,
		"CREATE VIEW dbo." + view + " WITH SCHEMABINDING AS SELECT id FROM dbo." + orders,
		"CREATE UNIQUE CLUSTERED INDEX ix_view ON dbo." + view + " (id)",
	} {
		_, err := db.ExecContext(th.Context, stmt)
		require.NoError(t, err)
	}

	srcMeta, err := grip.SourceMetadata(th.Context, false, driver.WithRowCounts)
	require.NoError(t, err)
	for name, want := range map[string][]*metadata.Index{
		events: {
			{Name: "cci_events", Table: events, Type: "CLUSTERED COLUMNSTORE", Columns: []string{"id", "region", "kind"}},
		},
		orders: {
			{Name: "ix_id", Table: orders, Type: "NONCLUSTERED", Columns: []string{"id"}},
			{Name: "ncci_orders", Table: orders, Type: "NONCLUSTERED COLUMNSTORE", Columns: []string{"total", "id"}},
		},
		view: {
			{Name: "ix_view", Table: view, Type: "CLUSTERED", Columns: []string{"id"}, Unique: true},
		},
	} {
		fromTbl, err := grip.TableMetadata(th.Context, name, driver.WithRowCounts)
		require.NoError(t, err)
		fromSrc := srcMeta.Table(name)
		require.NotNil(t, fromSrc, name)
		assert.Equal(t, want, fromTbl.Indexes, "table: %s", name)
		assert.Equal(t, want, fromSrc.Indexes, "source: %s", name)
	}
}

// TestInspect_ViewInsteadOfTrigger_SQLServer verifies that an INSTEAD OF
// trigger on a view is returned by the per-table inspect path
// (Grip.TableMetadata), matching the behavior of source-wide inspect.
func TestInspect_ViewInsteadOfTrigger_SQLServer(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.MS)
	db := th.OpenDB(src)

	baseTbl := stringz.UniqTableName("viot_base")
	viewName := stringz.UniqTableName("viot_view")
	trigName := viewName + "_trig"

	// Register base-table cleanup FIRST (LIFO: view cleaned up first).
	_, err := db.ExecContext(th.Context,
		`CREATE TABLE `+baseTbl+` (id INT NOT NULL PRIMARY KEY)`)
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(baseTbl)) })

	_, err = db.ExecContext(th.Context,
		`CREATE VIEW `+viewName+` AS SELECT id FROM `+baseTbl)
	require.NoError(t, err)
	// Register view cleanup SECOND (LIFO → runs before base-table cleanup).
	t.Cleanup(func() {
		_, _ = db.ExecContext(th.Context, `DROP VIEW `+viewName)
	})

	_, err = db.ExecContext(th.Context, `CREATE TRIGGER `+trigName+
		` ON `+viewName+` INSTEAD OF INSERT AS BEGIN SET NOCOUNT ON; END`)
	require.NoError(t, err)
	// Dropping the view drops its INSTEAD OF triggers automatically.

	md, err := th.Open(src).TableMetadata(th.Context, viewName, driver.WithRowCounts)
	require.NoError(t, err)
	require.NotEmpty(t, md.Triggers,
		"INSTEAD OF trigger must appear in per-table view inspect")
	tr := md.Triggers[0]
	require.Equal(t, trigName, tr.Name)
	require.Equal(t, "INSTEAD OF", tr.Timing)
	require.Contains(t, tr.Events, "INSERT")
}

// TestInspect_ViewDefinition_SQLServer verifies that view-typed tables carry
// a non-empty ViewDefinition loaded from sys.sql_modules (which does not
// truncate at 4000 chars unlike INFORMATION_SCHEMA.VIEWS.VIEW_DEFINITION).
// The view is dropped explicitly via DROP VIEW (not th.DropTable) before its
// base table is dropped.
func TestInspect_ViewDefinition_SQLServer(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.MS)
	db := th.OpenDB(src)

	baseTbl := stringz.UniqTableName("vd_base")
	viewName := stringz.UniqTableName("vd_view")

	_, err := db.ExecContext(th.Context,
		`CREATE TABLE `+baseTbl+` (id INT NOT NULL PRIMARY KEY, val INT NOT NULL)`)
	require.NoError(t, err)
	// Register base-table cleanup FIRST so that LIFO ordering drops
	// the view (registered second) before the base table.
	t.Cleanup(func() { th.DropTable(src, tablefq.New(baseTbl)) })

	_, err = db.ExecContext(th.Context,
		`CREATE VIEW `+viewName+` AS SELECT id, val FROM `+baseTbl)
	require.NoError(t, err)
	// Register view cleanup SECOND (LIFO → runs before the base table).
	t.Cleanup(func() {
		_, _ = db.ExecContext(th.Context, `DROP VIEW `+viewName)
	})

	md, err := th.Open(src).TableMetadata(th.Context, viewName, driver.WithRowCounts)
	require.NoError(t, err)
	require.NotEmpty(t, md.ViewDefinition,
		"view must have a non-empty ViewDefinition")
	require.Contains(t, md.ViewDefinition, baseTbl,
		"ViewDefinition should reference the base table name")
}

// TestForeignKey_CompositeOrdering_SQLServer verifies that a composite
// FK preserves the declared column pairing across (Columns, RefColumns).
// SQL Server's FK loader uses sys.foreign_key_columns ordered by
// constraint_column_id; a regression in that ORDER BY would scramble
// composite pairings. The parent PK uses (b, a) descending while the
// child FK uses (x, y) ascending so any loader bug that sorts either
// side independently — or pairs by name rather than by position — is
// caught.
func TestForeignKey_CompositeOrdering_SQLServer(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.MS)
	db := th.OpenDB(src)

	parent := stringz.UniqTableName("fk_comp_parent")
	child := stringz.UniqTableName("fk_comp_child")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+parent+" (a INT NOT NULL, b INT NOT NULL, PRIMARY KEY (b, a))")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(parent)) })
	_, err = db.ExecContext(th.Context,
		"CREATE TABLE "+child+" (x INT NOT NULL, y INT NOT NULL, "+
			"FOREIGN KEY (x, y) REFERENCES "+parent+" (b, a))")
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
}

// TestForeignKey_OnDeleteOnUpdate_SQLServer pins that the loader
// populates OnDelete / OnUpdate from sys.foreign_keys with the
// REPLACE-normalized form (no underscores). SQL Server reports
// "NO_ACTION", "SET_NULL" etc. via *_referential_action_desc; the
// REPLACE in getMSSQLForeignKeys rewrites them to the space-separated
// form used by the other drivers.
func TestForeignKey_OnDeleteOnUpdate_SQLServer(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.MS)
	db := th.OpenDB(src)

	parent := stringz.UniqTableName("fk_act_parent")
	child := stringz.UniqTableName("fk_act_child")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+parent+" (id INT NOT NULL PRIMARY KEY)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(parent)) })
	_, err = db.ExecContext(th.Context,
		"CREATE TABLE "+child+" (parent_id INT, "+
			"FOREIGN KEY (parent_id) REFERENCES "+parent+
			" (id) ON DELETE CASCADE ON UPDATE SET NULL)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(child)) })

	md, err := th.Open(src).TableMetadata(th.Context, child, driver.WithRowCounts)
	require.NoError(t, err)
	require.Len(t, md.FK.Outgoing, 1)
	fk := md.FK.Outgoing[0]
	require.Equal(t, "CASCADE", fk.OnDelete)
	require.Equal(t, "SET NULL", fk.OnUpdate,
		"loader must normalize SET_NULL → SET NULL to match the other drivers")
}

// TestForeignKey_SameCatalog_SQLServer pins the loader's current
// behavior for ordinary same-DB FKs: RefCatalog is left empty (the
// constraint is implicitly in the current catalog) and RefSchema is
// cleared by the loader's NULLIF when it matches the parent schema.
// SQL Server itself does not support declared cross-database FK
// constraints (only triggers/synonyms can fake them), so issue #616's
// original cross-catalog assertion reframes here as a same-catalog
// shape pin. A future loader change that surfaces cross-DB synonym
// refs should add a sibling test populating RefCatalog explicitly.
func TestForeignKey_SameCatalog_SQLServer(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.MS)
	db := th.OpenDB(src)

	parent := stringz.UniqTableName("fk_cat_parent")
	child := stringz.UniqTableName("fk_cat_child")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+parent+" (id INT NOT NULL PRIMARY KEY)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(parent)) })
	_, err = db.ExecContext(th.Context,
		"CREATE TABLE "+child+" (parent_id INT, "+
			"FOREIGN KEY (parent_id) REFERENCES "+parent+" (id))")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(child)) })

	md, err := th.Open(src).TableMetadata(th.Context, child, driver.WithRowCounts)
	require.NoError(t, err)
	require.Len(t, md.FK.Outgoing, 1)
	fk := md.FK.Outgoing[0]
	require.Empty(t, fk.RefCatalog,
		"same-DB FK must leave RefCatalog empty; populated only by a cross-catalog loader extension")
	require.Empty(t, fk.RefSchema,
		"same-schema FK must have RefSchema cleared by the loader's NULLIF")
}

// TestInspect_KeysAndUniqueConstraints_SQLServer checks the primary key
// columns, foreign keys, unique constraints and indexes of a table whose
// schema, table and column names need quoting. A unique index that isn't a
// constraint must not be reported as one. Another schema has a table of the
// same name, with other constraints.
func TestInspect_KeysAndUniqueConstraints_SQLServer(t *testing.T) {
	tu.SkipShort(t, true)

	th, src, drvr, _, db := testh.NewWith(t, sakila.MS)
	const tblName = `we"ird.t]b`
	schma := "gh1018.s " + stringz.Uniq8()
	require.NoError(t, drvr.CreateSchema(th.Context, db, schma))
	t.Cleanup(func() { assert.NoError(t, drvr.DropSchema(th.Context, db, schma)) })
	other := "gh1018_" + stringz.Uniq8()
	require.NoError(t, drvr.CreateSchema(th.Context, db, other))
	t.Cleanup(func() { assert.NoError(t, drvr.DropSchema(th.Context, db, other)) })

	quote := func(s string) string { return "[" + strings.ReplaceAll(s, "]", "]]") + "]" }
	tbl := quote(schma) + "." + quote(tblName)
	otherTbl := quote(other) + "." + quote(tblName)
	t.Cleanup(func() {
		// DropSchema can't drop a table whose name contains a bracket.
		_, err := db.ExecContext(th.Context, "DROP TABLE IF EXISTS "+tbl+", "+otherTbl)
		assert.NoError(t, err)
	})
	th.ExecSQL(src, "CREATE TABLE "+tbl+` (
  z INT NOT NULL, [b col] INT NOT NULL, c INT NOT NULL, d INT NOT NULL, e INT,
  CONSTRAINT [pk odd] PRIMARY KEY NONCLUSTERED ([b col], z),
  CONSTRAINT [uq one] UNIQUE CLUSTERED (d, c),
  CONSTRAINT uq_two UNIQUE (e DESC, z),
  CONSTRAINT ck_c CHECK (c > 0),
  CONSTRAINT fk_self FOREIGN KEY (c, d) REFERENCES `+tbl+` ([b col], z))`)
	th.ExecSQL(src, "CREATE UNIQUE INDEX ux_plain ON "+tbl+" (c) INCLUDE (e)")
	th.ExecSQL(src, "CREATE TABLE "+otherTbl+
		" (c INT CONSTRAINT pk_other PRIMARY KEY, z INT CONSTRAINT uq_other UNIQUE, CONSTRAINT ck_other CHECK (z > 0),"+
		" CONSTRAINT fk_other FOREIGN KEY (z) REFERENCES "+otherTbl+" (c))")

	override := src.Clone()
	override.Handle += "_gh1018"
	override.Schema = schma
	th.Add(override)
	grip := th.Open(override)

	single, err := grip.TableMetadata(th.Context, tblName, driver.WithRowCounts)
	require.NoError(t, err)
	srcMeta, err := grip.SourceMetadata(th.Context, false, driver.WithRowCounts)
	require.NoError(t, err)
	require.Len(t, srcMeta.Tables, 1)

	for name, got := range map[string]*metadata.Table{"table": single, "source": srcMeta.Tables[0]} {
		t.Run(name, func(t *testing.T) {
			var pk []string
			for _, col := range got.Columns {
				if col.PrimaryKey {
					pk = append(pk, col.Name)
				}
			}
			require.Equal(t, []string{"z", "b col"}, pk)

			require.Equal(t, []*metadata.UniqueConstraint{
				{Name: "uq one", Table: tblName, Columns: []string{"d", "c"}},
				{Name: "uq_two", Table: tblName, Columns: []string{"e", "z"}},
			}, got.UniqueConstraints)

			var idxs []string
			for _, idx := range got.Indexes {
				idxs = append(idxs, idx.Name)
			}
			require.Equal(t, []string{"pk odd", "uq one", "uq_two", "ux_plain"}, idxs)

			require.Len(t, got.CheckConstraints, 1)
			require.Equal(t, "ck_c", got.CheckConstraints[0].Name)

			require.NotNil(t, got.FK)
			for _, fks := range [][]*metadata.ForeignKey{got.FK.Outgoing, got.FK.Incoming} {
				require.Len(t, fks, 1)
				require.Equal(t, "fk_self", fks[0].Name)
				require.Equal(t, []string{"c", "d"}, fks[0].Columns)
				require.Equal(t, []string{"b col", "z"}, fks[0].RefColumns)
			}
		})
	}
}

// TestConstraintQueries_ConcurrentDDL checks that reading one table's primary
// key, unique constraints and indexes doesn't wait for uncommitted DDL on
// another table. The queries that did wait were often chosen as deadlock
// victims (error 1205): see gh1018.
func TestConstraintQueries_ConcurrentDDL(t *testing.T) {
	tu.SkipShort(t, true)

	th, _, _, _, db := testh.NewWith(t, sakila.MS)
	parent, child := stringz.UniqTableName("gh1018_p"), stringz.UniqTableName("gh1018_c")
	create := []string{
		"CREATE TABLE " + parent + " (a INT PRIMARY KEY, b INT UNIQUE)",
		"CREATE TABLE " + child + " (a INT PRIMARY KEY, b INT REFERENCES " + parent + "(a))",
	}
	drop := []string{"DROP TABLE IF EXISTS " + child, "DROP TABLE IF EXISTS " + parent}

	for _, tc := range []struct {
		name         string
		setup, stmts []string
	}{
		{name: "create", stmts: create},
		{name: "drop", setup: create, stmts: drop},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(func() {
				for _, stmt := range drop {
					_, err := db.ExecContext(th.Context, stmt)
					assert.NoError(t, err)
				}
			})
			for _, stmt := range tc.setup {
				_, err := db.ExecContext(th.Context, stmt)
				require.NoError(t, err)
			}

			tx, err := db.BeginTx(th.Context, nil)
			require.NoError(t, err)
			defer func() { assert.NoError(t, tx.Rollback()) }()
			for _, stmt := range tc.stmts {
				_, err = tx.ExecContext(th.Context, stmt)
				require.NoError(t, err)
			}

			ctx, cancel := context.WithTimeout(th.Context, 10*time.Second)
			defer cancel()
			pk, err := sqlserver.GetPrimaryKeyColumns(ctx, db, "[dbo].["+sakila.TblFilmActor+"]")
			require.NoError(t, err, "the primary key query waited for DDL on another table")
			require.Equal(t, []string{"actor_id", "film_id"}, pk)

			idxs, ucs, err := sqlserver.GetMSSQLIndexes(ctx, db, "dbo", sakila.TblFilmActor)
			require.NoError(t, err, "the index query waited for DDL on another table")
			require.NotEmpty(t, idxs)
			require.Empty(t, ucs)
		})
	}
}

// TestSizeBytesExpr checks that the database size calculation doesn't overflow
// for a database of 2 GB or more. It uses the page counts of a database with a
// 72 MB data file and a 2.3 GB log, for which source inspect failed.
func TestSizeBytesExpr(t *testing.T) {
	th := testh.New(t)
	db := th.OpenDB(th.Source(sakila.MS))

	var got int64
	err := db.QueryRowContext(th.Context, "SELECT "+sqlserver.SizeBytesExpr+
		" FROM (VALUES (CAST(9216 AS INT)), (CAST(304128 AS INT))) AS files (size)").Scan(&got)
	require.NoError(t, err)
	require.Equal(t, int64(2566914048), got)
}

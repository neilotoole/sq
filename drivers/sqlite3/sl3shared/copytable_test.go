package sl3shared_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3/sl3shared"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/testh/tu"
)

// baseSchema is the schema each test starts from. The source table is
// widget, and other has a different column, so that a qualifier bound to
// the wrong table fails to resolve. ANALYZE creates sqlite_stat1, and
// sqlite_stat4 when built with tag sqlite_stat4.
const baseSchema = `
CREATE TABLE widget (id INTEGER);
CREATE TABLE other (oid INTEGER);
CREATE INDEX widget_ix ON widget (id);
CREATE INDEX other_ix ON other (oid);
CREATE TABLE audit (v);
CREATE VIEW v_other AS SELECT oid AS void FROM other;
CREATE TABLE seq_t (id INTEGER PRIMARY KEY AUTOINCREMENT);
INSERT INTO seq_t DEFAULT VALUES;
INSERT INTO other VALUES (500);
ANALYZE;
`

// openDB returns a new SQLite database with baseSchema, plus stmts.
func openDB(t *testing.T, stmts ...string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", tu.TempFile(t, "copy.db"))
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec(baseSchema)
	require.NoError(t, err)
	for _, stmt := range stmts {
		_, err = db.Exec(stmt)
		require.NoError(t, err, stmt)
	}
	return db
}

// copyWidget copies table widget to widget_copy, with BuildCopyTableDDL
// and without data.
func copyWidget(t *testing.T, db *sql.DB) error {
	t.Helper()
	ddl, err := sl3shared.BuildCopyTableDDL(context.Background(), db,
		tablefq.From("widget"), tablefq.From("widget_copy"))
	if err != nil {
		return err
	}
	_, err = db.Exec(ddl.CreateTable)
	require.NoError(t, err, ddl.CreateTable)
	for _, stmt := range ddl.Companions {
		_, err = db.Exec(stmt)
		require.NoError(t, err, stmt)
	}
	return nil
}

// fire runs stmt, with {t} replaced by tbl, and returns what the triggers
// wrote to audit. It then resets the tables the triggers may write to.
func fire(t *testing.T, db *sql.DB, stmt, tbl string) []string {
	t.Helper()
	_, err := db.Exec(strings.ReplaceAll(stmt, "{t}", tbl))
	require.NoError(t, err)

	rows, err := db.Query(`SELECT CAST(v AS TEXT) FROM audit ORDER BY rowid`)
	require.NoError(t, err)
	var got []string
	for rows.Next() {
		var v sql.NullString
		require.NoError(t, rows.Scan(&v))
		got = append(got, v.String)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())

	_, err = db.Exec(fmt.Sprintf(`DELETE FROM audit; DELETE FROM %q; UPDATE other SET oid = 500;`, tbl))
	require.NoError(t, err)
	return got
}

// TestBuildCopyTableDDL_Triggers verifies that a copied trigger does on the
// copy what the original does on the source: each case fires the original
// trigger, copies the table, fires the copied trigger on the same data, and
// compares what each wrote. The cases include every trigger shape that a
// hand-written resolver of SQLite's scope rules got wrong during the review
// of PR #1432 (gh1311).
func TestBuildCopyTableDDL_Triggers(t *testing.T) {
	t.Parallel()
	const insert = `INSERT INTO {t} VALUES (1)`

	testCases := []struct {
		name    string
		trigger string
		// fire is the statement that fires the trigger, with {t} for the
		// table. If empty, insert is used.
		fire string
	}{
		{
			name:    "alias_named_like_table",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit SELECT widget.oid FROM other AS widget; END`,
		},
		{
			name:    "alias_named_like_table_without_as",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit SELECT widget.oid FROM other widget; END`,
		},
		{
			name: "cte_named_like_table",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit SELECT * FROM ` +
				`(WITH widget AS (SELECT 7 AS id) SELECT widget.id FROM widget); END`,
		},
		{
			name: "cte_body_reads_table",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit SELECT * FROM ` +
				`(WITH w AS (SELECT id FROM widget) SELECT id FROM w); END`,
		},
		{
			name: "correlated_subquery",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit ` +
				`SELECT (SELECT widget.id + o.oid FROM other o) FROM widget; END`,
		},
		{
			name: "subquery_alias_shadows_table",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit ` +
				`SELECT (SELECT widget.oid FROM other AS widget) + widget.id FROM widget; END`,
		},
		{
			name: "join_keywords",
			trigger: `AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT widget.id + 2000 FROM widget LEFT JOIN other ON 1; ` +
				`INSERT INTO audit SELECT widget.id + 3000 FROM widget CROSS JOIN other; ` +
				`INSERT INTO audit SELECT widget.id + 4000 FROM widget NATURAL LEFT OUTER JOIN other; END`,
		},
		{
			// Codex review of PR #1432: the same qualifier names a different
			// table in each arm.
			name: "compound_order_by",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit ` +
				`SELECT widget.oid FROM other AS widget UNION ALL SELECT widget.id FROM widget ` +
				`ORDER BY widget.id; END`,
		},
		{
			name: "compound_order_by_reversed",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit ` +
				`SELECT widget.id FROM widget UNION ALL SELECT widget.oid FROM other AS widget ` +
				`ORDER BY widget.oid; END`,
		},
		{
			name: "parenthesized_join_alias",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit ` +
				`SELECT grp.id FROM (widget JOIN other ON 1) AS grp; END`,
		},
		{
			name:    "new_reference",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit SELECT NEW.id + 3000; END`,
		},
		{
			name: "upsert_into_table",
			trigger: `AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO widget (id) VALUES (NEW.id + 100) ON CONFLICT DO NOTHING; ` +
				`INSERT INTO audit SELECT count(*) FROM widget; END`,
		},
		{
			name:    "mixed_case",
			trigger: `AFTER INSERT ON WIDGET BEGIN INSERT INTO audit SELECT WIDGET.id FROM "Widget"; END`,
		},
		{
			name: "update_from",
			trigger: `AFTER INSERT ON widget BEGIN ` +
				`UPDATE other SET oid = oid + widget.id FROM widget; ` +
				`INSERT INTO audit SELECT oid FROM other; END`,
		},
		{
			// Codex review of PR #1432: the index is renamed with the copy.
			name: "indexed_by_source_index",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit ` +
				`SELECT widget.id FROM widget INDEXED BY widget_ix; END`,
		},
		{
			name: "indexed_by_other_index",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit ` +
				`SELECT o.oid FROM other AS o INDEXED BY other_ix; END`,
		},
		{
			name:    "view",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit SELECT void + widget.id FROM v_other, widget; END`,
		},
		{
			name:    "rowid",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit SELECT widget.rowid FROM widget; END`,
		},
		{
			name: "sqlite_sequence",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit ` +
				`SELECT seq FROM sqlite_sequence WHERE name = 'seq_t'; END`,
		},
		{
			name: "sqlite_stat1",
			trigger: `AFTER INSERT ON widget BEGIN INSERT INTO audit ` +
				`SELECT count(*) FROM sqlite_stat1 WHERE tbl = 'other'; END`,
		},
		{
			name: "update_of_column_with_when",
			trigger: `AFTER UPDATE OF id ON widget WHEN NEW.id > 1 BEGIN ` +
				`INSERT INTO audit SELECT widget.id + OLD.id FROM widget; END`,
			fire: `INSERT INTO {t} VALUES (1); UPDATE {t} SET id = 2`,
		},
		{
			name: "before_delete",
			trigger: `BEFORE DELETE ON widget BEGIN ` +
				`INSERT INTO audit SELECT count(*) FROM widget WHERE widget.id = OLD.id; END`,
			fire: `INSERT INTO {t} VALUES (1); DELETE FROM {t}`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := openDB(t, `CREATE TRIGGER widget_trg `+tc.trigger)
			fireStmt := tc.fire
			if fireStmt == "" {
				fireStmt = insert
			}

			want := fire(t, db, fireStmt, "widget")
			require.NotEmpty(t, want, "the source trigger must write to audit")

			require.NoError(t, copyWidget(t, db))

			var onTbl string
			require.NoError(t, db.QueryRow(`SELECT tbl_name FROM sqlite_master `+
				`WHERE type = 'trigger' AND name = 'widget_trg_widget_copy'`).Scan(&onTbl))
			require.Equal(t, "widget_copy", onTbl)

			got := fire(t, db, fireStmt, "widget_copy")
			require.Equal(t, want, got)
		})
	}
}

// TestBuildCopyTableDDL_TriggerErrors verifies that BuildCopyTableDDL fails,
// with SQLite's own error where SQLite reports one, when a trigger can't be
// copied faithfully.
func TestBuildCopyTableDDL_TriggerErrors(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name    string
		stmts   []string
		wantErr string
	}{
		{
			// Codex review of PR #1432: SQLite binds widget.id to whichever
			// widget has an id column, and can't retarget the qualifier.
			name: "duplicate_from_name",
			stmts: []string{`CREATE TRIGGER widget_trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT widget.id FROM other AS widget JOIN main.widget ON 1; END`},
			wantErr: "no such column: widget.id",
		},
		{
			// Renaming widget to widget_copy would make the inner SELECT read
			// the CTE.
			name: "cte_named_like_destination",
			stmts: []string{`CREATE TRIGGER widget_trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT id FROM ` +
				`(WITH widget_copy AS (SELECT 99 AS id) SELECT id FROM widget); END`},
			wantErr: "a CTE or alias named {widget_copy} would hide the copied table",
		},
		{
			// After the rename, two FROM items are named widget_copy, and the
			// capture check can't follow the qualifier through a rename.
			name: "alias_named_like_destination",
			stmts: []string{`CREATE TRIGGER widget_trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT widget.id + 0 * widget_copy.oid ` +
				`FROM widget, other AS widget_copy; END`},
			wantErr: "doesn't hide the copied table",
		},
		{
			name: "broken_source_trigger",
			stmts: []string{`CREATE TRIGGER widget_trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO gone VALUES (1); END`},
			wantErr: "no such table: main.gone",
		},
		{
			// A virtual table whose module neither the scratch database nor
			// the source has, and whose module arguments declare no
			// columns, gets no stand-in.
			name: "virtual_table_without_module_or_columns",
			stmts: []string{
				`PRAGMA writable_schema = ON`,
				`INSERT INTO sqlite_master VALUES ('table', 'vt', 'vt', 0, ` +
					`'CREATE VIRTUAL TABLE vt USING nosuchmodule(opt=1)')`,
				`PRAGMA writable_schema = OFF`,
				`CREATE TRIGGER widget_trg AFTER INSERT ON widget BEGIN ` +
					`INSERT INTO audit SELECT a FROM vt; END`,
			},
			wantErr: "no such table: main.vt",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := openDB(t, tc.stmts...)
			_, err := sl3shared.BuildCopyTableDDL(context.Background(), db,
				tablefq.From("widget"), tablefq.From("widget_copy"))
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
			require.Contains(t, err.Error(), "copy triggers of {widget}")
		})
	}
}

// TestBuildCopyTableDDL_UnknownFunctionAndCollation verifies that a trigger
// calling a function, or using a collation, that this SQLite build doesn't
// have is still copied. Another application using the database may define
// them, and name resolution doesn't need them.
func TestBuildCopyTableDDL_UnknownFunctionAndCollation(t *testing.T) {
	t.Parallel()
	db := openDB(t, `CREATE TRIGGER widget_trg AFTER INSERT ON widget BEGIN `+
		`INSERT INTO audit SELECT app_func(widget.id) FROM widget ORDER BY 1 COLLATE app_coll; END`)

	ddl, err := sl3shared.BuildCopyTableDDL(context.Background(), db,
		tablefq.From("widget"), tablefq.From("widget_copy"))
	require.NoError(t, err)
	require.Len(t, ddl.Companions, 2)
	require.Equal(t, `CREATE INDEX "widget_ix_widget_copy" ON "widget_copy" (id)`, ddl.Companions[0])
	require.Equal(t, `CREATE TRIGGER "widget_trg_widget_copy" AFTER INSERT ON "widget_copy" BEGIN `+
		`INSERT INTO audit SELECT app_func("widget_copy".id) FROM "widget_copy" `+
		`ORDER BY 1 COLLATE app_coll; END`, ddl.Companions[1])
}

// TestBuildCopyTableDDL_FTS5 verifies that a trigger keeping an FTS5 index
// in sync is copied. It needs the fts5 module, which mattn/go-sqlite3 has
// only with build tag sqlite_fts5, as sq's builds and make test set.
func TestBuildCopyTableDDL_FTS5(t *testing.T) {
	t.Parallel()
	db := openDB(t)
	if _, err := db.Exec(`CREATE VIRTUAL TABLE docs USING fts5(body)`); err != nil {
		require.Contains(t, err.Error(), "no such module: fts5")
		t.Skip("needs the fts5 module: build tag sqlite_fts5")
	}
	// The body uses FTS5's hidden columns: docs, named like the table, and
	// rank.
	_, err := db.Exec(`CREATE TRIGGER widget_trg AFTER INSERT ON widget BEGIN ` +
		`INSERT INTO docs (rowid, body) VALUES (NEW.id, 'hello again'); ` +
		`INSERT INTO audit SELECT count(*) FROM docs WHERE docs MATCH 'again'; ` +
		`INSERT INTO audit SELECT rank IS NOT NULL FROM docs WHERE docs MATCH 'hello'; ` +
		`DELETE FROM docs; END`)
	require.NoError(t, err)

	want := fire(t, db, `INSERT INTO {t} VALUES (1)`, "widget")
	require.NoError(t, copyWidget(t, db))
	got := fire(t, db, `INSERT INTO {t} VALUES (1)`, "widget_copy")
	require.Equal(t, want, got)
}

// TestBuildCopyTableDDL_VirtualTableWithoutModule verifies that a trigger
// using a virtual table whose module isn't available is copied, with a
// stand-in for the virtual table built from the columns its module
// arguments declare. The FTS5 case also needs FTS5's hidden columns. With
// build tag sqlite_fts5, the scratch database creates the FTS5 table from
// its real DDL instead.
func TestBuildCopyTableDDL_VirtualTableWithoutModule(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name    string
		ddl     string
		body    string
		wantDDL string
	}{
		{
			name: "unknown_module",
			ddl:  `CREATE VIRTUAL TABLE vt USING nosuchmodule(a, "b c", +aux, opt=1)`,
			body: `INSERT INTO audit SELECT a + "b c" + aux FROM vt WHERE vt.a = NEW.id; `,
			wantDDL: `CREATE TRIGGER "widget_trg_widget_copy" AFTER INSERT ON "widget_copy" BEGIN ` +
				`INSERT INTO audit SELECT a + "b c" + aux FROM vt WHERE vt.a = NEW.id; END`,
		},
		{
			name: "fts5",
			ddl:  `CREATE VIRTUAL TABLE vt USING fts5(body, tokenize = 'porter')`,
			body: `INSERT INTO audit SELECT rank FROM vt, widget WHERE vt MATCH 'x' AND widget.id = NEW.id; `,
			wantDDL: `CREATE TRIGGER "widget_trg_widget_copy" AFTER INSERT ON "widget_copy" BEGIN ` +
				`INSERT INTO audit SELECT rank FROM vt, "widget_copy" ` +
				`WHERE vt MATCH 'x' AND "widget_copy".id = NEW.id; END`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The sqlite_master row stands in for a virtual table created
			// by a build of SQLite that has the module.
			db := openDB(t,
				`PRAGMA writable_schema = ON`,
				fmt.Sprintf(`INSERT INTO sqlite_master VALUES ('table', 'vt', 'vt', 0, '%s')`,
					strings.ReplaceAll(tc.ddl, "'", "''")),
				`PRAGMA writable_schema = OFF`,
				`CREATE TRIGGER widget_trg AFTER INSERT ON widget BEGIN `+tc.body+`END`,
			)
			ddl, err := sl3shared.BuildCopyTableDDL(context.Background(), db,
				tablefq.From("widget"), tablefq.From("widget_copy"))
			require.NoError(t, err)
			require.Equal(t, tc.wantDDL, ddl.Companions[len(ddl.Companions)-1])
		})
	}
}

// TestBuildCopyTableDDL_BrokenView verifies that a view whose table was
// dropped, which makes reading every table's columns in one query fail,
// doesn't stop a trigger from being copied.
func TestBuildCopyTableDDL_BrokenView(t *testing.T) {
	t.Parallel()
	db := openDB(t,
		`CREATE TABLE gone (x)`,
		`CREATE VIEW v_broken AS SELECT x FROM gone`,
		`DROP TABLE gone`,
		`CREATE TRIGGER widget_trg AFTER INSERT ON widget BEGIN `+
			`INSERT INTO audit SELECT widget.oid + NEW.id FROM other AS widget; END`)

	want := fire(t, db, `INSERT INTO {t} VALUES (1)`, "widget")
	require.Equal(t, []string{"501"}, want)
	require.NoError(t, copyWidget(t, db))
	require.Equal(t, want, fire(t, db, `INSERT INTO {t} VALUES (1)`, "widget_copy"))
}

// TestBuildCopyTableDDL_NoTriggers verifies the DDL for a table with an
// index and no triggers, which doesn't need the scratch database.
func TestBuildCopyTableDDL_NoTriggers(t *testing.T) {
	t.Parallel()
	db := openDB(t)
	ddl, err := sl3shared.BuildCopyTableDDL(context.Background(), db,
		tablefq.From("WIDGET"), tablefq.T{Schema: "main", Table: "widget_copy"})
	require.NoError(t, err)
	require.Equal(t, `CREATE TABLE "main"."widget_copy" (id INTEGER)`, ddl.CreateTable)
	require.Equal(t, []string{`CREATE INDEX "main"."widget_ix_widget_copy" ON "widget_copy" (id)`},
		ddl.Companions)
}

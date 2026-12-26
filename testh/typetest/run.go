package typetest

import (
	"context"
	"database/sql/driver"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// Config configures Run for one driver.
type Config struct {
	// ColumnDecl declares one column of type decl for variant v, with expr
	// the default expression of a Defaulted column or the generation clause
	// of a Generated one (empty for the other variants). Nil means
	// DefaultColumnDecl.
	ColumnDecl func(decl string, v Variant, expr string) string

	// DefaultExpr rewrites lit, the SQL literal for a case's Val, as the
	// default expression of its Defaulted column col, where the dialect
	// needs another form for a default: MySQL's parenthesized ('seven') for a
	// TEXT column, for example. Nil means the literal as is. It isn't called
	// for a case that sets Case.DefaultExpr.
	DefaultExpr func(col Column, lit string) string

	// CheckSettings verifies the server settings that the expectations
	// assume, on the connection that creates the table. It returns an error
	// naming the setting if one doesn't match. Nil means no check.
	//
	// Where the database reads a time literal in the session's time zone, it
	// must check that the zone is UTC: the Defaulted columns' default
	// literals are read when the table is created, on that connection, and
	// DDLPrelude doesn't run there (only in the generated DDL file and the
	// ddl subtest). MySQL's check, for example, requires a UTC time_zone.
	CheckSettings func(ctx context.Context, db sqlz.DB, serverVer string) error

	// ImplicitChecks, if set, returns the clauses of the CHECK constraints
	// that the database adds on its own for column col, as the database
	// reports them: MariaDB's json_valid(`col_json`) for a JSON column, for
	// example. The test tables declare no CHECK constraints, so with
	// ImplicitChecks nil, any that's reported is wrong.
	ImplicitChecks func(col Column) []string

	// Handle is the source handle, e.g. sakila.My.
	Handle string

	// FoldName maps a table or column name as the harness writes it (lower
	// case, unquoted) to the name the database reports, e.g. strings.ToUpper
	// for Oracle, which folds unquoted names to upper case. Nil means names are
	// reported as written.
	FoldName func(string) string

	// Literal renders an input as a SQL literal in the driver's dialect, for
	// the generated DDL file (see CheckDDL). Nil means DefaultLiteral only.
	Literal LiteralFunc

	// DDLPrelude holds statements the generated DDL file runs before it
	// creates the table, to set up the session its literals assume: MySQL's
	// SET time_zone = '+00:00', for example, since MySQL reads a TIMESTAMP
	// literal in the session's time zone. The ddl subtest runs them too.
	DDLPrelude []string

	// DDLCheckSession holds statements the ddl subtest runs on the connection
	// that loads the generated DDL, before the DDL itself, and that aren't
	// written to the file. Set that session's time zone to CheckTimeZone, so
	// that a time literal that depends on the loader's time zone reads back
	// wrong and fails the check. Leave it empty for a database with no session
	// time zone.
	DDLCheckSession []string

	// TableSuffix, if set, is appended to the CREATE TABLE statement, e.g.
	// "ENGINE = MergeTree() ORDER BY row_id" for ClickHouse.
	TableSuffix string

	// RowIDDecl declares the row_id column, e.g. "INT NOT NULL PRIMARY KEY".
	RowIDDecl string

	// IdentityRowIDDecl, if set, declares the row_id column of an Identity
	// case's table in place of RowIDDecl: where the identity column must
	// itself be the primary key, as SQLite's INTEGER PRIMARY KEY
	// AUTOINCREMENT must, for example.
	IdentityRowIDDecl string

	// Rebuild, if set, is the driver's rule for rebuilding a column_type
	// from base_type, type_params, type_schema and nullable. Run then checks
	// it on every column not exempted by Want.RebuildExempt: see
	// DiffRebuild. Nil means the rule isn't checked, for a driver that
	// doesn't report type_params yet.
	Rebuild RebuildFunc

	// Cases is the driver's case table.
	Cases []Case

	// DefaultRoundTrip, if true, checks that each Defaulted column's
	// default_value is DDL-ready, as #1365's spec (D18) promises: after the
	// other checks, Run creates one more table, declaring each Defaulted
	// column as its type with DEFAULT followed by the default_value the
	// column reports, and requires each to report the same default_value
	// again, on both inspect paths. Generated and Identity columns aren't
	// redeclared. False means the check doesn't run, for a driver whose
	// default_value isn't DDL-ready yet.
	DefaultRoundTrip bool
}

// foldName returns cfg.FoldName, or the identity function if it's nil.
func foldName(cfg Config) func(string) string {
	if cfg.FoldName == nil {
		return func(s string) string { return s }
	}
	return cfg.FoldName
}

// wantChecks returns the clauses of the CHECK constraints expected on a table
// of cols: those cfg.ImplicitChecks returns for each column.
func wantChecks(cfg Config, cols []Column) []string {
	if cfg.ImplicitChecks == nil {
		return nil
	}
	var clauses []string
	for _, col := range cols {
		clauses = append(clauses, cfg.ImplicitChecks(col)...)
	}
	return clauses
}

// Run creates a table with a column for each case and variant, inserts
// three rows, and checks what sq reports: the inspect metadata from both
// TableMetadata and SourceMetadata, and, for each column, the query result
// kind and values, read with one query per column and then with one query
// over all columns together. An Identity column gets a table of its own, and
// the same checks in a subtest named after its case. Run's ddl subtest then
// creates the tables again from the generated DDL's literals and checks
// their values too: see the package doc's Generated DDL section. If
// cfg.DefaultRoundTrip is set, its default_roundtrip subtest then declares
// each Defaulted column again with the default_value it reports: see
// Config.DefaultRoundTrip.
//
// Run skips when cfg.Handle isn't configured, and under -short when it's an
// external database. Embedded sources (SQLite, DuckDB) always run. It
// doesn't call t.Parallel; the caller decides.
func Run(t *testing.T, cfg Config) { //nolint:thelper // Run is the test body; failures should point into it.
	if slices.Contains(sakila.SQLAllExternal(), cfg.Handle) {
		tu.SkipShort(t, true)
	}

	th := testh.New(t)
	if !th.SourceConfigured(cfg.Handle) {
		t.Skipf("source %s not configured", cfg.Handle)
	}
	src := th.Source(cfg.Handle)
	if cfg.Handle == sakila.DBX {
		// Run creates and fills its tables with raw SQL.
		th.DBXWritable()
	}
	if cfg.Handle == sakila.BQ {
		// Run creates and fills its tables with raw SQL.
		th.BQWritable()
	}

	serverVer, err := serverVersion(th.Context, cfg.Handle, th.Open(src).DBSemver)
	require.NoError(t, err)
	t.Logf("%s: server version %s", cfg.Handle, serverVer)

	if dumpEnabled(t) {
		cfg = dumpConfig(cfg)
	}
	cols, err := Resolve(cfg.Cases, serverVer)
	if err == nil {
		err = ResolveDefaultExprs(cfg, cols)
	}
	require.NoError(t, err)
	require.NotEmpty(t, cols)

	fold := foldName(cfg)

	mainCols, identCols := splitTables(cols)
	tbl := stringz.UniqTableName("type_test")
	setupTable(th, src, cfg, serverVer, tableStmts{Name: tbl, Cols: mainCols}, cfg.RowIDDecl)
	mainCols = expandTableToken(mainCols, fold(tbl))

	identTbls := make([]tableStmts, len(identCols))
	for i, col := range identCols {
		name := stringz.UniqTableName("type_test_" + col.Case.Name)
		own, setup, teardown := ownTable(col, name)
		identTbls[i] = tableStmts{Name: name, Cols: []Column{own}, Setup: setup, Teardown: teardown}
		setupTable(th, src, cfg, serverVer, identTbls[i], identityRowIDDecl(cfg))
		identTbls[i].Cols = expandTableToken(identTbls[i].Cols, fold(name))
	}

	if dumpEnabled(t) {
		dumpActual(t, th, src, fold, serverVer, tbl, mainCols)
		for _, it := range identTbls {
			dumpActual(t, th, src, fold, serverVer, it.Name, it.Cols)
		}
	}

	checkTable(t, th, src, cfg, serverVer, tbl, mainCols)
	for _, it := range identTbls {
		t.Run(it.Cols[0].Case.Name, func(t *testing.T) {
			checkTable(t, th, src, cfg, serverVer, it.Name, it.Cols)
		})
	}

	t.Run("ddl", func(t *testing.T) {
		checkDDLLoads(t, th, src, cfg, fold, serverVer)
	})

	if cfg.DefaultRoundTrip {
		t.Run("default_roundtrip", func(t *testing.T) {
			checkDefaultRoundTrip(t, th, src, cfg, serverVer, tbl, mainCols)
		})
	}
}

// serverVersion returns the version of the server that handle connects to, as
// read by dbSemver. For a handle in sakila.Versionless, it returns an empty
// string without calling dbSemver. For any other, a version that isn't a
// canonical semver is an error.
func serverVersion(ctx context.Context, handle string, dbSemver func(context.Context) (string, error),
) (string, error) {
	if slices.Contains(sakila.Versionless(), handle) {
		return "", nil
	}
	ver, err := dbSemver(ctx)
	if err != nil {
		return "", err
	}
	if !semver.IsValid(ver) {
		return "", errz.Errorf("typetest: source %s: invalid server version {%s}: must be a canonical semver",
			handle, ver)
	}
	return ver, nil
}

// checkTable runs the checks on table tbl of cols, each in a subtest: the
// inspect metadata from TableMetadata and SourceMetadata, each column's
// query, and the query over all columns together.
func checkTable(t *testing.T, th *testh.Helper, src *source.Source, cfg Config, serverVer, tbl string,
	cols []Column,
) {
	t.Helper()
	fold := foldName(cfg)
	checks := wantChecks(cfg, cols)

	t.Run("TableMetadata", func(t *testing.T) {
		tblMeta, err := th.TableMetadata(src, fold(tbl))
		require.NoError(t, err)
		checkMeta(t, "TableMetadata", cfg, serverVer, tblMeta, cols, checks)
	})

	t.Run("SourceMetadata", func(t *testing.T) {
		srcMeta, err := th.SourceMetadata(src)
		require.NoError(t, err)
		tblMeta := srcMeta.Table(fold(tbl))
		require.NotNil(t, tblMeta, "SourceMetadata: table %s not found", fold(tbl))
		checkMeta(t, "SourceMetadata", cfg, serverVer, tblMeta, cols, checks)
	})

	for _, col := range cols {
		t.Run(col.Name+"/query", func(t *testing.T) {
			checkColumnQuery(t, th, src, serverVer, tbl, col)
		})
	}

	t.Run("select_all", func(t *testing.T) {
		checkSelectAll(t, th, src, fold, serverVer, tbl, cols)
	})
}

// checkDDLLoads executes the statements of the generated DDL file (see
// CheckDDL), rendered for this server's version under table names of its
// own, and runs the whole-table value checks against each table, then the
// per-column check of each column with an expected query error. It proves
// the file loads on this server, and that each input's SQL literal reads back
// as expected (see Want.LiteralVal), or fails to as the bound input does.
// An Identity case's table is checked in a subtest named after its case.
func checkDDLLoads(t *testing.T, th *testh.Helper, src *source.Source, cfg Config, fold func(string) string,
	serverVer string,
) {
	t.Helper()

	tables, err := renderTables(cfg, stringz.UniqTableName("coltypes"), serverVer)
	require.NoError(t, err)

	loadDDL(t, th, src, cfg, serverVer, tables)

	for i, tbl := range tables {
		litCols := slices.Clone(tbl.Cols)
		for j := range litCols {
			litCols[j].Want = litCols[j].LiteralWant
		}
		check := func(t *testing.T) {
			t.Helper()
			// Subtests, so that a failure in one doesn't hide the others.
			t.Run("select_all", func(t *testing.T) {
				checkSelectAll(t, th, src, fold, serverVer, tbl.Name, litCols)
			})

			// checkSelectAll leaves out the columns with an expected query
			// error. Query each of those on its own, as Run does for the bound
			// table, so a literal that clears or changes the error fails too.
			for _, col := range litCols {
				if col.QueryErr.Set {
					t.Run(col.Name+"/query", func(t *testing.T) {
						checkColumnQuery(t, th, src, serverVer, tbl.Name, col)
					})
				}
			}
		}
		if i == 0 {
			check(t)
			continue
		}
		t.Run(litCols[0].Case.Name, check)
	}
}

// loadDDL executes the statements of tables, after cfg.DDLPrelude, on a
// connection of its own, set up as cfg.DDLCheckSession says. It discards the
// connection before returning, so that its session settings don't leak into
// the pool the checks read through, and so the checks can use it, as they
// must with a pool of one connection (conn.max-open=1). It registers the
// cleanups that drop each table and then run its Teardown.
func loadDDL(t *testing.T, th *testh.Helper, src *source.Source, cfg Config, serverVer string,
	tables []tableStmts,
) {
	t.Helper()

	conn, err := th.OpenDB(src).Conn(th.Context)
	require.NoError(t, err)
	defer func() {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
	}()

	exec := func(what, stmt string) {
		_, execErr := conn.ExecContext(th.Context, stmt)
		require.NoError(t, execErr, "server %s: %s: %s", serverVer, what, stmt)
	}
	for _, stmt := range cfg.DDLCheckSession {
		exec("DDLCheckSession statement", stmt)
	}
	for _, stmt := range cfg.DDLPrelude {
		exec("generated DDL statement", stmt)
	}
	for _, tbl := range tables {
		createTable(t, th, src, serverVer, tbl, func(stmt string) { exec("generated DDL statement", stmt) })
		for _, stmt := range tbl.Inserts {
			exec("generated DDL statement", stmt)
		}
	}
}

// createTable runs tbl's Setup statements and its Create statement through
// exec, and registers the cleanups that drop the table and then run its
// Teardown statements. The Teardown cleanup is registered before Setup runs,
// so that a Setup statement that fails after an earlier one succeeded
// leaves nothing behind. If Setup didn't finish, Teardown is best effort:
// each statement runs, and an error is ignored, since what it drops may not
// exist. The drop is registered once the table exists, so that a failed
// CREATE TABLE doesn't fail again in cleanup.
func createTable(tb testing.TB, th *testh.Helper, src *source.Source, serverVer string, tbl tableStmts,
	exec func(stmt string),
) {
	tb.Helper()

	var setupDone bool
	if len(tbl.Teardown) > 0 {
		tb.Cleanup(func() {
			db := th.OpenDB(src)
			for _, stmt := range tbl.Teardown {
				_, err := db.ExecContext(th.Context, stmt)
				if setupDone {
					require.NoError(tb, err, "server %s: teardown: %s", serverVer, stmt)
				}
			}
		})
	}
	for _, stmt := range tbl.Setup {
		exec(stmt)
	}
	setupDone = true
	exec(tbl.Create)
	tb.Cleanup(func() { th.DropTable(src, tablefq.From(tbl.Name)) })
}

// TableToken stands for a test table's name in an expected default_value or
// generated_expr, whose text can include it, and in an Identity case's Decl,
// Setup and Teardown: table names are generated per run. For example, a
// Postgres serial column's default is
// "nextval('" + TableToken + "_col_serial_seq'::regclass)".
const TableToken = "{table}"

// expandTableToken returns a copy of cols with TableToken in each expected
// default_value and generated_expr replaced by tbl.
func expandTableToken(cols []Column, tbl string) []Column {
	out := slices.Clone(cols)
	for i := range out {
		out[i].Default = strings.ReplaceAll(out[i].Default, TableToken, tbl)
		out[i].GeneratedExpr = strings.ReplaceAll(out[i].GeneratedExpr, TableToken, tbl)
	}
	return out
}

// setupTable checks the server settings, then creates table tbl.Name of
// tbl.Cols, with row_id declared rowIDDecl, and inserts its three rows,
// binding each input, all on one connection. tbl.Setup and tbl.Teardown run
// before it's created and after it's dropped (see createTable).
func setupTable(th *testh.Helper, src *source.Source, cfg Config, serverVer string, tbl tableStmts,
	rowIDDecl string,
) {
	t := th.T
	ctx := th.Context

	// Closed when setup returns, before any inspect or query: those borrow
	// from the same grip's pool, and with conn.max-open=1 a conn held here
	// would block them indefinitely.
	conn, err := th.OpenDB(src).Conn(ctx)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()

	if cfg.CheckSettings != nil {
		require.NoError(t, cfg.CheckSettings(ctx, conn, serverVer))
	}

	colDecl := cfg.ColumnDecl
	if colDecl == nil {
		colDecl = DefaultColumnDecl
	}

	tbl.Create = CreateTable(tbl.Name, rowIDDecl, tbl.Cols, colDecl, cfg.TableSuffix)
	createTable(t, th, src, serverVer, tbl, func(stmt string) {
		_, execErr := conn.ExecContext(ctx, stmt)
		require.NoError(t, execErr, "server %s: create table: %s", serverVer, stmt)
	})

	placeholders := th.SQLDriverFor(src).Dialect().Placeholders
	for row := range 3 {
		query, args := Insert(tbl.Name, tbl.Cols, row, placeholders)
		_, err = conn.ExecContext(ctx, query, args...)
		require.NoError(t, err, "server %s: insert row %d: %s", serverVer, row+1, query)
	}
}

// checkMeta checks tblMeta, from the inspect path named by path, against
// cols: the column names in order, the table-level fields (see diffTable),
// then each column's fields, and its rebuild rule if cfg.Rebuild is set.
func checkMeta(t *testing.T, path string, cfg Config, serverVer string, tblMeta *metadata.Table, cols []Column,
	checks []string,
) {
	t.Helper()
	fold := foldName(cfg)

	wantNames := []string{fold(rowIDCol)}
	for _, col := range cols {
		wantNames = append(wantNames, fold(col.Name))
	}
	gotNames := make([]string, len(tblMeta.Columns))
	for i, c := range tblMeta.Columns {
		gotNames[i] = c.Name
	}
	require.Equal(t, wantNames, gotNames, "%s: server %s: column names", path, serverVer)
	if msgs := diffTable(path, tblMeta, checks); len(msgs) > 0 {
		t.Error(strings.Join(msgs, "\n"))
	}

	colMsgs := diffColumns(path, cfg, serverVer, tblMeta, cols)
	for i, col := range cols {
		t.Run(col.Name, func(t *testing.T) {
			if len(colMsgs[i]) > 0 {
				t.Error(strings.Join(colMsgs[i], "\n"))
			}
		})
	}
}

// diffColumns returns checkMeta's messages for each of cols, by index: for
// cols[i], checked against tblMeta.Columns[i+1] (after row_id), DiffMeta's
// messages, then DiffRebuild's with cfg.Rebuild. checkMeta has checked the
// column names, so the two line up.
func diffColumns(path string, cfg Config, serverVer string, tblMeta *metadata.Table, cols []Column) [][]string {
	msgs := make([][]string, len(cols))
	for i, col := range cols {
		got := tblMeta.Columns[i+1]
		msgs[i] = append(DiffMeta(path, serverVer, got, col), DiffRebuild(path, serverVer, cfg.Rebuild, got, col)...)
	}
	return msgs
}

// diffTable returns one message for each table-level field of tblMeta, from
// the inspect path named by path, that's wrong. The test tables have no view
// definition or triggers, so any reported is wrong. Their CHECK constraints
// are those the database adds on its own: checks holds their clauses, in any
// order, and is empty for most databases.
func diffTable(path string, tblMeta *metadata.Table, checks []string) []string {
	var msgs []string
	add := func(field string, n int) {
		if n > 0 {
			msgs = append(msgs, fmt.Sprintf("%s: table %s: %s: want none, got %d", path, tblMeta.Name, field, n))
		}
	}
	add("view_definition", len(tblMeta.ViewDefinition))
	add("triggers", len(tblMeta.Triggers))

	gotChecks := make([]string, len(tblMeta.CheckConstraints))
	for i, cc := range tblMeta.CheckConstraints {
		gotChecks[i] = cc.Clause
	}
	wantChecks := slices.Clone(checks)
	slices.Sort(gotChecks)
	slices.Sort(wantChecks)
	if !slices.Equal(gotChecks, wantChecks) {
		msgs = append(msgs, fmt.Sprintf("%s: table %s: check_constraints: want %q, got %q",
			path, tblMeta.Name, wantChecks, gotChecks))
	}
	return msgs
}

// checkColumnQuery reads col alone and checks its result kind and values,
// or its expected query error.
func checkColumnQuery(t *testing.T, th *testh.Helper, src *source.Source, serverVer, tbl string, col Column) {
	t.Helper()
	query := SelectColumn(tbl, col)

	if col.QueryErr.Set {
		// The record writer fills the sink on its own goroutine. Wait for it
		// to finish before leaving, even though the sink isn't read.
		recw := output.NewRecordWriterAdapter(th.Context, &testh.RecordSink{})
		queryErr := libsq.QuerySQL(th.Context, th.Open(src), nil, recw, nil, query)
		_, _ = recw.Wait()
		require.NoError(t, MatchQueryErr(queryErr, col, query), "server %s", serverVer)
		return
	}

	// th.QuerySQL waits for the record writer before returning the sink.
	sink, err := th.QuerySQL(src, nil, query)
	require.NoError(t, err, "column %s (%s) on server %s: %s", col.Name, col.Case.Decl, serverVer, query)
	checkRecords(t, serverVer, sink, 1, col)
}

// checkSelectAll reads every column without an expected query error in one
// query, and checks each against its expectations.
func checkSelectAll(t *testing.T, th *testh.Helper, src *source.Source, fold func(string) string, serverVer,
	tbl string, cols []Column,
) {
	t.Helper()
	query := SelectAll(tbl, cols)
	sink, err := th.QuerySQL(src, nil, query)
	require.NoError(t, err, "server %s: %s", serverVer, query)

	// Results are mapped to columns by position, so check the positions
	// first: a mismatch fails here with the names, not as an index panic.
	gotNames := make([]string, len(sink.RecMeta))
	for i, fm := range sink.RecMeta {
		gotNames[i] = fm.Name()
	}
	wantNames := SelectAllNames(cols)
	for i := range wantNames {
		wantNames[i] = fold(wantNames[i])
	}
	require.Equal(t, wantNames, gotNames, "server %s: result column names: %s", serverVer, query)

	pos := 1 // position 0 is row_id
	for _, col := range cols {
		if col.QueryErr.Set {
			continue
		}
		checkRecords(t, serverVer, sink, pos, col)
		pos++
	}
}

// diffRowIDs returns an error unless recs are the three rows in order: each
// record's first field, row_id, is int64 1, 2 and 3. Every query orders by
// row_id, and the value checks rely on it, so this makes that assumption
// explicit: a failure here points at row order or row_id, not at a value.
func diffRowIDs(recs []record.Record) error {
	for i, rec := range recs {
		if len(rec) == 0 || rec[0] != any(int64(i+1)) {
			var got any
			if len(rec) > 0 {
				got = rec[0]
			}
			return errz.Errorf("record %d: want row_id int64(%d), got %T(%v)", i, i+1, got, got)
		}
	}
	return nil
}

// checkRecords checks the field at position pos of sink's three records
// against col's expected kind and values.
func checkRecords(t *testing.T, serverVer string, sink *testh.RecordSink, pos int, col Column) {
	t.Helper()
	require.Len(t, sink.Recs, 3, "column %s (%s) on server %s: record count", col.Name, col.Case.Decl, serverVer)
	require.NoError(t, diffRowIDs(sink.Recs), "column %s (%s) on server %s: row_id", col.Name, col.Case.Decl,
		serverVer)
	// Compared by name, so a failure reads "int" rather than 3.
	require.Equal(t, col.QueryKind.String(), sink.RecMeta[pos].Kind().String(),
		"column %s (%s) on server %s: query result kind", col.Name, col.Case.Decl, serverVer)
	for row := range 3 {
		require.NoError(t, diffValue(col.Want[row], sink.Recs[row][pos]),
			"column %s (%s) on server %s: row %d value", col.Name, col.Case.Decl, serverVer, row+1)
	}
}

// diffValue returns nil if got, a record value read back, matches want, an
// expected value: by want's Match if want is a Matcher, otherwise by
// equality, as require.Equal compares. Otherwise it returns an error showing
// both values as a dump does (see fmtGoValue).
func diffValue(want, got any) error {
	if m, ok := want.(Matcher); ok {
		return m.Match(got)
	}
	if assert.ObjectsAreEqual(want, got) {
		return nil
	}
	return errz.Errorf("want %s, got %s", fmtGoValue(want), fmtGoValue(got))
}

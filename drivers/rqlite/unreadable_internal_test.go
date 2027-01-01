package rqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/rqlite/gorqlite"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh/tu"
)

// sqliteServer is an HTTP server that runs the queries it gets, as an rqlite node
// does, on a SQLite database. With it, a test doesn't need an rqlite server, and can
// have a view or virtual table that can't be read, which would fail other tests in the
// shared rqlite test database.
type sqliteServer struct {
	// backend is the server's SQLite database, for changing it directly.
	backend *sql.DB

	// db is connected to the server as a client.
	db *sql.DB

	// beforeQuery, if set, is called with each query before it runs. If it returns
	// a non-nil result, that's returned to the client instead of running the query.
	beforeQuery func(query string) any

	// changeResults, if set, returns the results to send to the client instead of
	// those for the queries of a request.
	changeResults func(results []any) []any

	// requests counts the requests to the server.
	requests atomic.Int64

	// noCodes makes the server leave SQLite's codes out of its errors, as rqlite
	// does before v10.6.0.
	noCodes bool
}

// newSQLiteServer returns a server whose database has been set up by running stmts.
func newSQLiteServer(t *testing.T, stmts ...string) *sqliteServer {
	t.Helper()
	// Create the dir first, so that the database is closed before the dir is removed:
	// Windows can't remove an open file.
	fpath := filepath.Join(tu.TempDir(t), "test.db")
	s := &sqliteServer{}
	t.Cleanup(func() { require.NoError(t, s.backend.Close()) })
	open := func() {
		var err error
		// Don't wait for each write to reach the disk, which is slow on Windows.
		s.backend, err = sql.Open("sqlite3", fpath+"?_synchronous=OFF&_journal_mode=MEMORY")
		require.NoError(t, err)
		s.backend.SetMaxOpenConns(1)
	}
	open()
	s.exec(t, stmts...)
	// Use a new connection, because one that has opened a virtual table doesn't
	// notice if its data is then damaged.
	require.NoError(t, s.backend.Close())
	open()

	server := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(server.Close)
	s.db = sql.OpenDB(newTestConnector(server.URL+"?disableClusterDiscovery=true", newTransport(false)))
	t.Cleanup(func() { _ = s.db.Close() })
	return s
}

// exec runs stmts on the server's database, without a request.
func (s *sqliteServer) exec(t *testing.T, stmts ...string) {
	t.Helper()
	for _, stmt := range stmts {
		_, err := s.backend.ExecContext(t.Context(), stmt)
		require.NoError(t, err, stmt)
	}
}

func (s *sqliteServer) serve(w http.ResponseWriter, r *http.Request) {
	s.requests.Add(1)
	var stmts [][]any
	if err := json.NewDecoder(r.Body).Decode(&stmts); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	results := make([]any, len(stmts), len(stmts)+1)
	for i, stmt := range stmts {
		results[i] = s.query(r.Context(), stmt[0].(string), stmt[1:])
		if msg, ok := results[i].(requestErr); ok {
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}, "error": msg})
			return
		}
	}
	if s.changeResults != nil {
		results = s.changeResults(results)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
}

// query returns the result of query in the format of rqlite's API.
func (s *sqliteServer) query(ctx context.Context, query string, args []any) any {
	if s.beforeQuery != nil {
		if result := s.beforeQuery(query); result != nil {
			return result
		}
	}
	rows, err := s.backend.QueryContext(ctx, query, args...)
	if err != nil {
		return s.errResult(err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		return s.errResult(err)
	}

	types, values := make([]string, len(cols)), [][]any{}
	for rows.Next() {
		row, dests := make([]any, len(cols)), make([]any, len(cols))
		for i := range row {
			dests[i] = &row[i]
		}
		if err = rows.Scan(dests...); err != nil {
			return s.errResult(err)
		}
		for i, val := range row {
			switch val := val.(type) {
			case []byte:
				row[i], types[i] = string(val), "text"
			case string:
				types[i] = "text"
			case int64:
				types[i] = "integer"
			}
		}
		values = append(values, row)
	}
	if err = rows.Err(); err != nil {
		return s.errResult(err)
	}
	return map[string]any{"columns": cols, "types": types, "values": values}
}

// errResult returns the result for a query that failed with err.
func (s *sqliteServer) errResult(err error) any {
	var sqliteErr sqlite3.Error
	if s.noCodes || !errors.As(err, &sqliteErr) {
		return map[string]any{"error": err.Error()}
	}
	return codedErrResult(err.Error(), int(sqliteErr.Code), int(sqliteErr.ExtendedCode))
}

// requestErr is an error that rqlite returns for the whole request.
type requestErr string

func codedErrResult(msg string, code, extendedCode int) any {
	if code == 11 && extendedCode == 11 {
		// SQLite ends the transaction, so rqlite can't commit it.
		return requestErr("database disk image is malformed")
	}
	return map[string]any{"error": msg, "error_v2": map[string]any{
		"message": msg, "sqlite": map[string]any{"code": code, "extended_code": extendedCode},
	}}
}

// unreadableStmts creates a database that has views and a virtual table that can't
// be read, among others that can.
var unreadableStmts = []string{
	`CREATE TABLE actor (id INTEGER PRIMARY KEY, name TEXT)`,
	`INSERT INTO actor VALUES (1, 'a'), (2, 'b'), (3, 'c')`,
	`CREATE TABLE film (id INTEGER PRIMARY KEY, actor_id INTEGER REFERENCES actor)`,
	`CREATE VIEW a_ok AS SELECT id FROM actor`,
	// Its table is missing.
	`CREATE VIEW b_missing AS SELECT * FROM gone`,
	`CREATE TRIGGER b_trg INSTEAD OF INSERT ON b_missing BEGIN DELETE FROM actor; END`,
	// It reads a view that can't be read.
	`CREATE VIEW c_nested AS SELECT * FROM b_missing`,
	`CREATE VIEW d_func AS SELECT no_such_func(id) AS x FROM actor`,
	// SQLite knows its columns, but it can't be opened.
	`CREATE VIEW e_cols(a, b) AS SELECT id FROM actor`,
	// It can be opened, but reading its rows fails.
	`CREATE VIEW f_limit AS SELECT id FROM actor LIMIT 'x'`,
	// The module doesn't exist.
	`PRAGMA writable_schema = ON`,
	`INSERT INTO sqlite_master (type, name, tbl_name, rootpage, sql)
VALUES ('table', 'g_vtab', 'g_vtab', 0, 'CREATE VIRTUAL TABLE g_vtab USING no_such_mod(a)')`,
	`PRAGMA writable_schema = RESET`,
	`CREATE VIRTUAL TABLE h_rtree USING rtree(id, x0, x1)`,
	// Each foreign key has no target column.
	`CREATE TABLE i_child (a REFERENCES b_missing, b REFERENCES g_vtab)`,
	`CREATE VIEW z_ok AS SELECT id, name FROM actor`,
}

// wantUnreadable has the error for each table of [unreadableStmts] that can't be
// read.
var wantUnreadable = map[string]string{
	"b_missing": "no such table: main.gone",
	"c_nested":  "no such table: main.gone",
	"d_func":    "no such function: no_such_func",
	"e_cols":    "expected 2 columns for 'e_cols' but got 1",
	"f_limit":   "datatype mismatch",
	"g_vtab":    "no such module: no_such_mod",
}

// requireUnreadable verifies that tblMeta has only what's known about a table that
// can't be read.
func requireUnreadable(t *testing.T, tblMeta *metadata.Table, wantErr string) {
	t.Helper()
	require.Equal(t, wantErr, tblMeta.Error)
	require.Empty(t, tblMeta.Columns)
	require.Equal(t, int64(-1), tblMeta.RowCount)
	require.Equal(t, "main."+tblMeta.Name, tblMeta.FQName)
	if tblMeta.Name == "g_vtab" {
		require.Equal(t, sqlz.TableTypeVirtual, tblMeta.TableType)
		require.Equal(t, "table", tblMeta.DBTableType)
		require.Equal(t, "CREATE VIRTUAL TABLE g_vtab USING no_such_mod(a)", tblMeta.Definition)
		require.Empty(t, tblMeta.ViewDefinition)
		return
	}
	require.Equal(t, sqlz.TableTypeView, tblMeta.TableType)
	require.Equal(t, "view", tblMeta.DBTableType)
	require.Contains(t, tblMeta.Definition, "CREATE VIEW "+tblMeta.Name)
	require.Equal(t, tblMeta.Definition, tblMeta.ViewDefinition)
}

func tableNames(tblMetas []*metadata.Table) []string {
	names := make([]string, len(tblMetas))
	for i := range tblMetas {
		names[i] = tblMetas[i].Name
	}
	return names
}

// TestMetadata_Unreadable verifies that a view or virtual table that can't be read
// has the reason in its metadata, and that the other tables are complete.
func TestMetadata_Unreadable(t *testing.T) {
	for _, counts := range []driver.RowCounts{driver.WithRowCounts, driver.NoRowCounts} {
		t.Run(fmt.Sprint("counts=", counts), func(t *testing.T) {
			s := newSQLiteServer(t, unreadableStmts...)
			all, err := getAllTableMetadata(t.Context(), s.db, "main", counts)
			require.NoError(t, err)

			names := tableNames(all)
			require.True(t, slices.IsSorted(names), names)
			for _, name := range []string{"a_ok", "actor", "film", "h_rtree", "i_child", "z_ok"} {
				require.Contains(t, names, name)
			}

			for _, tblMeta := range all {
				single, err := getTableMetadata(t.Context(), s.db, tblMeta.Name, counts)
				require.NoError(t, err, tblMeta.Name)

				wantErr, unreadable := wantUnreadable[tblMeta.Name]
				if tblMeta.Name == "f_limit" && counts == driver.NoRowCounts {
					// It fails only when its rows are read.
					unreadable = false
				}
				if unreadable {
					requireUnreadable(t, tblMeta, wantErr)
					requireUnreadable(t, single, wantErr)
				} else {
					require.Empty(t, tblMeta.Error, tblMeta.Name)
					require.Empty(t, single.Error, tblMeta.Name)
					require.NotEmpty(t, tblMeta.Columns, tblMeta.Name)
				}
				require.Equal(t, tblMeta.Triggers, single.Triggers, tblMeta.Name)
				switch {
				case tblMeta.Name == "b_missing":
					require.Len(t, tblMeta.Triggers, 1)
					require.Equal(t, "b_trg", tblMeta.Triggers[0].Name)
				case tblMeta.Name == "film":
					require.Len(t, tblMeta.FK.Outgoing, 1)
				case tblMeta.Name == "i_child":
					require.Len(t, tblMeta.FK.Outgoing, 2)
				case tblMeta.Name == "z_ok" && counts == driver.WithRowCounts:
					require.Equal(t, int64(3), tblMeta.RowCount)
					require.Len(t, tblMeta.Columns, 2)
				}
			}
			for name := range wantUnreadable {
				require.Contains(t, names, name)
			}
		})
	}
}

// TestMetadata_Unreadable_Damaged tests a virtual table whose data is damaged, and a
// view that reads it. SQLite's error for reading their columns doesn't say that it's
// about a virtual table.
func TestMetadata_Unreadable_Damaged(t *testing.T) {
	s := newSQLiteServer(t,
		`CREATE TABLE actor (id)`,
		`CREATE VIRTUAL TABLE bad USING rtree(id, x0, x1)`,
		`CREATE VIEW bad_vw AS SELECT * FROM bad`,
		`DELETE FROM bad_node`,
	)
	for _, counts := range []driver.RowCounts{driver.WithRowCounts, driver.NoRowCounts} {
		all, err := getAllTableMetadata(t.Context(), s.db, "main", counts)
		require.NoError(t, err)
		require.Equal(t, []string{"actor", "bad", "bad_node", "bad_parent", "bad_rowid", "bad_vw"}, tableNames(all))
		for _, tblMeta := range all {
			single, err := getTableMetadata(t.Context(), s.db, tblMeta.Name, counts)
			require.NoError(t, err)
			// SQLite's message for the same table can differ from one query to the next.
			if tblMeta.Name == "bad" || tblMeta.Name == "bad_vw" {
				require.NotEmpty(t, tblMeta.Error, tblMeta.Name)
				require.NotEmpty(t, single.Error, tblMeta.Name)
				require.Equal(t, int64(-1), tblMeta.RowCount)
			} else {
				require.Empty(t, tblMeta.Error, tblMeta.Name)
				require.Empty(t, single.Error, tblMeta.Name)
			}
		}
	}
}

// TestIsUnreadableErr tests which statement errors mean that one table can't be read.
func TestIsUnreadableErr(t *testing.T) {
	type codes = gorqlite.SQLiteErrorCodes
	testCases := []struct {
		codes *codes
		msg   string
		want  bool
	}{
		{msg: "no such table: main.gone", codes: &codes{Code: 1, ExtendedCode: 1}, want: true},
		// The schema changed while the server ran the query.
		{msg: "no such table: main.gone", codes: &codes{Code: 17, ExtendedCode: 17}, want: true},
		{msg: "database schema has changed", codes: &codes{Code: 17, ExtendedCode: 17}},
		{msg: "string or blob too big", codes: &codes{Code: 18, ExtendedCode: 18}, want: true},
		{msg: "datatype mismatch", codes: &codes{Code: 20, ExtendedCode: 20}, want: true},
		{msg: "column index out of range", codes: &codes{Code: 25, ExtendedCode: 25}, want: true},
		{msg: "database disk image is malformed", codes: &codes{Code: 11, ExtendedCode: 267}, want: true},
		{msg: "database disk image is malformed", codes: &codes{Code: 11, ExtendedCode: 11}},
		{msg: "database is locked", codes: &codes{Code: 5, ExtendedCode: 5}},
		{msg: "disk I/O error", codes: &codes{Code: 10, ExtendedCode: 10}},
		// A view reads a pragma that the server refuses.
		{msg: "not authorized", codes: &codes{Code: 23, ExtendedCode: 23}, want: true},
		// Without codes, as from an old server, or for an error that isn't SQLite's.
		{msg: "no such module: fts4", want: true},
		{msg: "query timeout"},
	}
	for _, tc := range testCases {
		err := errw(gorqlite.StatementErrors{&gorqlite.StatementError{Message: tc.msg, SQLite: tc.codes}})
		require.Equal(t, tc.want, isUnreadableErr(err), "%s: %+v", tc.msg, tc.codes)
		// When reading the columns of all tables, the plain code for a corrupt database
		// can also be about one table.
		wantMayBe := tc.want || (tc.codes != nil && tc.codes.Code == 11)
		require.Equal(t, wantMayBe, mayBeUnopenable(err), "%s: %+v", tc.msg, tc.codes)
	}
	require.False(t, isUnreadableErr(nil))
	require.False(t, mayBeUnopenable(nil))
	require.False(t, isUnreadableErr(errz.New("no such table: main.gone")))
}

// TestMetadata_Unreadable_NoCodes tests a server that's too old to return SQLite's
// error codes.
func TestMetadata_Unreadable_NoCodes(t *testing.T) {
	s := newSQLiteServer(t, `CREATE TABLE actor (id)`, `CREATE VIEW vw AS SELECT * FROM gone`)
	s.noCodes = true
	all, err := getAllTableMetadata(t.Context(), s.db, "main", driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, []string{"actor", "vw"}, tableNames(all))
	requireUnreadable(t, all[1], "no such table: main.gone")
}

// TestMetadata_Unreadable_ForeignKey verifies that the metadata of a view that can't
// be read has the foreign keys that reference it, if its name is given in another
// case.
func TestMetadata_Unreadable_ForeignKey(t *testing.T) {
	s := newSQLiteServer(t, `CREATE TABLE child (a REFERENCES vw)`, `CREATE VIEW vw AS SELECT * FROM gone`)
	tblMeta, err := getTableMetadata(t.Context(), s.db, "VW", driver.WithRowCounts)
	require.NoError(t, err)
	requireUnreadable(t, tblMeta, "no such table: main.gone")
	require.NotNil(t, tblMeta.FK)
	require.Len(t, tblMeta.FK.Incoming, 1)
	require.Equal(t, "child", tblMeta.FK.Incoming[0].Table)
}

// TestMetadata_Unreadable_ForeignKeyCase verifies that a source's metadata links a
// foreign key to a view that can't be read, if the foreign key gives its name in
// another case.
func TestMetadata_Unreadable_ForeignKeyCase(t *testing.T) {
	s := newSQLiteServer(t, `CREATE TABLE child (a REFERENCES vw)`, `CREATE VIEW Vw AS SELECT * FROM gone`)
	md, err := getSourceMetadata(t.Context(), &source.Source{Handle: "@rq"}, s.db, false, driver.WithRowCounts)
	require.NoError(t, err)
	view := md.Table("Vw")
	require.NotNil(t, view)
	requireUnreadable(t, view, "no such table: main.gone")
	require.NotNil(t, view.FK)
	require.Len(t, view.FK.Incoming, 1)
	require.Equal(t, "child", view.FK.Incoming[0].Table)
	require.Equal(t, "Vw", view.FK.Incoming[0].RefTable)
}

// TestMetadata_Unreadable_OtherErrors verifies that an error that isn't about one
// table still fails, wherever it happens.
func TestMetadata_Unreadable_OtherErrors(t *testing.T) {
	for _, substr := range []string{
		"FROM sqlite_master AS m JOIN pragma_table_xinfo", // Columns.
		"CASE WHEN 0", // Opening.
		"COUNT(*)",
	} {
		for msg, errResult := range map[string]any{
			"disk I/O error":                   codedErrResult("disk I/O error", 10, 10),
			"database is locked":               codedErrResult("database is locked", 5, 5),
			"database disk image is malformed": codedErrResult("database disk image is malformed", 11, 11),
			"query timeout":                    map[string]any{"error": "query timeout"},
		} {
			t.Run(substr+"/"+msg, func(t *testing.T) {
				s := newSQLiteServer(t, unreadableStmts...)
				s.beforeQuery = func(query string) any {
					if strings.Contains(query, substr) {
						return errResult
					}
					return nil
				}
				_, err := getAllTableMetadata(t.Context(), s.db, "main", driver.WithRowCounts)
				require.ErrorContains(t, err, msg)
				if substr == "COUNT(*)" {
					_, err = getTableMetadata(t.Context(), s.db, "a_ok", driver.WithRowCounts)
					require.ErrorContains(t, err, msg)
				}
			})
		}
	}
}

// TestMetadata_Unreadable_OrdinaryTable verifies that if an ordinary table can't be
// read, it fails, even with an error that would be expected for a view.
func TestMetadata_Unreadable_OrdinaryTable(t *testing.T) {
	s := newSQLiteServer(t, `CREATE TABLE actor (id)`, `CREATE VIEW vw AS SELECT * FROM actor`)
	s.beforeQuery = func(query string) any {
		if strings.Contains(query, `COUNT(*) FROM "actor"`) {
			return codedErrResult("SQL logic error", 1, 1)
		}
		return nil
	}
	_, err := getAllTableMetadata(t.Context(), s.db, "main", driver.WithRowCounts)
	require.ErrorContains(t, err, "SQL logic error")
	_, err = getTableMetadata(t.Context(), s.db, "actor", driver.WithRowCounts)
	require.ErrorContains(t, err, "SQL logic error")
}

// TestGetTblRowCounts_WrongResultCount verifies that there's an error, and not a
// panic or a wrong count, if the server doesn't return a result for each query.
func TestGetTblRowCounts_WrongResultCount(t *testing.T) {
	s := newSQLiteServer(t, `CREATE TABLE a (id)`, `CREATE TABLE b (id)`)
	for name, changeResults := range map[string]func([]any) []any{
		"none":     func([]any) []any { return []any{} },
		"too few":  func(results []any) []any { return results[:1] },
		"too many": func(results []any) []any { return append(results, results[0]) },
	} {
		t.Run(name, func(t *testing.T) {
			s.changeResults = changeResults
			_, err := getTblRowCounts(t.Context(), s.db, []string{"a", "b"})
			require.ErrorContains(t, err, "expected 2 results")
		})
	}
}

// TestMetadata_Unreadable_MissingTable verifies that there's still an error for a
// table that doesn't exist.
func TestMetadata_Unreadable_MissingTable(t *testing.T) {
	s := newSQLiteServer(t, unreadableStmts...)
	for _, counts := range []driver.RowCounts{driver.WithRowCounts, driver.NoRowCounts} {
		_, err := getTableMetadata(t.Context(), s.db, "gone", counts)
		require.True(t, errz.Has[*driver.NotExistError](err), err)
	}
}

// TestMetadata_Unreadable_ConcurrentDDL tests tables that change between the
// queries for the metadata of all tables.
func TestMetadata_Unreadable_ConcurrentDDL(t *testing.T) {
	testCases := map[string]struct {
		want map[string]string // Table name to error.
		ddl  string            // Runs before the rows are counted.
	}{
		"table dropped before count": {
			ddl:  `DROP TABLE other`,
			want: map[string]string{"actor": "", "vw": ""},
		},
		"view dropped before count": {
			ddl:  `DROP VIEW vw`,
			want: map[string]string{"actor": "", "other": ""},
		},
		"view broken before count": {
			ddl:  `DROP TABLE actor`,
			want: map[string]string{"other": "", "vw": "no such table: main.actor"},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			s := newSQLiteServer(t, `CREATE TABLE actor (id)`, `CREATE TABLE other (id)`,
				`CREATE VIEW vw AS SELECT * FROM actor`)
			done := false
			s.beforeQuery = func(query string) any {
				if !done && strings.Contains(query, "COUNT(*)") {
					done = true
					s.exec(t, tc.ddl)
				}
				return nil
			}
			all, err := getAllTableMetadata(t.Context(), s.db, "main", driver.WithRowCounts)
			require.NoError(t, err)
			require.True(t, done)
			got := map[string]string{}
			for _, tblMeta := range all {
				got[tblMeta.Name] = tblMeta.Error
			}
			require.Equal(t, tc.want, got)
		})
	}

	t.Run("view broken after the check", func(t *testing.T) {
		s := newSQLiteServer(t, `CREATE TABLE actor (id)`, `CREATE TABLE other (id)`,
			`CREATE VIEW broken AS SELECT * FROM gone`, `CREATE VIEW vw AS SELECT * FROM actor`)
		scans := 0
		s.beforeQuery = func(query string) any {
			if strings.Contains(query, "FROM sqlite_master AS m JOIN pragma_table_xinfo") {
				if scans++; scans == 2 {
					s.exec(t, `DROP TABLE actor`)
				}
			}
			return nil
		}
		all, err := getAllTableMetadata(t.Context(), s.db, "main", driver.WithRowCounts)
		require.NoError(t, err)
		require.Equal(t, []string{"broken", "other", "vw"}, tableNames(all))
		require.Equal(t, "no such table: main.actor", all[2].Error)
	})
}

// TestMetadata_Unreadable_NotAuthorized tests a view that reads a pragma that the
// server refuses, as rqlite does from v10.11.2. If the server refuses a pragma that
// the driver itself needs, that's still an error.
func TestMetadata_Unreadable_NotAuthorized(t *testing.T) {
	s := newSQLiteServer(t, `CREATE TABLE actor (id)`, `CREATE VIEW vw AS SELECT * FROM pragma_cache_size`)
	refuse := func(substrs ...string) {
		s.beforeQuery = func(query string) any {
			for _, substr := range substrs {
				if strings.Contains(query, substr) {
					return codedErrResult("not authorized", 23, 23)
				}
			}
			return nil
		}
	}

	refuse(`FROM "vw"`)
	for _, counts := range []driver.RowCounts{driver.WithRowCounts, driver.NoRowCounts} {
		all, err := getAllTableMetadata(t.Context(), s.db, "main", counts)
		require.NoError(t, err)
		require.Equal(t, []string{"actor", "vw"}, tableNames(all))
		require.Empty(t, all[0].Error)
		requireUnreadable(t, all[1], "not authorized")
		single, err := getTableMetadata(t.Context(), s.db, "vw", counts)
		require.NoError(t, err)
		requireUnreadable(t, single, "not authorized")
	}

	refuse("pragma_table_xinfo")
	_, err := getAllTableMetadata(t.Context(), s.db, "main", driver.WithRowCounts)
	require.ErrorContains(t, err, "not authorized")
}

// TestMetadata_Unreadable_Requests verifies that the number of requests doesn't
// grow with the number of views, whether or not they can be read, and that the rows
// of each table are counted only once.
func TestMetadata_Unreadable_Requests(t *testing.T) {
	requests := func(counts driver.RowCounts, views int, viewQuery string) int64 {
		s := newSQLiteServer(t, `CREATE TABLE actor (id)`)
		for i := range views {
			s.exec(t, fmt.Sprintf(`CREATE VIEW v%d AS %s`, i, viewQuery))
		}
		counted := 0
		s.beforeQuery = func(query string) any {
			counted += strings.Count(query, "COUNT(*)")
			return nil
		}
		all, err := getAllTableMetadata(t.Context(), s.db, "main", counts)
		require.NoError(t, err)
		require.Len(t, all, 1+views)
		require.LessOrEqual(t, counted, 1+views)
		return s.requests.Load()
	}

	const ok = `SELECT * FROM actor`
	none := requests(driver.WithRowCounts, 0, ok)
	require.Equal(t, none, requests(driver.WithRowCounts, 400, ok))

	// Without counts, there's no request for those, but one to open the views.
	require.Equal(t, none-1, requests(driver.NoRowCounts, 0, ok))
	require.Equal(t, none, requests(driver.NoRowCounts, 400, ok))

	// There's one more request to check that the views still exist. If they can't be
	// opened, there are three more: to list them, to open them, and to read the
	// columns of the other tables.
	require.Equal(t, none+1, requests(driver.WithRowCounts, 400, `SELECT * FROM actor LIMIT 'x'`))
	require.Equal(t, none+4, requests(driver.WithRowCounts, 400, `SELECT * FROM gone`))
}

// TestMetadata_Unreadable_OneConnection verifies that reading the metadata needs
// only one connection at a time, and returns it to the pool.
func TestMetadata_Unreadable_OneConnection(t *testing.T) {
	s := newSQLiteServer(t, unreadableStmts...)
	s.db.SetMaxOpenConns(1)
	// Without a timeout, waiting for a second connection would never end.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, counts := range []driver.RowCounts{driver.WithRowCounts, driver.NoRowCounts} {
		_, err := getAllTableMetadata(ctx, s.db, "main", counts)
		require.NoError(t, err)
		require.Zero(t, s.db.Stats().InUse)
		_, err = getTableMetadata(ctx, s.db, "b_missing", counts)
		require.NoError(t, err)
		require.Zero(t, s.db.Stats().InUse)
	}
}

// TestTableMetadata_ViewForeignKeys verifies that the metadata of a view or virtual
// table has the foreign keys that reference it, and that they're the same whether
// it's read by name or with the whole source.
func TestTableMetadata_ViewForeignKeys(t *testing.T) {
	s := newSQLiteServer(t,
		`CREATE TABLE actor (id INTEGER PRIMARY KEY)`,
		`CREATE VIEW vw AS SELECT id FROM actor`,
		`CREATE VIEW lonely AS SELECT id FROM actor`,
		`CREATE VIRTUAL TABLE vt USING rtree(id, x0, x1)`,
		// The names are in another letter case, and some have no target column.
		`CREATE TABLE child2 (a REFERENCES VW (id) ON DELETE CASCADE, b REFERENCES vt)`,
		`CREATE TABLE child1 (a REFERENCES vw, b REFERENCES VT (id))`,
		// SQL can quote or escape these names in several ways.
		`CREATE VIEW "it's ""v""" AS SELECT id FROM actor`,
		`CREATE VIEW [a b] AS SELECT id FROM actor`,
		`CREATE TABLE child3 (a REFERENCES 'it''s "v"' (id), b REFERENCES "A B" (id))`,
	)

	all, err := getAllTableMetadata(t.Context(), s.db, "main", driver.WithRowCounts)
	require.NoError(t, err)
	src := &metadata.Source{Tables: all}
	metadata.LinkForeignKeys(nil, src)

	for name, want := range map[string][]string{
		"vw":       {"child1.a", "child2.a"},
		"vt":       {"child1.b", "child2.b"},
		`it's "v"`: {"child3.a"},
		"a b":      {"child3.b"},
		"lonely":   nil,
	} {
		t.Run(name, func(t *testing.T) {
			bulk := src.Table(name)
			require.NotNil(t, bulk)
			for _, counts := range []driver.RowCounts{driver.WithRowCounts, driver.NoRowCounts} {
				single, err := getTableMetadata(t.Context(), s.db, strings.ToUpper(name), counts)
				require.NoError(t, err)
				require.Empty(t, single.Error)
				if want == nil {
					require.Nil(t, single.FK)
					require.Nil(t, bulk.FK)
					continue
				}
				require.NotNil(t, single.FK)
				require.Empty(t, single.FK.Outgoing)
				var got []string
				for _, fk := range single.FK.Incoming {
					require.Equal(t, name, fk.RefTable)
					got = append(got, fk.Table+"."+strings.Join(fk.Columns, ","))
				}
				require.Equal(t, want, got)
				require.Equal(t, bulk.FK, single.FK)
			}
		})
	}
}

// TestTableMetadata_ViewForeignKeys_Queries verifies that inspecting a view by name
// runs a query to read the foreign keys that reference it only if there are any. Each
// query slows down "sq diff" for a source with many views.
func TestTableMetadata_ViewForeignKeys_Queries(t *testing.T) {
	s := newSQLiteServer(t,
		`CREATE TABLE actor (id INTEGER PRIMARY KEY)`,
		`CREATE VIEW lonely AS SELECT id FROM actor`,
		`CREATE VIEW vw AS SELECT id FROM actor`,
		// The SQL has the name "lonely", but no foreign key references that view.
		`CREATE TABLE child (lonely REFERENCES actor, b REFERENCES VW (id))`,
	)
	count := 0
	s.beforeQuery = func(query string) any {
		if strings.Contains(query, "fkl.on_update") {
			count++
		}
		return nil
	}
	for name, want := range map[string]int{"lonely": 0, "vw": 1} {
		count = 0
		_, err := getTableMetadata(t.Context(), s.db, name, driver.WithRowCounts)
		require.NoError(t, err)
		require.Equal(t, want, count, name)
	}
}

// TestMetadata_TriggerWithViewName verifies that a view that has the same name as a
// trigger is described as a view.
func TestMetadata_TriggerWithViewName(t *testing.T) {
	s := newSQLiteServer(t, `CREATE TABLE actor (id)`,
		`CREATE TRIGGER vw AFTER INSERT ON actor BEGIN DELETE FROM actor; END`,
		`CREATE VIEW vw AS SELECT id FROM actor`)
	all, err := getAllTableMetadata(t.Context(), s.db, "main", driver.WithRowCounts)
	require.NoError(t, err)
	require.Equal(t, []string{"actor", "vw"}, tableNames(all))
	require.Equal(t, sqlz.TableTypeView, all[1].TableType)
	require.Equal(t, `CREATE VIEW vw AS SELECT id FROM actor`, all[1].ViewDefinition)
	require.Len(t, all[1].Columns, 1)
}

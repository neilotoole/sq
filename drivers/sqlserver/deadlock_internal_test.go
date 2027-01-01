package sqlserver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	sqdriver "github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// TestCatalogListings_RetryDeadlock checks that each catalog listing
// retries a query chosen as a deadlock victim (error 1205), whether the
// error comes when the query runs or while its rows are read, and doesn't
// retry another error. Under parallel test DDL, ListTableNames failed this
// way while reading rows (#1018).
func TestCatalogListings_RetryDeadlock(t *testing.T) {
	d := &driveri{}
	listings := []struct {
		list   func(ctx context.Context, db sqlz.DB) (any, error)
		want   any
		name   string
		failOn string
	}{
		{
			name: "ListTableNames",
			list: func(ctx context.Context, db sqlz.DB) (any, error) {
				return d.ListTableNames(ctx, db, "dbo", true, false)
			},
			want: []string{"actor", "film"},
		},
		{
			name: "ListSchemas",
			list: func(ctx context.Context, db sqlz.DB) (any, error) { return d.ListSchemas(ctx, db) },
			want: []string{"dbo", "sales"},
		},
		{
			name: "ListSchemaMetadata",
			list: func(ctx context.Context, db sqlz.DB) (any, error) { return d.ListSchemaMetadata(ctx, db) },
			want: []*metadata.Schema{
				{Name: "dbo", Catalog: "sakila", Owner: "dbo"},
				{Name: "sales", Catalog: "sakila", Owner: "dbo"},
			},
		},
		{
			name: "ListCatalogs",
			list: func(ctx context.Context, db sqlz.DB) (any, error) { return d.ListCatalogs(ctx, db) },
			want: []string{"sakila", "master", "model"},
		},
		{
			// The deadlocks hit the second query, not SELECT DB_NAME().
			name:   "ListCatalogs_databases",
			list:   func(ctx context.Context, db sqlz.DB) (any, error) { return d.ListCatalogs(ctx, db) },
			want:   []string{"sakila", "master", "model"},
			failOn: "FROM sys.databases",
		},
		{
			// getSourceMetadata lists its tables with getAllTablesRetry.
			name: "getAllTablesRetry",
			list: func(ctx context.Context, db sqlz.DB) (any, error) {
				names, types, err := getAllTablesRetry(ctx, db, "dbo")
				return [2][]string{names, types}, err
			},
			want: [2][]string{{"actor", "film_list"}, {"BASE TABLE", "VIEW"}},
		},
	}

	for _, l := range listings {
		for _, atNext := range []bool{false, true} {
			name := l.name + "/at_query"
			if atNext {
				name = l.name + "/at_rows"
			}
			t.Run(name, func(t *testing.T) {
				fake := &fakeCatalogDB{
					fails: 2, atNext: atNext, failOn: l.failOn,
					failErr: mssql.Error{Number: errCodeDeadlockVictim},
				}
				got, err := l.list(context.Background(), fake.open(t))
				require.NoError(t, err)
				require.Equal(t, l.want, got)
				require.Zero(t, fake.fails, "both deadlocks were retried")
			})
		}

		t.Run(l.name+"/other_error", func(t *testing.T) {
			fake := &fakeCatalogDB{fails: 2, failOn: l.failOn, failErr: mssql.Error{Number: errCodeBadObject}}
			_, err := l.list(context.Background(), fake.open(t))
			require.Error(t, err)
			require.False(t, isErrDeadlockVictim(err))
			require.Equal(t, fake.failedAt, fake.queries, "an error other than 1205 isn't retried")
			require.Equal(t, 1, fake.fails, "only one error was injected")
		})
	}
}

// TestGripTableMetadata_RetryDeadlock checks that grip.TableMetadata retries
// its table lookup together with the per-table load, when either is chosen
// as a deadlock victim (error 1205). The fake has no rows for sp_spaceused,
// the first per-table query, so TableMetadata fails there once nothing is
// left to retry.
func TestGripTableMetadata_RetryDeadlock(t *testing.T) {
	const lookup, load = fakeLookupKey, "sp_spaceused"
	testCases := []struct {
		name   string
		failOn string
		want   []string // A key of each query, in order.
		fails  int
		atNext bool
	}{
		// Two failed lookups, a lookup that works, then sp_spaceused.
		{name: "lookup/at_query", failOn: lookup, fails: 2, want: []string{lookup, lookup, lookup, load}},
		{
			name: "lookup/at_rows", failOn: lookup, fails: 2, atNext: true,
			want: []string{lookup, lookup, lookup, load},
		},
		// A lookup, a failed sp_spaceused, then the lookup again and
		// sp_spaceused.
		{name: "load/at_query", failOn: load, fails: 1, want: []string{lookup, load, lookup, load}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeCatalogDB{
				fails: tc.fails, atNext: tc.atNext, failOn: tc.failOn,
				failErr: mssql.Error{Number: errCodeDeadlockVictim},
			}
			g := &grip{db: fake.open(t), src: &source.Source{Handle: "@ms"}, drvr: &driveri{}}
			_, err := g.TableMetadata(context.Background(), "actor", sqdriver.MetadataOpts{})
			require.Error(t, err)
			require.False(t, isErrDeadlockVictim(err))
			require.ErrorContains(t, err, "no rows for query: sp_spaceused")
			require.Zero(t, fake.fails, "every deadlock was retried")
			require.Len(t, fake.log, len(tc.want))
			for i, key := range tc.want {
				require.Contains(t, fake.log[i], key, "query %d", i)
			}
		})
	}
}

// TestGripTableMetadata_NotFoundNotRetried checks that grip.TableMetadata
// doesn't retry a lookup that finds no table: it confirms the table is
// missing, with a query that fails with error 208, and returns a
// NotExistError after one lookup.
func TestGripTableMetadata_NotFoundNotRetried(t *testing.T) {
	fake := &fakeCatalogDB{
		noRowsFor: fakeLookupKey,
		fails:     1, failOn: "WHERE 1=0",
		failErr: mssql.Error{Number: errCodeBadObject},
	}
	g := &grip{db: fake.open(t), src: &source.Source{Handle: "@ms"}, drvr: &driveri{}}
	_, err := g.TableMetadata(context.Background(), "actor", sqdriver.MetadataOpts{})
	require.Error(t, err)
	require.True(t, errz.Has[*sqdriver.NotExistError](err))
	require.ErrorContains(t, err, "table {actor} not found", "the lookup's error, not the query's")
	require.Zero(t, fake.fails, "the existence query ran")
	require.Equal(t, 2, fake.queries, "one lookup, then the existence query")
}

func TestGripTableMetadata_Schema(t *testing.T) {
	for _, tc := range []struct{ name, schema, qualified string }{
		{"default", "", "[dbo].[actor]"},
		{"override", "sales.eu]", "[sales.eu]]].[actor]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeCatalogDB{}
			g := &grip{db: fake.open(t), src: &source.Source{Handle: "@ms", Schema: tc.schema}, drvr: &driveri{}}
			_, err := g.TableMetadata(t.Context(), "actor", sqdriver.MetadataOpts{})
			// The fake stops at the first per-table query.
			require.ErrorContains(t, err, "no rows for query: sp_spaceused")
			require.Len(t, fake.log, 2)
			if tc.schema == "" {
				require.Contains(t, fake.log[0], "TABLE_SCHEMA = OBJECT_SCHEMA_NAME(OBJECT_ID(QUOTENAME(@p1)))")
			} else {
				require.Contains(t, fake.log[0], "TABLE_SCHEMA = @p2")
				require.Len(t, fake.args[0], 2)
				require.Equal(t, tc.schema, fake.args[0][1].Value)
			}
			require.Len(t, fake.args[1], 1)
			require.Equal(t, tc.qualified, fake.args[1][0].Value)
		})
	}
}

// TestDoRetryDeadlock_ContextErrStack checks that doRetryDeadlock returns a
// context error with a stack trace: retry.Do returns it unwrapped.
func TestDoRetryDeadlock_ContextErrStack(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := doRetryDeadlock(ctx, func() error { return nil })
	require.ErrorIs(t, err, context.Canceled)
	require.NotEmpty(t, errz.Stacks(err))
}

// fakeCatalogDB is a database/sql connector for the deadlock retry tests.
// Its first fails queries whose text contains failOn (any query, if failOn is
// empty) fail with failErr, when they run or, if atNext is true, while their
// rows are read: after the first row, or at the first row of a single-row
// result. A lookup returns a table in the requested schema or dbo. Other
// queries use the first matching entry in fakeCatalogRows. A query matching
// noRowsFor always returns no rows. failedAt records the query number of the
// last injected failure. log and args record all queries and their arguments.
type fakeCatalogDB struct {
	failErr        error
	failOn         string
	noRowsFor      string
	log            []string
	args           [][]driver.NamedValue
	objectIDs      []sql.NullInt64
	objectIDIdx    int
	tableName      string
	cannedMetadata bool
	mu             sync.Mutex
	fails          int
	queries        int
	failedAt       int
	atNext         bool
}

// fakeLookupKey identifies grip.TableMetadata's table lookup.
const fakeLookupKey = "SELECT TABLE_CATALOG, TABLE_SCHEMA, TABLE_TYPE"

// fakeCatalogRows holds each catalog query's result, keyed by text that
// identifies the query, most specific first.
var fakeCatalogRows = []struct {
	key  string
	rows [][]driver.Value
}{
	{"FROM sys.databases", [][]driver.Value{{"master"}, {"model"}}},
	{"SELECT DB_NAME()", [][]driver.Value{{"sakila"}}},
	{"FROM sys.schemas", [][]driver.Value{{"dbo"}, {"sales"}}},
	{"information_schema.schemata", [][]driver.Value{{"dbo", "sakila", "dbo"}, {"sales", "sakila", "dbo"}}},
	{"SELECT TABLE_NAME, TABLE_TYPE", [][]driver.Value{{"actor", "BASE TABLE"}, {"film_list", "VIEW"}}},
	{"SELECT TABLE_NAME FROM", [][]driver.Value{{"actor"}, {"film"}}},
}

func (f *fakeCatalogDB) open(t *testing.T) *sql.DB {
	t.Helper()
	db := sql.OpenDB(f)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db
}

// Connect implements driver.Connector.
func (f *fakeCatalogDB) Connect(context.Context) (driver.Conn, error) {
	return &fakeCatalogConn{db: f}, nil
}

// Driver implements driver.Connector.
func (f *fakeCatalogDB) Driver() driver.Driver { return fakeCatalogDriver{} }

type fakeCatalogDriver struct{}

// Open implements driver.Driver.
func (fakeCatalogDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("fakeCatalogDriver: open with the connector")
}

type fakeCatalogConn struct {
	db *fakeCatalogDB
}

// Prepare implements driver.Conn.
func (c *fakeCatalogConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("fakeCatalogConn: Prepare isn't supported")
}

// Close implements driver.Conn.
func (c *fakeCatalogConn) Close() error { return nil }

// Begin implements driver.Conn.
func (c *fakeCatalogConn) Begin() (driver.Tx, error) {
	return nil, errors.New("fakeCatalogConn: Begin isn't supported")
}

// QueryContext implements driver.QueryerContext.
func (c *fakeCatalogConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	f := c.db
	f.mu.Lock()
	defer f.mu.Unlock()

	f.queries++
	f.log = append(f.log, query)
	f.args = append(f.args, args)
	if f.noRowsFor != "" && strings.Contains(query, f.noRowsFor) {
		return &fakeCatalogResult{cols: 1}, nil
	}

	var failErr error
	if f.fails > 0 && strings.Contains(query, f.failOn) {
		f.fails--
		f.failedAt = f.queries
		failErr = f.failErr
		if !f.atNext {
			return nil, failErr
		}
	}

	if f.cannedMetadata {
		switch {
		case query == "sp_spaceused":
			name := f.tableName
			if name == "" {
				name = "actor"
			}
			rows := [][]driver.Value{{name, "1", "16 KB", "8 KB", "8 KB", "0 KB"}}
			return &fakeCatalogResult{rows: rows, failErr: failErr}, nil
		case strings.Contains(query, "SELECT OBJECT_ID(@p1)"):
			if f.objectIDIdx >= len(f.objectIDs) {
				return nil, errors.New("fakeCatalogConn: unexpected OBJECT_ID query")
			}
			id := f.objectIDs[f.objectIDIdx]
			f.objectIDIdx++
			var value driver.Value
			if id.Valid {
				value = id.Int64
			}
			return &fakeCatalogResult{rows: [][]driver.Value{{value}}, failErr: failErr}, nil
		case strings.Contains(query, "c.TABLE_CATALOG"):
			name := f.tableName
			if name == "" {
				name = "actor"
			}
			row := []driver.Value{
				"sakila", "dbo", name, "id", int64(1), nil, true, "int",
				nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
				false, false, nil,
			}
			return &fakeCatalogResult{rows: [][]driver.Value{row}, failErr: failErr}, nil
		case strings.Contains(query, "FROM sys.indexes"):
			return &fakeCatalogResult{cols: 1, failErr: failErr}, nil
		}
	}

	if strings.Contains(query, fakeLookupKey) {
		var schema driver.Value = "dbo"
		if len(args) == 2 {
			schema = args[1].Value
		}
		rows := [][]driver.Value{{"sakila", schema, "BASE TABLE"}}
		return &fakeCatalogResult{rows: rows, failErr: failErr}, nil
	}
	for _, r := range fakeCatalogRows {
		if strings.Contains(query, r.key) {
			return &fakeCatalogResult{rows: r.rows, failErr: failErr}, nil
		}
	}
	return nil, errors.New("fakeCatalogConn: no rows for query: " + query)
}

// fakeCatalogResult implements driver.Rows over rows. If failErr is set,
// Next fails with it after the first row, or at the first row of a
// single-row result. A Next after the first row isn't called by
// QueryRow.Scan, which would hide the failure.
type fakeCatalogResult struct {
	failErr error
	rows    [][]driver.Value
	i       int
	cols    int // The column count if rows is empty.
}

// Columns implements driver.Rows.
func (r *fakeCatalogResult) Columns() []string {
	if len(r.rows) == 0 {
		return make([]string, r.cols)
	}
	return make([]string, len(r.rows[0]))
}

// Close implements driver.Rows.
func (r *fakeCatalogResult) Close() error { return nil }

// Next implements driver.Rows.
func (r *fakeCatalogResult) Next(dest []driver.Value) error {
	if r.failErr != nil && r.i == min(1, len(r.rows)-1) {
		return r.failErr
	}
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

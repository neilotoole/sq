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

	"github.com/neilotoole/sq/libsq/core/sqlz"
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
		name string
		list func(ctx context.Context, db sqlz.DB) (any, error)
		want any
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
			want: []*metadata.Schema{{Name: "dbo", Catalog: "sakila", Owner: "dbo"}},
		},
		{
			name: "ListCatalogs",
			list: func(ctx context.Context, db sqlz.DB) (any, error) { return d.ListCatalogs(ctx, db) },
			want: []string{"sakila", "master"},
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
				fake := &fakeCatalogDB{fails: 2, atNext: atNext, failErr: mssql.Error{Number: errCodeDeadlockVictim}}
				got, err := l.list(context.Background(), fake.open(t))
				require.NoError(t, err)
				require.Equal(t, l.want, got)
				require.Zero(t, fake.fails, "both deadlocks were retried")
			})
		}

		t.Run(l.name+"/other_error", func(t *testing.T) {
			fake := &fakeCatalogDB{fails: 2, failErr: mssql.Error{Number: errCodeBadObject}}
			_, err := l.list(context.Background(), fake.open(t))
			require.Error(t, err)
			require.False(t, isErrDeadlockVictim(err))
			require.Equal(t, 1, fake.queries, "an error other than 1205 isn't retried")
		})
	}
}

// fakeCatalogDB is a database/sql connector for
// TestCatalogListings_RetryDeadlock. Its first fails queries fail with
// failErr, when they run or, if atNext is true, when their first row is read.
// After that, each query returns the rows of the first entry in
// fakeCatalogRows whose key is in the query text.
type fakeCatalogDB struct {
	failErr error
	mu      sync.Mutex
	fails   int
	queries int
	atNext  bool
}

// fakeCatalogRows holds each catalog query's result, keyed by text that
// identifies the query, most specific first.
var fakeCatalogRows = []struct {
	key  string
	rows [][]driver.Value
}{
	{"FROM sys.databases", [][]driver.Value{{"master"}}},
	{"SELECT DB_NAME()", [][]driver.Value{{"sakila"}}},
	{"FROM sys.schemas", [][]driver.Value{{"dbo"}, {"sales"}}},
	{"information_schema.schemata", [][]driver.Value{{"dbo", "sakila", "dbo"}}},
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
func (c *fakeCatalogConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	f := c.db
	f.mu.Lock()
	defer f.mu.Unlock()

	f.queries++
	var failErr error
	if f.fails > 0 {
		f.fails--
		failErr = f.failErr
		if !f.atNext {
			return nil, failErr
		}
	}

	for _, r := range fakeCatalogRows {
		if strings.Contains(query, r.key) {
			return &fakeCatalogResult{rows: r.rows, failErr: failErr}, nil
		}
	}
	return nil, errors.New("fakeCatalogConn: no rows for query: " + query)
}

// fakeCatalogResult implements driver.Rows over rows, failing with failErr on
// the first Next if it's set.
type fakeCatalogResult struct {
	failErr error
	rows    [][]driver.Value
	i       int
}

// Columns implements driver.Rows.
func (r *fakeCatalogResult) Columns() []string {
	return make([]string, len(r.rows[0]))
}

// Close implements driver.Rows.
func (r *fakeCatalogResult) Close() error { return nil }

// Next implements driver.Rows.
func (r *fakeCatalogResult) Next(dest []driver.Value) error {
	if r.failErr != nil {
		return r.failErr
	}
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

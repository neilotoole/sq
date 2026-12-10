package oracle

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeDB is a hand-rolled sqlz.DB double for the catalog methods (gh1736).
// It serves the DB_NAME scalar query and the ListSchemas user query from
// canned data by matching on the SQL text, so the catalog methods can be
// unit tested without a live Oracle and without a new test dependency.
// QueryRowContext returns *sql.Row, so scalar answers go through a tiny
// in-memory database/sql driver (registered once below).
type fakeDB struct {
	catalog string
	schemas []string
}

func (f *fakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("fakeDB: ExecContext not implemented")
}

func (f *fakeDB) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	return nil, errors.New("fakeDB: PrepareContext not implemented")
}

func (f *fakeDB) QueryContext(_ context.Context, query string, _ ...any) (*sql.Rows, error) {
	if !strings.Contains(query, "all_users") {
		return nil, fmt.Errorf("fakeDB: unexpected query: %s", query)
	}
	db := sql.OpenDB(fakeConnector{f: f, query: query})
	defer db.Close()
	return db.QueryContext(context.Background(), query)
}

func (f *fakeDB) QueryRowContext(_ context.Context, query string, _ ...any) *sql.Row {
	db := sql.OpenDB(fakeConnector{f: f, query: query})
	// The row is lazy; Scan runs the query. Leaking this *sql.DB is
	// acceptable in tests (matches sqlmock-style usage).
	return db.QueryRowContext(context.Background(), query)
}

// --- minimal in-memory database/sql driver ---

type fakeConnector struct {
	f     *fakeDB
	query string
}

func (c fakeConnector) Connect(context.Context) (driver.Conn, error) {
	return &fakeConn{f: c.f, query: c.query}, nil
}

func (c fakeConnector) Driver() driver.Driver { return fakeDriver{} }

type fakeDriver struct{}

func (fakeDriver) Open(string) (driver.Conn, error) {
	return &fakeConn{}, nil
}

type fakeConn struct {
	f     *fakeDB
	query string
}

func (c *fakeConn) Prepare(query string) (driver.Stmt, error) {
	return &fakeStmt{c: c, query: query}, nil
}

func (c *fakeConn) Close() error { return nil }

func (c *fakeConn) Begin() (driver.Tx, error) {
	return nil, errors.New("fakeConn: transactions not implemented")
}

func (c *fakeConn) QueryerContext(context.Context) driver.QueryerContext { return c }

func (c *fakeConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return nil, errors.New("fakeConn: ExecContext not implemented")
}

func (c *fakeConn) Query(query string, _ []driver.Value) (driver.Rows, error) {
	return c.QueryContext(context.Background(), query, nil)
}

func (c *fakeConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(query, "DB_NAME"):
		return &fakeRows{cols: []string{"DB_NAME"}, rows: [][]driver.Value{{c.f.catalog}}}, nil
	case strings.Contains(query, "all_users"):
		rows := make([][]driver.Value, len(c.f.schemas))
		for i, s := range c.f.schemas {
			rows[i] = []driver.Value{s}
		}
		return &fakeRows{cols: []string{"username"}, rows: rows}, nil
	default:
		return nil, fmt.Errorf("fakeConn: unexpected query: %s", query)
	}
}

type fakeStmt struct {
	c     *fakeConn
	query string
}

func (s *fakeStmt) Close() error  { return nil }
func (s *fakeStmt) NumInput() int { return -1 }

func (s *fakeStmt) Exec([]driver.Value) (driver.Result, error) {
	return nil, errors.New("fakeStmt: Exec not implemented")
}

func (s *fakeStmt) Query([]driver.Value) (driver.Rows, error) {
	return s.c.Query(s.query, nil)
}

type fakeRows struct {
	cols []string
	rows [][]driver.Value
	pos  int
}

func (r *fakeRows) Columns() []string { return r.cols }
func (r *fakeRows) Close() error      { return nil }

func (r *fakeRows) Next(dest []driver.Value) error {
	if r.pos >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.pos])
	r.pos++
	return nil
}

// TestDriveri_CatalogModel_DBName pins the Model 1 catalog contract
// (gh1736): DB_NAME is the catalog in CurrentCatalog, ListCatalogs (the
// sole entry), ListSchemaMetadata, and CatalogExists, matching what
// getSourceMetadata already reports.
func TestDriveri_CatalogModel_DBName(t *testing.T) {
	t.Parallel()
	d := &driveri{}
	ctx := context.Background()
	db := &fakeDB{catalog: "SAKILA", schemas: []string{"SAKILA", "HR"}}

	current, err := d.CurrentCatalog(ctx, db)
	require.NoError(t, err)
	require.Equal(t, "SAKILA", current)

	catalogs, err := d.ListCatalogs(ctx, db)
	require.NoError(t, err)
	require.Equal(t, []string{"SAKILA"}, catalogs)

	schemas, err := d.ListSchemaMetadata(ctx, db)
	require.NoError(t, err)
	require.Len(t, schemas, 2)
	for _, sch := range schemas {
		require.Equal(t, "SAKILA", sch.Catalog, "schema %q catalog", sch.Name)
	}

	exists, err := d.CatalogExists(ctx, db, "SAKILA")
	require.NoError(t, err)
	require.True(t, exists)

	exists, err = d.CatalogExists(ctx, db, "OTHERDB")
	require.NoError(t, err)
	require.False(t, exists)

	exists, err = d.CatalogExists(ctx, db, "")
	require.NoError(t, err)
	require.False(t, exists)
}

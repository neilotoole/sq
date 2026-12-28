package sqlserver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestTableExists_Synonym checks that TableExists recognizes a synonym in the
// current schema, even though synonyms aren't listed in
// information_schema.tables. Regression test for gh2360.
func TestTableExists_Synonym(t *testing.T) {
	db := sql.OpenDB(fakeTableExistsDB{})
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	drvr := &driveri{}

	exists, err := drvr.TableExists(t.Context(), db, "actor")
	require.NoError(t, err)
	require.True(t, exists)

	exists, err = drvr.TableExists(t.Context(), db, "actor_syn")
	require.NoError(t, err)
	require.True(t, exists)

	exists, err = drvr.TableExists(t.Context(), db, "no_such")
	require.NoError(t, err)
	require.False(t, exists)
}

type fakeTableExistsDB struct{}

func (fakeTableExistsDB) Connect(context.Context) (driver.Conn, error) {
	return fakeTableExistsConn{}, nil
}

func (fakeTableExistsDB) Driver() driver.Driver { return fakeCatalogDriver{} }

type fakeTableExistsConn struct{}

func (fakeTableExistsConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("fakeTableExistsConn: Prepare isn't supported")
}

func (fakeTableExistsConn) Close() error { return nil }

func (fakeTableExistsConn) Begin() (driver.Tx, error) {
	return nil, errors.New("fakeTableExistsConn: Begin isn't supported")
}

func (fakeTableExistsConn) QueryContext(
	_ context.Context, query string, args []driver.NamedValue,
) (driver.Rows, error) {
	if len(args) != 1 {
		return nil, errors.New("fakeTableExistsConn: expected one arg")
	}
	name, _ := args[0].Value.(string)

	var count int64
	if strings.Contains(query, "information_schema.tables") && name == "actor" {
		count++
	}
	if strings.Contains(query, "sys.synonyms") && name == "actor_syn" {
		count++
	}
	return &fakeCatalogResult{rows: [][]driver.Value{{count}}}, nil
}

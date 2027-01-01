package sqlserver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	sqdriver "github.com/neilotoole/sq/libsq/driver"
)

// TestGetTableMetadata_ViewCountErrors checks how a view's COUNT_BIG(*) error
// is handled. A server-side error leaves the row count unknown (-1) so one
// bad view doesn't hide the rest of the source; deadlocks and vanished
// objects are returned for the caller to retry or omit, and connection or
// context errors fail inspect. See gh2302.
func TestGetTableMetadata_ViewCountErrors(t *testing.T) {
	testCases := []struct {
		name       string
		countErr   error
		cancel     bool
		wantRowCnt int64
		wantErr    error
		checkErr   func(t *testing.T, err error)
	}{
		{
			name:       "offline_database_942",
			countErr:   mssql.Error{Number: 942},
			wantRowCnt: -1,
		},
		{
			name:       "divide_by_zero_8134",
			countErr:   mssql.Error{Number: 8134},
			wantRowCnt: -1,
		},
		{
			name:     "deadlock_1205",
			countErr: mssql.Error{Number: errCodeDeadlockVictim},
			checkErr: func(t *testing.T, err error) {
				t.Helper()
				require.True(t, isErrDeadlockVictim(err))
			},
		},
		{
			name:     "bad_object_208",
			countErr: mssql.Error{Number: errCodeBadObject},
			checkErr: func(t *testing.T, err error) {
				t.Helper()
				require.True(t, isObjectVanishedErr(err))
				require.True(t, errz.Has[*sqdriver.NotExistError](err))
			},
		},
		{
			name:     "connection_error",
			countErr: errors.New("read tcp: connection reset by peer"),
			checkErr: func(t *testing.T, err error) {
				t.Helper()
				require.ErrorContains(t, err, "connection reset by peer")
			},
		},
		{
			name:     "fatal_server_error",
			countErr: mssql.ServerError{},
			checkErr: func(t *testing.T, err error) {
				t.Helper()
				require.True(t, errz.Has[mssql.ServerError](err))
			},
		},
		{
			name:     "canceled_context",
			countErr: mssql.Error{Number: 942},
			cancel:   true,
			wantErr:  context.Canceled,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeViewCountDB{countErr: tc.countErr}
			db := sql.OpenDB(fake)
			t.Cleanup(func() { require.NoError(t, db.Close()) })

			ctx := context.Background()
			if tc.cancel {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				defer cancel()
				fake.onCount = cancel
			}

			md, err := getTableMetadata(ctx, db, "sakila", "dbo", "gh2302_view", "VIEW", false, sqdriver.MetadataOpts{})
			switch {
			case tc.checkErr != nil:
				require.Error(t, err)
				tc.checkErr(t, err)
			case tc.wantErr != nil:
				require.ErrorIs(t, err, tc.wantErr)
			default:
				require.NoError(t, err)
				require.NotNil(t, md)
				require.Equal(t, tc.wantRowCnt, md.RowCount)
			}
		})
	}
}

type fakeViewCountDB struct {
	countErr error
	onCount  func()
}

func (f *fakeViewCountDB) Connect(context.Context) (driver.Conn, error) {
	return &fakeViewCountConn{db: f}, nil
}

func (f *fakeViewCountDB) Driver() driver.Driver { return fakeCatalogDriver{} }

type fakeViewCountConn struct {
	db *fakeViewCountDB
}

func (c *fakeViewCountConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("fakeViewCountConn: Prepare isn't supported")
}

func (c *fakeViewCountConn) Close() error { return nil }

func (c *fakeViewCountConn) Begin() (driver.Tx, error) {
	return nil, errors.New("fakeViewCountConn: Begin isn't supported")
}

func (c *fakeViewCountConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(query, "sp_spaceused"):
		rows := [][]driver.Value{{"gh2302_view", nil, nil, nil, nil, nil}}
		return &fakeCatalogResult{rows: rows}, nil
	case strings.Contains(query, "SELECT OBJECT_ID(@p1)"):
		return &fakeCatalogResult{rows: [][]driver.Value{{int64(1)}}}, nil
	case strings.Contains(query, "SELECT COUNT_BIG(*)"):
		if c.db.onCount != nil {
			c.db.onCount()
		}
		return nil, c.db.countErr
	case strings.Contains(query, "INFORMATION_SCHEMA.COLUMNS"):
		return &fakeCatalogResult{cols: 26}, nil
	default:
		return nil, errors.New("fakeViewCountConn: no rows for query: " + query)
	}
}

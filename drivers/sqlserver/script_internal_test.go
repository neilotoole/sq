package sqlserver

import (
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

func TestScriptErrLine(t *testing.T) {
	const script = "SELECT 1\nGO\n\n-- a\nSELECT 2\nSELECT 'caf\xe9'\n"
	sp := sqlsplit.New(strings.NewReader(script), sqlsplit.SQLServer())
	_, err := sp.Next()
	require.NoError(t, err)
	stmt, err := sp.Next()
	require.NoError(t, err)
	require.Equal(t, 5, stmt.Line)

	batchErr := func(errs ...mssql.Error) error { return errw(&batchError{errs: errs}) }
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"first_line", batchErr(mssql.Error{LineNo: 1}), 3},
		{"later_line", batchErr(mssql.Error{LineNo: 3}), 5},
		{"first_error", batchErr(mssql.Error{LineNo: 4}, mssql.Error{LineNo: 3}), 6},
		{"no_line", batchErr(mssql.Error{}), 0},
		{"in_procedure", batchErr(mssql.Error{LineNo: 3, ProcName: "p"}), 0},
		{"beyond_batch", batchErr(mssql.Error{LineNo: 9}), 0},
		{"not_from_server", errors.New("a"), 0},
		{"not_utf8", errNotUTF8, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, scriptErrLine(stmt, tc.err))
		})
	}
}

func TestBatchError(t *testing.T) {
	first := mssql.Error{Number: 208, Message: "a"}
	second := mssql.Error{Number: 50000, Message: "b", ProcName: "dbo.p", LineNo: 7}

	for _, tc := range []struct {
		err  *batchError
		want string
	}{
		{&batchError{errs: []mssql.Error{first}}, "mssql: a (208)"},
		{&batchError{errs: []mssql.Error{first, second}}, "mssql: a (208)\nmssql: b (50000) in dbo.p, line 7"},
		{&batchError{errs: []mssql.Error{first}, more: 1}, "mssql: a (208)\nand 1 more error"},
		{&batchError{errs: []mssql.Error{first}, more: 2, fatal: driver.ErrBadConn}, "mssql: a (208)\nand 2 more errors\n" +
			driver.ErrBadConn.Error()},
	} {
		require.EqualError(t, tc.err, tc.want)
		require.True(t, hasErrCode(tc.err, first.Number))
		require.Equal(t, tc.err.fatal != nil, errors.Is(tc.err, driver.ErrBadConn))
	}
}

package mysql

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

func TestClassifyStmt(t *testing.T) {
	for stmt, want := range map[string]driver.StmtClass{
		"LOAD DATA INFILE 'x.csv' INTO TABLE t":         {ChangesRows: true},
		"/*!40101 LOAD DATA INFILE 'x' INTO TABLE t */": {ChangesRows: true},
		"/*!40000 CHECK TABLE t */":                     {Query: true},
		"CALL p()":                                      {Query: true},
		"DO sleep(0)":                                   {},
	} {
		s, err := sqlsplit.New(strings.NewReader(stmt), sqlsplit.MySQL()).Next()
		require.NoError(t, err, stmt)
		got, err := classifyStmt(s)
		require.NoError(t, err, stmt)
		require.Equal(t, want, got, stmt)
	}
}

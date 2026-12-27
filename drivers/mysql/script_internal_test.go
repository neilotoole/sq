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
		"LOAD DATA INFILE 'x.csv' INTO TABLE t":                {ChangesRows: true},
		"/*!40101 LOAD DATA INFILE 'x' INTO TABLE t */":        {ChangesRows: true},
		"/*!40000 CHECK TABLE t */":                            {Query: true},
		"CALL p()":                                             {Query: true},
		"LOAD INDEX INTO CACHE t":                              {Query: true},
		"DO sleep(0)":                                          {Query: true},
		"HANDLER t READ FIRST":                                 {Query: true},
		"SET a = 1":                                            {Query: true},
		"SET statement = 1":                                    {Query: true},
		"SET STATEMENT x=1 FOR INSERT INTO t VALUES (1)":       {ChangesRows: true},
		"SET STATEMENT x=1, y=2 FOR DELETE FROM t RETURNING a": {Query: true, ChangesRows: true},
		"SET STATEMENT x=1 FOR SELECT a FROM t FOR UPDATE":     {Query: true},
		"SET STATEMENT x=SUBSTRING('60' FROM 1 FOR 2)+0 FOR INSERT INTO t VALUES (1)": {ChangesRows: true},
		"ANALYZE DELETE FROM t": {Query: true, MayChangeRows: true},
		"ANALYZE DELETE FROM t WHERE a IN (SELECT 1 FROM information_schema.TABLES)": {
			Query: true, MayChangeRows: true,
		},
		"ANALYZE LOCAL TABLE t UPDATE HISTOGRAM ON a":     {Query: true},
		"ANALYZE FORMAT=JSON UPDATE t SET a = 1":          {Query: true, MayChangeRows: true},
		"ANALYZE SELECT a FROM t":                         {Query: true},
		"ANALYZE TABLE t UPDATE HISTOGRAM ON a":           {Query: true},
		"INSERT INTO t VALUES (1)":                        {ChangesRows: true},
		"DELETE FROM t RETURNING a":                       {Query: true, ChangesRows: true},
		"WITH x AS (SELECT 1) SELECT * FROM x FOR UPDATE": {Query: true},
	} {
		s, err := sqlsplit.New(strings.NewReader(stmt), sqlsplit.MySQL()).Next()
		require.NoError(t, err, stmt)
		got, err := classifyStmt(s)
		require.NoError(t, err, stmt)
		require.Equal(t, want, got, stmt)
	}
}

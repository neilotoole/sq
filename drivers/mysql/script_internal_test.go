package mysql

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

func TestClassifyStmt(t *testing.T) {
	for stmt, want := range map[string]driver.StmtClass{
		"LOAD DATA INFILE 'x.csv' INTO TABLE t":                {ChangesRows: true},
		"/*!40101 LOAD DATA INFILE 'x' INTO TABLE t */":        {ChangesRows: true},
		"/*!40000 CHECK TABLE t */":                            {Query: true},
		"CALL p()":                                             {Query: true, Uncounted: true},
		"LOAD INDEX INTO CACHE t":                              {Query: true},
		"DO sleep(0)":                                          {Query: true},
		"HANDLER t READ FIRST":                                 {Query: true},
		"SET a = 1":                                            {Query: true},
		"SET statement = 1":                                    {Query: true},
		"SET STATEMENT x=1 FOR INSERT INTO t VALUES (1)":       {ChangesRows: true},
		"SET STATEMENT x=1, y=2 FOR DELETE FROM t RETURNING a": {Query: true, ChangesRows: true},
		"SET STATEMENT x=1 FOR SELECT a FROM t FOR UPDATE":     {Query: true},
		"SET STATEMENT x=SUBSTRING('60' FROM 1 FOR 2)+0 FOR INSERT INTO t VALUES (1)": {ChangesRows: true},
		"ANALYZE DELETE FROM t":                           {Uncounted: true},
		"ANALYZE SELECT a FROM t":                         {Uncounted: true},
		"ANALYZE FORMAT=JSON SELECT a FROM t":             {Query: true},
		"ANALYZE FORMAT = traditional DELETE FROM t":      {Uncounted: true},
		"ANALYZE LOCAL TABLE t":                           {Query: true},
		"CREATE TABLE t AS SELECT 1":                      {ChangesRows: true},
		"create or replace temporary table t AS SELECT 1": {ChangesRows: true},
		"/*!50003 CREATE*/ TABLE t AS SELECT 1":           {ChangesRows: true},
		"CREATE INDEX i ON t(a) COMMENT 'TABLE'":          {Query: true},
		"CREATE VIEW v AS TABLE t":                        {Query: true},
		"ALTER TABLE t ADD a INT":                         {},
		"ALTER TABLE t CHECK PARTITION ALL":               {Query: true, Uncounted: true},
		"ANALYZE TABLE t UPDATE HISTOGRAM ON a":           {Query: true},
		"INSERT INTO t VALUES (1)":                        {ChangesRows: true},
		"DELETE FROM t RETURNING a":                       {Query: true, ChangesRows: true},
		"WITH x AS (SELECT 1) SELECT * FROM x FOR UPDATE": {Query: true},
		"ALTER ONLINE IGNORE TABLE t DROP PARTITION p":    {Query: true, Uncounted: true},
		"ALTER EVENT e DO ALTER TABLE t DROP PARTITION p": {},
		"EXECUTE IMMEDIATE 'DELETE FROM t'":               {Query: true, Uncounted: true},

		// Without NOT ATOMIC, it begins a transaction.
		"BEGIN":      {Query: true},
		"BEGIN WORK": {Query: true},

		// These are blocks, up to their first semicolon.
		"BEGIN NOT ATOMIC DELETE FROM t":                                    {Query: true, Uncounted: true},
		"BEGIN /* a */ NOT ATOMIC DELETE FROM t":                            {Query: true, Uncounted: true},
		"CASE 1 WHEN 1 THEN DELETE FROM t":                                  {Query: true, Uncounted: true},
		"FOR i IN 1..2 DO DELETE FROM t":                                    {Query: true, Uncounted: true},
		"IF 1 = 1 THEN DELETE FROM t":                                       {Query: true, Uncounted: true},
		"LOOP DELETE FROM t":                                                {Query: true, Uncounted: true},
		"REPEAT DELETE FROM t":                                              {Query: true, Uncounted: true},
		"WHILE 1 = 1 DO DELETE FROM t":                                      {Query: true, Uncounted: true},
		"SET STATEMENT x=1 FOR BEGIN NOT ATOMIC DO 1":                       {Query: true, Uncounted: true},
		"/* a */ SET /* b */ STATEMENT x=1 FOR IF 1 = 1 THEN DELETE FROM t": {Query: true, Uncounted: true},
		"SET STATEMENT x=1 FOR CALL p()":                                    {Query: true, Uncounted: true},
		"SET STATEMENT x=1 FOR SELECT 1 INTO @a":                            {Query: true},
		"SET STATEMENT x=1 FOR ALTER TABLE t DROP PARTITION p":              {Query: true, Uncounted: true},
		"SET STATEMENT x=1 FOR (SELECT 1) INTO @a":                          {Query: true, Uncounted: true},
		"SELECT 1 INTO @a":                                                  {Query: true},
		"SET STATEMENT x=1 FOR SET @a = ';'":                                {Query: true},
		"SET STATEMENT x=1 FOR CREATE TABLE t AS SELECT ';' AS a":           {ChangesRows: true},
	} {
		s, err := sqlsplit.New(strings.NewReader(stmt), sqlsplit.MySQL()).Next()
		require.NoError(t, err, stmt)
		got, err := classifyStmt(s)
		require.NoError(t, err, stmt)
		require.Equal(t, want, got, stmt)
	}
}

func TestExecModeFor(t *testing.T) {
	for stmt, want := range map[string]dialect.ExecMode{
		"CHECK TABLE t":                                dialect.ExecModeQuery,
		"-- a\n/*!40000 REPAIR TABLE t */; -- b":       dialect.ExecModeQuery,
		"help 'select'":                                dialect.ExecModeQuery,
		"ANALYZE TABLE t":                              dialect.ExecModeQuery,
		"analyze local table t":                        dialect.ExecModeQuery,
		"ANALYZE NO_WRITE_TO_BINLOG TABLES t, u":       dialect.ExecModeQuery,
		"SELECT 1":                                     dialect.ExecModeQuery,
		"ANALYZE":                                      dialect.ExecModeExec,
		"ANALYZE SELECT * FROM t":                      dialect.ExecModeExec,
		"ANALYZE INSERT INTO t TABLE u":                dialect.ExecModeExec,
		"ANALYZE FORMAT=JSON DELETE FROM t":            dialect.ExecModeExec,
		"ANALYZE TABLE t; INSERT INTO nope VALUES (1)": dialect.ExecModeExec,
		"CHECK TABLE t;\nINSERT INTO t VALUES ('a":     dialect.ExecModeExec,
		"/*!40000 CHECK TABLE t */; DELETE FROM t;":    dialect.ExecModeExec,
		"INSERT INTO t VALUES ('CHECK TABLE t')":       dialect.ExecModeExec,
	} {
		got, err := execModeFor(stmt)
		require.NoError(t, err, stmt)
		require.Equal(t, want, got, stmt)
	}
}

func TestIsRelease(t *testing.T) {
	for stmt, want := range map[string]bool{
		"COMMIT RELEASE":                     true,
		"commit work and no chain release":   true,
		"ROLLBACK /* a */ RELEASE":           true,
		"COMMIT":                             false,
		"COMMIT NO RELEASE":                  false,
		"COMMIT AND CHAIN NO RELEASE":        false,
		"ROLLBACK TO release":                false,
		"ROLLBACK WORK TO SAVEPOINT release": false,
		"RELEASE SAVEPOINT s":                false,
		"SELECT 'COMMIT RELEASE'":            false,
	} {
		s, err := sqlsplit.New(strings.NewReader(stmt), sqlsplit.MySQL()).Next()
		require.NoError(t, err, stmt)
		got, err := isRelease(s)
		require.NoError(t, err, stmt)
		require.Equal(t, want, got, stmt)
	}
}

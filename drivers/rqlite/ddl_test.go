package rqlite

import (
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestIsDDLStmt checks the first-keyword classification that decides whether
// a statement's rows-affected count is reported as zero (gh1592).
func TestIsDDLStmt(t *testing.T) {
	testCases := []struct {
		name string
		sql  string
		want bool
	}{
		{"create table", `CREATE TABLE t (n INTEGER)`, true},
		{"create table if not exists", `CREATE TABLE IF NOT EXISTS t (n INTEGER)`, true},
		{"create index", `CREATE INDEX idx ON t (n)`, true},
		{"create view", `CREATE VIEW v AS SELECT 1`, true},
		{"create trigger", `CREATE TRIGGER trg AFTER INSERT ON t BEGIN SELECT 1; END`, true},
		{"create virtual table", `CREATE VIRTUAL TABLE ft USING fts5(body)`, true},
		{"drop table", `DROP TABLE t`, true},
		{"drop table if exists", `DROP TABLE IF EXISTS t`, true},
		{"alter table add column", `ALTER TABLE t ADD COLUMN c TEXT`, true},
		{"alter table rename", `ALTER TABLE t RENAME TO u`, true},
		{"lowercase", `create table t (n integer)`, true},
		{"mixed case", `CrEaTe TaBlE t (n INTEGER)`, true},
		{"leading whitespace", "\n\t  CREATE TABLE t (n INTEGER)", true},
		{"leading line comment", "-- why not\nCREATE TABLE t (n INTEGER)", true},
		{"leading block comment", "/* why not */ DROP TABLE t", true},
		{"two leading comments", "-- one\n/* two */\nALTER TABLE t RENAME TO u", true},
		{"trailing semicolon", `CREATE TABLE t (n INTEGER);`, true},

		{"insert", `INSERT INTO t VALUES (1), (2), (3)`, false},
		{"update", `UPDATE t SET n = 1`, false},
		{"delete", `DELETE FROM t`, false},
		{"select", `SELECT * FROM t`, false},
		{"with cte", `WITH cte AS (SELECT 1) SELECT * FROM cte`, false},
		{"pragma", `PRAGMA foreign_keys = ON`, false},
		{"vacuum", `VACUUM`, false},
		{"analyze", `ANALYZE`, false},
		{"begin", `BEGIN`, false},
		{"empty", ``, false},
		{"whitespace only", "  \n\t ", false},
		{"unterminated line comment", `-- CREATE TABLE t (n INTEGER)`, false},
		{"unterminated block comment", `/* CREATE TABLE t (n INTEGER)`, false},
		{"comment only then nothing", "-- hi\n", false},
		{"create as a prefix of another word", `CREATEDB`, false},
		{"quoted identifier", "`create`", false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, isDDLStmt(tc.sql), "sql: %q", tc.sql)
		})
	}
}

// fakeResult is a driver.Result with fixed values, for testing ddlResult
// without a server.
type fakeResult struct {
	lastInsertID int64
	rowsAffected int64
	rowsErr      error
}

func (r fakeResult) LastInsertId() (int64, error) { return r.lastInsertID, nil }

func (r fakeResult) RowsAffected() (int64, error) { return r.rowsAffected, r.rowsErr }

// TestDdlResult verifies that a DDL statement reports zero rows affected,
// whatever the server returned, and that LastInsertId still passes through.
func TestDdlResult(t *testing.T) {
	res := ddlResult{Result: fakeResult{lastInsertID: 42, rowsAffected: 6}}

	affected, err := res.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(0), affected)

	id, err := res.LastInsertId()
	require.NoError(t, err)
	require.Equal(t, int64(42), id)

	// A DML result is unaffected: ddlResult is only used for DDL.
	var want driver.Result = fakeResult{rowsAffected: 3}
	got, err := want.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(3), got)
	require.False(t, errors.Is(err, driver.ErrSkip))
}

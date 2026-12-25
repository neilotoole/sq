package cassandra

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/testh/tu"
)

func TestExecModeFor(t *testing.T) {
	const query, exec = dialect.ExecModeQuery, dialect.ExecModeExec
	testCases := []struct {
		cql  string
		want dialect.ExecMode
	}{
		{cql: "SELECT * FROM t", want: query},
		{cql: "/* INSERT */ -- DELETE\n// UPDATE\n select 1", want: query},
		{cql: "DESC TABLES", want: query},
		{cql: "LIST ROLES", want: query},
		{cql: "INSERT INTO t (id) VALUES (1)", want: exec},
		{cql: "TRUNCATE t", want: exec},

		// A conditional write returns whether it was applied.
		{cql: "INSERT INTO t (id) VALUES (1) IF NOT EXISTS", want: query},
		{cql: "UPDATE t SET a = 1 WHERE id = 1 if a = 2", want: query},
		{cql: "BEGIN BATCH INSERT INTO t (id) VALUES (1) IF NOT EXISTS; APPLY BATCH", want: query},

		// These only look conditional.
		{cql: "CREATE TABLE IF NOT EXISTS t (id int PRIMARY KEY)", want: exec},
		{cql: `INSERT INTO t ("IF", b, c) VALUES ('it''s IF', $$ IF $$, 1) -- IF`, want: exec},
		{cql: "DELETE FROM t WHERE iffy = 1", want: exec},
	}
	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.cql), func(t *testing.T) {
			got, err := execModeFor(tc.cql)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}

	_, err := execModeFor(" -- nothing here")
	require.Error(t, err)
}

func TestCountsTable(t *testing.T) {
	testCases := []struct {
		cql  string
		want bool
	}{
		{cql: "SELECT count(*) FROM t", want: true},
		{cql: `select Count(1) AS "n" from "t"`, want: true},
		{cql: "SELECT count(*) FROM t WHERE a = 1 ALLOW FILTERING", want: true},
		{cql: "SELECT count(*) FROM t WHERE id = 1"},
		{cql: "SELECT * FROM t"},
		{cql: "SELECT * FROM t WHERE a = 1 ALLOW FILTERING"},
		{cql: `SELECT id AS "count" FROM t -- count`},
		{cql: "INSERT INTO t (id, count) VALUES (1, 2)"},
		{cql: ""},
	}
	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.cql), func(t *testing.T) {
			require.Equal(t, tc.want, countsTable(tc.cql))
		})
	}
}

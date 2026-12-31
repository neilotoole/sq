package cassandra

import (
	"strings"
	"testing"
	"time"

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

		{cql: "INSERT INTO t (id) VALUES (1) -- a\r IF NOT EXISTS", want: query},
		{cql: "BEGIN BATCH DELETE FROM t WHERE id = 1; UPDATE t SET a = 1 WHERE id = 1 IF a = 2; APPLY BATCH;", want: query},

		// These only look conditional.
		{cql: "CREATE TABLE IF NOT EXISTS t (id int PRIMARY KEY)", want: exec},
		{cql: `INSERT INTO t ("IF", b, c) VALUES ('it''s IF', $$ IF $$, 1) -- IF`, want: exec},
		{cql: "DELETE FROM t WHERE iffy = 1", want: exec},
		{cql: "CREATE FUNCTION f() RETURNS int LANGUAGE java AS $$ if (true) return 1; $$", want: exec},
		{cql: "BEGIN BATCH INSERT INTO t (id, b) VALUES (1, 'IF'); APPLY BATCH;", want: exec},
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

func TestAggregatesTable(t *testing.T) {
	testCases := []struct {
		cql  string
		want bool
	}{
		{cql: "SELECT count(*) FROM t", want: true},
		{cql: `select Count(1) AS "n" from "t"`, want: true},
		{cql: "SELECT count(*) FROM t WHERE a = 1 ALLOW FILTERING", want: true},
		{cql: "SELECT max(a) FROM t", want: true},
		{cql: "SELECT id, MIN (a) FROM t", want: true},
		{cql: "SELECT cast(avg(a) AS int) FROM t", want: true},
		{cql: "SELECT system.sum(a) FROM t WHERE a > 1 ALLOW FILTERING", want: true},
		{cql: "SELECT count(*) FROM t WHERE id = 1"},
		{cql: "SELECT max(a) FROM t WHERE id = 1"},
		{cql: "SELECT id, max(a) FROM t GROUP BY id"},
		{cql: "SELECT id, count(*) FROM t GROUP BY id"},
		{cql: "SELECT group, count(*) FROM t group /* c */\nby group"},
		{cql: "SELECT count(*) FROM group", want: true},
		{cql: "SELECT count(*) AS group FROM t", want: true},
		{cql: "SELECT max(group) FROM t", want: true},
		{cql: "SELECT count(*) FROM t WHERE group = 1 ALLOW FILTERING", want: true},
		{cql: "SELECT count /* all */ (*) FROM t", want: true},
		{cql: "SELECT max -- c\n (a) FROM t", want: true},
		{cql: "SELECT count FROM t"},
		{cql: "SELECT ts, min, max, (int)1 FROM t"},
		{cql: "SELECT a AS max FROM t"},
		{cql: "SELECT max - (int)1 FROM t"},
		{cql: "SELECT * FROM t"},
		{cql: "SELECT * FROM t WHERE a = 1 ALLOW FILTERING"},
		{cql: `SELECT id AS "count" FROM t -- count`},
		{cql: "INSERT INTO t (id, count) VALUES (1, 2)"},
		{cql: ""},
	}
	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.cql), func(t *testing.T) {
			require.Equal(t, tc.want, aggregatesTable(tc.cql))
		})
	}
}

// TestKeywords_manyComments verifies that the time for a statement with many
// comments isn't quadratic.
func TestKeywords_manyComments(t *testing.T) {
	const n = 100_000
	start := time.Now()
	words := keywords("SELECT " + strings.Repeat("a, -- b\n", n) + "c FROM t // d")
	require.Len(t, words, n+4)
	require.Less(t, time.Since(start), 2*time.Second)
}

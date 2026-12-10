package rqlite_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestExecRowsAffected runs statements against a live rqlite server and
// checks the rows-affected count the driver reports. The server reports
// SQLite's changes() value, which only INSERT, UPDATE and DELETE update, so
// a statement of any other kind would otherwise report the previous write's
// count. The driver reports zero for SQL text containing no DML, and passes
// the server's count through for text that does (gh1592, gh1661).
//
// The 6-row insert leaves changes() at 6 on the server, so without the
// driver's handling, the statements after it that aren't DML would report 6.
// Another client's write between the statements can change that value, but
// never to one that makes a correct driver fail.
func TestExecRowsAffected(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.RQ)
	grip := th.Open(src)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	// The server is shared by every test run on the machine, so the tables
	// get unique names. The statements name them tbl_a and tbl_b. The steps
	// leave nothing behind once the tables are dropped, so there is no
	// ANALYZE step: it would create sqlite_stat1, which outlives them.
	tblA := stringz.UniqTableName("rows_affected_a")
	tblB := stringz.UniqTableName("rows_affected_b")
	t.Cleanup(func() {
		for _, tbl := range []string{tblA, tblB} {
			_ = grip.SQLDriver().DropTable(th.Context, db, tablefq.From(tbl), true)
		}
	})

	steps := []struct {
		sql  string
		want int64
	}{
		{"CREATE TABLE tbl_a (n INTEGER)", 0},
		{"INSERT INTO tbl_a VALUES (1), (2), (3), (4), (5), (6)", 6},
		{"CREATE INDEX tbl_a_n ON tbl_a (n)", 0},
		{"REINDEX tbl_a", 0},
		{"CREATE TABLE tbl_b (n INTEGER); INSERT INTO tbl_b VALUES (1), (2), (3)", 3},
		{"UPDATE tbl_a SET n = n + 10 WHERE n <= 2", 2},
		{"DROP INDEX tbl_a_n; DELETE FROM tbl_a WHERE n > 10", 2},
		{"CREATE TRIGGER tbl_a_trg AFTER INSERT ON tbl_a BEGIN INSERT INTO tbl_b VALUES (new.n); END", 0},
		{"INSERT INTO tbl_a VALUES (7)", 1},
		// The SQLite driver trims the no-break space after the semicolon.
		{"REINDEX tbl_a;\u00a0INSERT INTO tbl_a VALUES (8)", 1},
		// rqlite rewrites SQL that calls random(), and drops the no-break space.
		{"\u00a0INSERT INTO tbl_a VALUES (random())", 1},
		{"DROP TABLE tbl_b", 0},
		{"DROP TABLE tbl_a", 0},
	}

	for _, step := range steps {
		sql := strings.NewReplacer("tbl_a", tblA, "tbl_b", tblB).Replace(step.sql)
		res, err := db.ExecContext(th.Context, sql)
		require.NoError(t, err, sql)
		got, err := res.RowsAffected()
		require.NoError(t, err, sql)
		require.Equal(t, step.want, got, sql)
	}
}

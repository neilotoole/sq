package bigquery

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

// firstStmt returns the first statement of script.
func firstStmt(t *testing.T, script string) sqlsplit.Stmt {
	t.Helper()
	stmt, err := sqlsplit.New(strings.NewReader(script), sqlsplit.BigQuery()).Next()
	require.NoError(t, err, script)
	return stmt
}

func TestClassifyStmt(t *testing.T) {
	query, changes := driver.StmtClass{Query: true, ChangesRows: true}, driver.StmtClass{ChangesRows: true}
	for text, want := range map[string]driver.StmtClass{
		"SELECT 1;":                                         query,
		"(SELECT 1);":                                       query,
		"WITH a AS (SELECT 1) SELECT 2":                     query,
		"FROM t |> WHERE a > 1":                             query,
		"GRAPH g MATCH (n) RETURN n":                        query,
		"CALL d.p()":                                        query,
		"EXECUTE IMMEDIATE 'SELECT 1'":                      query,
		"BEGIN SELECT 1; END;":                              query,
		"IF a THEN SELECT 1; END IF;":                       query,
		"a: LOOP BREAK; END LOOP":                           query,
		"SELECT 1 AS return;":                               query,
		"SELECT CASE WHEN a THEN return END;":               query,
		"INSERT INTO t VALUES (1)":                          changes,
		"insert t VALUES (1)":                               changes,
		"UPDATE t SET a = 1 WHERE b":                        changes,
		"DELETE FROM t WHERE a":                             changes,
		"MERGE t USING u ON a = b WHEN MATCHED THEN DELETE": changes,
		"TRUNCATE TABLE t":                                  {},
		"CREATE TABLE t AS SELECT 1":                        {},
		"DECLARE a INT64;":                                  {},
		"SET a = 1;":                                        {},
		"BEGIN TRANSACTION;":                                {},
		"BEGIN;":                                            {},
		"COMMIT TRANSACTION;":                               {},
		"CREATE PROCEDURE d.p() BEGIN IF a THEN RETURN; END IF; END;": query,
	} {
		got, err := classifyStmt(firstStmt(t, text))
		require.NoError(t, err, text)
		require.Equal(t, want, got, text)
	}

	for _, text := range []string{
		"RETURN", "return;", "IF a THEN RETURN; END IF;", "BEGIN SELECT 1; RETURN; END",
		"WHILE a DO BEGIN RETURN; END; END WHILE",
	} {
		_, err := classifyStmt(firstStmt(t, text))
		require.EqualError(t, err, "RETURN outside a procedure is not supported", text)
	}
}

func TestScriptErrLine(t *testing.T) {
	stmt := sqlsplit.Stmt{Text: "BEGIN\n  SELECT 1;\n  SELECT a;\nEND;", Line: 10}
	for msg, want := range map[string]int{
		"Query error: Unrecognized name: a at [3:10]":      12,
		"Syntax error: Unexpected keyword at [1:1]":        10,
		"division by zero: 1 / 0 at [my-proj.my_ds.p:3:3]": 0,
		"at [5:1]":                    0,
		"at [0:1]":                    0,
		"at [99999999999999999999:1]": 0,
		"Not found: Table t":          0,
	} {
		require.Equal(t, want, scriptErrLine(stmt, errors.New(msg)), msg)
	}
	for _, text := range []string{"EXECUTE IMMEDIATE\n'SELECT a'", "'"} {
		require.Zero(t, scriptErrLine(sqlsplit.Stmt{Text: text, Line: 10}, errors.New("at [1:1]")), text)
	}
}

// scriptFake is a fakeBQ whose jobs run in sessions.
type scriptFake struct {
	*fakeBQ
	t *testing.T

	// txAfter has the statements after which a transaction is open.
	txAfter map[string]bool
	inTx    bool

	// hangs is the statement that never ends, if any.
	hangs string
}

// newScriptFake returns a scriptFake, and a script's connection to it.
func newScriptFake(t *testing.T, cfg config) (f *scriptFake, s *script, conn *sql.Conn, end func(context.Context)) {
	t.Helper()
	f = &scriptFake{fakeBQ: newFakeBQ(t), t: t, txAfter: map[string]bool{}}
	stmts := map[string]string{} // By job ID.
	f.handle(routeDatasets, func(*fakeReq) fakeResp { return respOK(&bq.DatasetList{}) })
	f.handle(routeInsert, func(r *fakeReq) fakeResp {
		var job bq.Job
		r.decode(t, &job)
		stmts[job.JobReference.JobId] = job.Configuration.Query.Query
		return respOK(queryJob(job.JobReference.JobId, "RUNNING", 0, nil))
	})
	f.handle(routeGet, func(r *fakeReq) fakeResp {
		stmt, ok := stmts[r.ID]
		if !ok {
			return respErr(http.StatusNotFound, "notFound", "Not found: Job "+r.ID)
		}
		if stmt == f.hangs {
			return respOK(queryJob(r.ID, "RUNNING", 0, nil))
		}
		job := queryJob(r.ID, "DONE", 0, nil)
		switch {
		case strings.HasPrefix(stmt, "INSERT"):
			job.Statistics.Query.NumDmlAffectedRows = 3
		case strings.HasPrefix(stmt, "BEGIN"), strings.HasPrefix(stmt, "CALL"):
			withType(job, "SCRIPT")
			job.Statistics.NumChildJobs = 2
		case stmt == "bad":
			job = queryJob(r.ID, "DONE", 0, &bq.ErrorProto{Reason: "invalidQuery", Message: "Syntax error at [1:1]"})
		}
		job.Statistics.SessionInfo = &bq.SessionInfo{SessionId: "sess1"}
		if open, ok := f.txAfter[stmt]; f.inTx || (ok && open) {
			job.Statistics.TransactionInfo = &bq.TransactionInfo{TransactionId: "tx1"}
			if ok {
				f.inTx = open
			}
		}
		return respOK(job)
	})
	f.handle(routeResults, func(r *fakeReq) fakeResp {
		if stmts[r.ID] == f.hangs {
			<-r.Ctx.Done()
			return fakeResp{drop: true}
		}
		return resultPage(r.ID, schemaOf(col("a", "INTEGER")), "", rawRowOf("7"))
	})
	f.handle(routeList, func(r *fakeReq) fakeResp {
		require.NotEmpty(t, r.Query.Get("parentJobId"))
		return respOK(&bq.JobList{Jobs: []*bq.JobListJobs{
			{Statistics: queryJob("", "", 4, nil).Statistics},
			{Statistics: &bq.JobStatistics{}},
			{Statistics: queryJob("", "", 1, nil).Statistics},
		}})
	})

	db, _ := openFake(t, f.fakeBQ, cfg)
	conn, err := db.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	s = &script{}
	end, err = s.start(conn)
	require.NoError(t, err)
	return f, s, conn, end
}

// TestScript_Session verifies that the statements of a script run in one session, in the
// location of the first, and that it's ended.
func TestScript_Session(t *testing.T) {
	for _, dataset := range []string{"ds", ""} {
		cfg := billedConfig()
		cfg.Dataset = dataset
		f, s, conn, end := newScriptFake(t, cfg)

		_, err := conn.ExecContext(t.Context(), "bad")
		require.ErrorContains(t, err, "Syntax error at [1:1]")
		res, err := conn.ExecContext(t.Context(), "INSERT INTO t VALUES (1)")
		require.NoError(t, err)
		n, err := res.RowsAffected()
		require.NoError(t, err)
		require.Equal(t, int64(3), n)

		rows, err := conn.QueryContext(t.Context(), "SELECT 7")
		require.NoError(t, err)
		require.Equal(t, [][]string{{"7"}}, scanAll(t, rows))
		require.Zero(t, s.affected())
		rows, err = conn.QueryContext(t.Context(), "BEGIN INSERT INTO t VALUES (1); END")
		require.NoError(t, err)
		require.Equal(t, [][]string{{"7"}}, scanAll(t, rows))
		require.Equal(t, int64(5), s.affected())

		open, err := s.txOpen(t.Context(), conn)
		require.NoError(t, err)
		require.False(t, open)
		end(t.Context())
		require.Nil(t, s.conn.session)

		require.Empty(t, f.requests(routeQuery), "the fast path has no sessions")
		var stmts []string
		for i, r := range f.requests(routeInsert) {
			var job bq.Job
			r.decode(t, &job)
			q := job.Configuration.Query
			stmts = append(stmts, q.Query)
			props := map[string]string{}
			for _, p := range q.ConnectionProperties {
				props[p.Key] = p.Value
			}
			want := map[string]string{"dataset_project_id": "proj"}
			if i > 0 {
				want["session_id"] = "sess1"
				require.Equal(t, "US", job.JobReference.Location)
			}
			require.Equal(t, want, props)
			require.Equal(t, i == 0, q.CreateSession)
			require.Equal(t, int64(1<<30), q.MaximumBytesBilled)
		}
		require.Equal(t, []string{
			"bad", "INSERT INTO t VALUES (1)", "SELECT 7", "BEGIN INSERT INTO t VALUES (1); END",
			"CALL BQ.ABORT_SESSION()",
		}, stmts)
	}
}

// TestScript_TxOpen verifies that a script that leaves a transaction open is found out, with
// no extra statement if there wasn't one.
func TestScript_TxOpen(t *testing.T) {
	for _, tc := range []struct {
		stmts      []string
		want       bool
		wantProbes int
	}{
		{stmts: []string{"INSERT a"}},
		{stmts: []string{"BEGIN TRANSACTION"}, want: true, wantProbes: 1},
		{stmts: []string{"BEGIN TRANSACTION", "INSERT a"}, want: true, wantProbes: 1},
		{stmts: []string{"BEGIN TRANSACTION", "COMMIT"}, wantProbes: 1},
		{stmts: []string{"BEGIN TRANSACTION", "COMMIT", "INSERT a"}},
	} {
		t.Run(strings.Join(tc.stmts, "; "), func(t *testing.T) {
			f, s, conn, end := newScriptFake(t, testConfig())
			f.txAfter["BEGIN TRANSACTION"], f.txAfter["COMMIT"] = true, false
			for _, stmt := range tc.stmts {
				_, err := conn.ExecContext(t.Context(), stmt)
				require.NoError(t, err)
			}
			got, err := s.txOpen(t.Context(), conn)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.Len(t, f.statements(), len(tc.stmts)+tc.wantProbes)
			end(t.Context())
		})
	}
}

// TestScript_NoSession verifies that nothing is sent to end a session that was never
// created.
func TestScript_NoSession(t *testing.T) {
	f, _, _, end := newScriptFake(t, testConfig())
	end(t.Context())
	require.Empty(t, f.requests(routeInsert))
}

// TestScript_Interrupted verifies that canceling a statement that doesn't end cancels its
// job, and then tries to end the session, without waiting long.
func TestScript_Interrupted(t *testing.T) {
	for _, query := range []bool{false, true} {
		f, s, conn, end := newScriptFake(t, testConfig())
		f.hangs = "SELECT slow"
		f.handle(routeCancel, func(*fakeReq) fakeResp { return respOK(&bq.JobCancelResponse{}) })
		_, err := conn.ExecContext(t.Context(), "BEGIN TRANSACTION")
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(50*time.Millisecond, cancel)
		start := time.Now()
		if query {
			_, err = conn.QueryContext(ctx, f.hangs) //nolint:rowserrcheck,sqlclosecheck // There are no rows.
		} else {
			_, err = conn.ExecContext(ctx, f.hangs)
		}
		require.ErrorIs(t, err, context.Canceled)
		require.Len(t, f.canceled(), 1)

		logCtx, log := logContext(t)
		f.handle(routeInsert, func(*fakeReq) fakeResp {
			return respErr(http.StatusBadRequest, "resourcesExceeded", "Another job is running in the session")
		})
		end(logCtx)
		require.Less(t, time.Since(start), 2*time.Second)
		require.Contains(t, log.String(), "sess1")
		require.Nil(t, s.conn.session)
	}
}

// TestScript_ChildrenUnknown verifies that a block succeeds even if the number of rows that
// it changed can't be read.
func TestScript_ChildrenUnknown(t *testing.T) {
	f, s, conn, end := newScriptFake(t, testConfig())
	f.handle(routeList, func(*fakeReq) fakeResp { return respErr(http.StatusForbidden, "accessDenied", "no") })
	rows, err := conn.QueryContext(t.Context(), "BEGIN END")
	require.NoError(t, err)
	require.Len(t, scanAll(t, rows), 1)
	require.Zero(t, s.affected())
	end(t.Context())
}

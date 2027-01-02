package bigquery

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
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
		"SELECT 1;":                                            query,
		"(SELECT 1);":                                          query,
		"WITH a AS (SELECT 1) SELECT 2":                        query,
		"FROM t |> WHERE a > 1":                                query,
		"GRAPH g MATCH (n) RETURN n":                           query,
		"CALL d.p()":                                           query,
		"EXECUTE IMMEDIATE 'SELECT 1'":                         query,
		"BEGIN SELECT 1; END;":                                 query,
		"IF a THEN SELECT 1; END IF;":                          query,
		"a: LOOP BREAK; END LOOP":                              query,
		"SELECT 1 AS return;":                                  query,
		"SELECT CASE WHEN a THEN return END;":                  query,
		"INSERT INTO t VALUES (1)":                             changes,
		"insert t VALUES (1)":                                  changes,
		"UPDATE t SET a = 1 WHERE b":                           changes,
		"DELETE FROM t WHERE a":                                changes,
		"MERGE t USING u ON a = b WHEN MATCHED THEN DELETE":    changes,
		"TRUNCATE TABLE t":                                     changes,
		"update: LOOP SELECT 1; BREAK; END LOOP update;":       query,
		"insert /* a */ : BEGIN INSERT INTO t VALUES (1); END": query,
		"`delete`: BEGIN SELECT 1; END":                        query,
		"CREATE TABLE t AS SELECT 1":                           {},
		"DECLARE a INT64;":                                     {},
		"SET a = 1;":                                           {},
		"BEGIN TRANSACTION;":                                   {},
		"BEGIN;":                                               {},
		"COMMIT TRANSACTION;":                                  {},
		"CREATE PROCEDURE d.p() BEGIN IF a THEN RETURN; END IF; END;":                                                  query,
		"IF a THEN CREATE OR REPLACE PROCEDURE d.p() BEGIN IF b THEN RETURN; END IF; SELECT 1; END; SELECT 2; END IF;": query,
		"BEGIN CREATE PROCEDURE d.p() BEGIN RETURN; END; END;":                                                         query,
	} {
		got, err := classifyStmt(firstStmt(t, text))
		require.NoError(t, err, text)
		require.Equal(t, want, got, text)
	}

	for _, text := range []string{
		"RETURN", "return;", "IF a THEN RETURN; END IF;", "BEGIN SELECT 1; RETURN; END",
		"WHILE a DO BEGIN RETURN; END; END WHILE", "delete: BEGIN SELECT 1; RETURN; END;",
		"BEGIN CREATE PROCEDURE d.p() BEGIN SELECT 1; END; RETURN; END;",
		"BEGIN CREATE TEMP TABLE t (a INT64); IF a THEN RETURN; END IF; END;",
	} {
		_, err := classifyStmt(firstStmt(t, text))
		require.EqualError(t, err, "RETURN outside a procedure is not supported", text)
	}
}

func TestScriptErrLine(t *testing.T) {
	stmt := sqlsplit.Stmt{Text: "BEGIN\n  SELECT 1;\n  SELECT a;\nEND;", Line: 10}
	for msg, want := range map[string]int{
		"Query error: Unrecognized name: a at [3:10]":                 12,
		"Syntax error: Unexpected keyword at [1:1]":                   10,
		"division by zero: 1 / 0 at [my-proj.my_ds.p:3:3]":            0,
		"bad row at [1:1] at [3:3]":                                   12, // Of a RAISE.
		"bad row at [2:1] at [my-proj.my_ds.p:3:3]":                   0,
		"Unrecognized name: b; failed to parse view 'p.d.v' at [2:3]": 0,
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

	// onHang is called when the client asks for the status of hangs. By then, it knows the
	// job and the session.
	onHang func()

	// refuse returns the error for a job, if it isn't nil and the job is to fail.
	refuse func(q *bq.JobConfigurationQuery) *bq.ErrorProto
}

// abortStmt is the statement that ends a session.
const abortStmt = "CALL BQ.ABORT_SESSION()"

// newScriptFake returns a scriptFake, and a script's connection to it.
func newScriptFake(t *testing.T, cfg config) (f *scriptFake, s *script, conn *sql.Conn, end func(context.Context)) {
	t.Helper()
	f = &scriptFake{fakeBQ: newFakeBQ(t), t: t, txAfter: map[string]bool{}}
	// The handler of a request that the client gave up on can still be running when the next
	// request arrives. This guards what the handlers share.
	var mu sync.Mutex
	stmts := map[string]string{} // By job ID.
	refused := map[string]*bq.ErrorProto{}
	session := &bq.SessionInfo{SessionId: "sess1"}
	f.handle(routeDatasets, func(*fakeReq) fakeResp { return respOK(&bq.DatasetList{}) })
	f.handle(routeInsert, func(r *fakeReq) fakeResp {
		var job bq.Job
		r.decode(t, &job)
		id, q := job.JobReference.JobId, job.Configuration.Query
		mu.Lock()
		defer mu.Unlock()
		stmts[id] = q.Query
		if f.refuse != nil {
			refused[id] = f.refuse(q)
		}
		resp := queryJob(id, "RUNNING", 0, nil)
		resp.Statistics.SessionInfo = session
		return respOK(resp)
	})
	f.handle(routeGet, func(r *fakeReq) fakeResp {
		mu.Lock()
		defer mu.Unlock()
		stmt, ok := stmts[r.ID]
		if !ok {
			return respErr(http.StatusNotFound, "notFound", "Not found: Job "+r.ID)
		}
		if stmt == f.hangs {
			f.onHang()
			job := queryJob(r.ID, "RUNNING", 0, nil)
			job.Statistics.SessionInfo = session
			return respOK(job)
		}
		if refused[r.ID] != nil {
			return respOK(withType(queryJob(r.ID, "DONE", 0, refused[r.ID]), ""))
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
		job.Statistics.SessionInfo = session
		if open, ok := f.txAfter[stmt]; f.inTx || (ok && open) {
			job.Statistics.TransactionInfo = &bq.TransactionInfo{TransactionId: "tx1"}
			if ok {
				f.inTx = open
			}
		}
		return respOK(job)
	})
	f.handle(routeResults, func(r *fakeReq) fakeResp {
		mu.Lock()
		stmt := stmts[r.ID]
		mu.Unlock()
		if stmt == f.hangs {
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
			require.Equal(t, i == 0, q.CreateSession)
			if q.Query == abortStmt {
				// The source's settings can be at odds with those of the script.
				delete(want, "dataset_project_id")
				require.Nil(t, q.DefaultDataset)
			} else {
				require.Equal(t, int64(1<<30), q.MaximumBytesBilled)
				require.Equal(t, dataset != "", q.DefaultDataset != nil)
			}
			require.Equal(t, want, props)
		}
		require.Equal(t, []string{
			"bad", "INSERT INTO t VALUES (1)", "SELECT 7", "BEGIN INSERT INTO t VALUES (1); END",
			abortStmt,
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
			f.txAfter["BEGIN TRANSACTION"], f.txAfter["COMMIT"], f.txAfter[abortStmt] = true, false, false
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
		f.onHang = cancel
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
	require.Equal(t, dialect.RowsAffectedUnsupported, s.affected())
	end(t.Context())
}

// TestScript_ChildrenRetried verifies that a passing failure doesn't lose the number of rows
// that a block changed.
func TestScript_ChildrenRetried(t *testing.T) {
	f, s, conn, end := newScriptFake(t, testConfig())
	f.handle(routeList, func(r *fakeReq) fakeResp {
		if r.N == 2 {
			// The second page can't be read, so both are read again.
			return respErr(http.StatusServiceUnavailable, "backendError", "try again")
		}
		list := &bq.JobList{Jobs: []*bq.JobListJobs{{Statistics: queryJob("", "", 4, nil).Statistics}}}
		if r.Query.Get("pageToken") == "" {
			list.NextPageToken = "p2"
		}
		return respOK(list)
	})
	rows, err := conn.QueryContext(t.Context(), "BEGIN END")
	require.NoError(t, err)
	require.Len(t, scanAll(t, rows), 1)
	require.Equal(t, int64(8), s.affected())
	end(t.Context())
}

// TestScript_FirstInterrupted verifies that sq tries to end the session, and logs its ID,
// even if the statement that created it never ended.
func TestScript_FirstInterrupted(t *testing.T) {
	f, _, conn, end := newScriptFake(t, testConfig())
	f.hangs = "SELECT slow"
	ctx, cancel := context.WithCancel(t.Context())
	f.onHang = cancel
	_, err := conn.ExecContext(ctx, f.hangs)
	require.ErrorIs(t, err, context.Canceled)

	f.refuse = func(*bq.JobConfigurationQuery) *bq.ErrorProto {
		return &bq.ErrorProto{Reason: "resourcesExceeded", Message: "Another job is running. " + errTextSessionBusy}
	}
	logCtx, log := logContext(t)
	end(logCtx)
	require.Equal(t, []string{f.hangs, abortStmt}, f.statements(), "there's no time for a second try")
	require.Contains(t, log.String(), "session_id=sess1")
}

// TestScript_EndSession verifies that a session is ended even if that takes several tries.
func TestScript_EndSession(t *testing.T) {
	busy := &bq.ErrorProto{Reason: "resourcesExceeded", Message: "Another job is running. " + errTextSessionBusy}
	over := &bq.ErrorProto{Reason: "resourcesExceeded", Message: "Session sess1 " + errTextSessionOver}
	denied := &bq.ErrorProto{Reason: "accessDenied", Message: "no"}

	for name, tc := range map[string]struct {
		openTx  bool
		errs    []*bq.ErrorProto // Those of each try.
		want    int
		wantLog bool
	}{
		"no_tx":       {want: 1},
		"open_tx":     {openTx: true, want: 2}, // The first one only ends the transaction.
		"busy":        {openTx: true, errs: []*bq.ErrorProto{nil, busy, busy}, want: 4},
		"over":        {errs: []*bq.ErrorProto{over}, want: 1}, // The script ended it.
		"denied":      {errs: []*bq.ErrorProto{denied}, want: 1, wantLog: true},
		"always_busy": {errs: slices.Repeat([]*bq.ErrorProto{busy}, 1000), wantLog: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, s, conn, end := newScriptFake(t, testConfig())
			f.txAfter["BEGIN TRANSACTION"], f.txAfter[abortStmt] = true, false
			stmt := "INSERT a"
			if tc.openTx {
				stmt = "BEGIN TRANSACTION"
			}
			_, err := conn.ExecContext(t.Context(), stmt)
			require.NoError(t, err)

			tries := 0
			f.refuse = func(*bq.JobConfigurationQuery) (e *bq.ErrorProto) {
				if tries < len(tc.errs) {
					e = tc.errs[tries]
				}
				tries++
				return e
			}
			if name == "always_busy" {
				s.conn.connector.waits.endSession = shortWait
			}
			logCtx, log := logContext(t)
			end(logCtx)
			if tc.want > 0 {
				require.Equal(t, tc.want, tries)
			}
			require.Equal(t, tc.wantLog, strings.Contains(log.String(), "session_id=sess1"), log.String())
		})
	}
}

// TestScript_RateLimit verifies that a statement that BigQuery refuses for now is sent
// again, but only if it changed nothing.
func TestScript_RateLimit(t *testing.T) {
	limited := &bq.ErrorProto{Reason: "rateLimitExceeded", Message: "too many table update operations"}

	t.Run("retried", func(t *testing.T) {
		f, _, conn, end := newScriptFake(t, testConfig())
		f.refuse = func(q *bq.JobConfigurationQuery) *bq.ErrorProto {
			if q.Query == "ALTER a" && len(f.statements()) < 4 {
				return limited
			}
			return nil
		}
		for _, stmt := range []string{"INSERT a", "ALTER a", "INSERT b"} {
			_, err := conn.ExecContext(t.Context(), stmt)
			require.NoError(t, err)
		}
		end(t.Context())
		require.Equal(t, []string{"INSERT a", "ALTER a", "ALTER a", "ALTER a", "INSERT b", abortStmt}, f.statements())
		ids := map[string]bool{}
		for _, r := range f.requests(routeInsert) {
			ids[insertedID(t, r)] = true
		}
		require.Len(t, ids, 6)
	})

	t.Run("gives_up", func(t *testing.T) {
		f, s, conn, _ := newScriptFake(t, testConfig())
		const limit = time.Second // Enough for a third try.
		s.conn.connector.waits.rateLimit = limit
		f.refuse = func(*bq.JobConfigurationQuery) *bq.ErrorProto { return limited }
		start := time.Now()
		_, err := conn.ExecContext(t.Context(), "ALTER a")
		require.ErrorContains(t, err, limited.Message)
		require.GreaterOrEqual(t, time.Since(start), limit)
		require.Greater(t, len(f.statements()), 2)
	})

	t.Run("canceled", func(t *testing.T) {
		f, _, conn, _ := newScriptFake(t, testConfig())
		ctx, cancel := context.WithCancel(t.Context())
		f.refuse = func(*bq.JobConfigurationQuery) *bq.ErrorProto {
			time.AfterFunc(30*time.Millisecond, cancel)
			return limited
		}
		_, err := conn.ExecContext(ctx, "ALTER a")
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("block", func(t *testing.T) {
		f, _, conn, _ := newScriptFake(t, testConfig())
		f.handle(routeGet, func(r *fakeReq) fakeResp {
			job := withType(queryJob(r.ID, "DONE", 0, limited), "SCRIPT")
			job.Statistics.NumChildJobs = 2
			return respOK(job)
		})
		_, err := conn.ExecContext(t.Context(), "BEGIN ALTER a; ALTER a; END")
		require.ErrorContains(t, err, limited.Message)
		require.Len(t, f.statements(), 1, "some of its statements have run")
	})
}

// TestScript_DatasetProject tests a script that sets @@dataset_project_id. The source's own
// settings, which are sent with each statement, mustn't get in its way.
func TestScript_DatasetProject(t *testing.T) {
	const set = "SET @@dataset_project_id = 'other'"
	for _, cfg := range []config{testConfig(), billedConfig()} {
		f, _, conn, end := newScriptFake(t, cfg)
		var isSet bool
		f.refuse = func(q *bq.JobConfigurationQuery) *bq.ErrorProto {
			for _, p := range q.ConnectionProperties {
				require.False(t, isSet && p.Key == propDatasetProject, "it overrides that of the script")
			}
			if isSet && q.DefaultDataset != nil {
				return &bq.ErrorProto{Reason: "invalid", Message: "If default_project ID is set, it " + errTextDatasetProject}
			}
			isSet = isSet || q.Query == set
			return nil
		}
		for _, stmt := range []string{"INSERT a", set, "INSERT b", "INSERT c"} {
			_, err := conn.ExecContext(t.Context(), stmt)
			require.NoError(t, err)
		}
		end(t.Context())
		// Only the first statement after the SET is sent twice.
		require.Equal(t, []string{"INSERT a", set, "INSERT b", "INSERT b", "INSERT c", abortStmt}, f.statements())
	}
}

func TestSetsDatasetProject(t *testing.T) {
	for stmt, want := range map[string]bool{
		"SET @@dataset_project_id = 'p'":                      true,
		"set (a, @@Dataset_Project_ID) = (1, 'p');":           true,
		"BEGIN SELECT 1; SET @@dataset_project_id = 'p'; END": true,
		"SET @@dataset_id = 'd'":                              false,
		"SELECT @@dataset_project_id = 'p'":                   false,
		"SET a = @@dataset_project_id":                        false,
		"UPDATE t SET a = 1 WHERE b = @@dataset_project_id":   false,
		"SELECT 'SET @@dataset_project_id = 1'":               false,
		"SELECT '@@dataset_project_id":                        false,
	} {
		require.Equal(t, want, setsDatasetProject(stmt), stmt)
	}
}

// TestScript_LostResponse verifies that sq waits for a job whose submission got no reply, in
// the session's location, as it does without a session.
func TestScript_LostResponse(t *testing.T) {
	f, _, conn, _ := newScriptFake(t, testConfig())
	f.location = "asia-east1" // A job there is found only with its location.
	insert, get := f.handlers[routeInsert], f.handlers[routeGet]
	_, err := conn.ExecContext(t.Context(), "CREATE a")
	require.NoError(t, err)

	const visibleAfter = 2 * shortWait // More than testWaits.interrupted.
	// The handlers run on different connections, so they share sentAt under a lock.
	var mu sync.Mutex
	var sentAt time.Time
	f.handle(routeInsert, func(r *fakeReq) fakeResp {
		mu.Lock()
		first := sentAt.IsZero()
		if first {
			sentAt = time.Now()
		}
		mu.Unlock()
		if first {
			insert(r)
			return fakeResp{drop: true}
		}
		return respErr(http.StatusConflict, "duplicate", "Already Exists: Job")
	})
	f.handle(routeGet, func(r *fakeReq) fakeResp {
		mu.Lock()
		elapsed := time.Since(sentAt)
		mu.Unlock()
		if elapsed < visibleAfter {
			return respErr(http.StatusNotFound, "notFound", "Not found: Job "+r.ID)
		}
		return get(r)
	})
	res, err := conn.ExecContext(t.Context(), "INSERT a")
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(3), n)
}

// TestScriptSupport_NoStart verifies that ScriptSupport works without its Start, as it has
// to for a statement by itself, and that such a statement has no session, but is waited for
// with a long poll.
func TestScriptSupport_NoStart(t *testing.T) {
	f, s, conn, end := newScriptFake(t, testConfig())
	end(t.Context()) // Without a session from here on.
	s.conn = nil
	require.Equal(t, dialect.RowsAffectedUnsupported, s.affected(), "it isn't known")

	f.handle(routeGet, func(r *fakeReq) fakeResp {
		if r.N == 1 {
			return respOK(queryJob(r.ID, "RUNNING", 0, nil))
		}
		return respOK(queryJob(r.ID, "DONE", 3, nil))
	})
	res, err := conn.ExecContext(t.Context(), "INSERT INTO t VALUES (1)")
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(3), n)
	require.Equal(t, []string{"INSERT INTO t VALUES (1)"}, f.statements())
	require.NotEmpty(t, f.requests(routeResults), "the long poll")
}

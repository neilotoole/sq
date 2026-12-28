package oracle_test

import (
	"bytes"
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/oracle"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestExecScript_BadConn verifies that what a script didn't commit isn't there
// after a statement that makes go-ora mark the connection as bad, or panic. The
// server commits when go-ora closes a connection.
func TestExecScript_BadConn(t *testing.T) {
	t.Parallel()

	const badCursor = "DECLARE\n  c SYS_REFCURSOR;\nBEGIN\n  CLOSE c;\nEND;\n/\n"
	const goOraPanic = "go-ora can't read the server's response: "
	// The function fails at row 300 of a query, which isn't among the first that
	// go-ora gets.
	const function = "CREATE FUNCTION tbl_f(n NUMBER) RETURN NUMBER AS\n  c SYS_REFCURSOR;\nBEGIN\n" +
		"  IF n = 300 THEN\n    CLOSE c;\n  END IF;\n  RETURN n;\nEND;\n/\n"
	raise := func(code string) string {
		return "DECLARE\n  e EXCEPTION;\n  PRAGMA EXCEPTION_INIT(e, -" + code + ");\nBEGIN\n  RAISE e;\nEND;\n/\n"
	}

	testCases := []struct {
		name    string
		setup   string // Statements before the INSERT.
		script  string // What fails.
		wantErr string
	}{
		{"cursor", "", badCursor, "ORA-01001: "},
		{"cursor_label", "", "<<a>>\n" + badCursor, "ORA-01001: "},
		{
			"cursor_call", "CREATE PROCEDURE tbl_p AS\n  c SYS_REFCURSOR;\nBEGIN\n  CLOSE c;\nEND;\n/\n",
			"CALL tbl_p();", "ORA-01001: ",
		},
		{"cursor_first_rows", function, "SELECT tbl_f(299 + LEVEL) FROM dual CONNECT BY LEVEL <= 9;", "ORA-01001: "},
		{"cursor_later_rows", function, "SELECT tbl_f(LEVEL) FROM dual CONNECT BY LEVEL <= 999;", "ORA-01001: "},
		{"not_logged_on", "", raise("1012"), "ORA-01012: "},
		// The server closes the connection.
		{"end_of_file", "", raise("3113"), "connection to the server was lost"},
		{"killed", "", raise("28"), "ORA-00028: "},
		{"varray", "", "SELECT sys.odcinumberlist(1, 2) AS a FROM dual;", goOraPanic},
		{
			"object", "CREATE TYPE tbl_t AS OBJECT (a NUMBER);\n/\n", "SELECT tbl_t(1) AS a FROM dual;",
			goOraPanic,
		},
		{
			"varray_later_rows", "",
			"SELECT CASE WHEN LEVEL > 300 THEN sys.odcinumberlist(1) END AS a FROM dual CONNECT BY LEVEL <= 999;",
			"TTC error: ", // go-ora doesn't panic, but loses its place in the server's response.
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			script := "CREATE TABLE tbl(a NUMBER);\n" + tc.setup +
				"INSERT INTO tbl VALUES (1);\nCOMMIT;\nINSERT INTO tbl VALUES (2);\n" + tc.script
			start := time.Now()
			_, err := st.exec(st.th.Context, script)
			require.Less(t, time.Since(start), time.Minute)
			require.ErrorContains(t, err, " failed (")
			require.Equal(t, 1, st.rowCount(t))
			require.ErrorContains(t, err, tc.wantErr)
			requireNoLocks(t, st)
		})
	}
}

// TestConn_RunsOnce verifies that a statement without a script runs once, and that
// the error has the reason, if go-ora takes the error for a bad connection.
// database/sql runs a statement again if the error is ErrBadConn.
func TestConn_RunsOnce(t *testing.T) {
	t.Parallel()
	const lost = "connection to the server was lost"
	const autonomous = "PRAGMA AUTONOMOUS_TRANSACTION;\n"
	const insert = "BEGIN\n  INSERT INTO tbl VALUES (1);\n  COMMIT;\n  RAISE e;\nEND;"
	exception := func(code string) string {
		return "  e EXCEPTION;\n  PRAGMA EXCEPTION_INIT(e, -" + code + ");\n"
	}
	function := func(code string) string {
		return "CREATE FUNCTION tbl_f RETURN NUMBER AS\n" + exception(code) + autonomous + insert
	}
	procedure := func(code string) string {
		return "CREATE PROCEDURE tbl_p AS\n" + exception(code) + insert
	}

	testCases := []struct {
		name    string
		setup   string
		stmt    string
		wantErr string
	}{
		{"block", "", "DECLARE\n" + exception("1001") + insert, "ORA-01001: "},
		{"call", procedure("1001"), "CALL tbl_p()", "ORA-01001: "},
		{"call_killed", procedure("28"), "CALL tbl_p()", "ORA-00028: "},
		{"call_not_logged_on", procedure("1012"), "CALL tbl_p()", "ORA-01012: "},
		// The server closes the connection.
		{"block_end_of_file", "", "DECLARE\n" + exception("3113") + insert, lost},
		{"call_end_of_file", procedure("3113"), "CALL tbl_p()", lost},
		{"select", function("1001"), "SELECT tbl_f() FROM dual", "ORA-01001: "},
		{"select_killed", function("28"), "SELECT tbl_f() FROM dual", "ORA-00028: "},
		{"select_not_logged_on", function("1012"), "SELECT tbl_f() FROM dual", "ORA-01012: "},
		{
			"with", "", "WITH FUNCTION f RETURN NUMBER IS\n" + exception("1012") + autonomous + insert +
				"\nSELECT f() FROM dual", "ORA-01012: ",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			run := func(stmt string) error {
				stmt = strings.ReplaceAll(stmt, "tbl", st.tbl)
				mode, err := st.grip.SQLDriver().Dialect().ExecModeFor(stmt)
				require.NoError(t, err)
				if mode == dialect.ExecModeQuery {
					_, err = st.th.QuerySQL(st.grip.Source(), nil, stmt)
					return err
				}
				_, err = libsq.ExecSQL(st.th.Context, st.grip, nil, stmt)
				return err
			}
			require.NoError(t, run("CREATE TABLE tbl(a NUMBER)"))
			if tc.setup != "" {
				require.NoError(t, run(tc.setup))
			}
			err := run(tc.stmt)
			require.ErrorContains(t, err, tc.wantErr)
			require.NotErrorIs(t, err, sqldriver.ErrBadConn)
			require.Equal(t, 1, st.rowCount(t))
		})
	}
}

// TestConn_ClosedWhileIdle verifies what happens to a statement on a connection that
// the server closed after the last one. A SELECT runs again on a new connection.
func TestConn_ClosedWhileIdle(t *testing.T) {
	t.Parallel()
	st := newScriptTest(t)
	_, err := st.db.ExecContext(st.th.Context, "CREATE TABLE "+st.tbl+"(a NUMBER)")
	require.NoError(t, err)
	db, proxy := openCutProxy(t, st)

	for _, query := range []string{"SELECT 7 FROM dual", "/* a */ SELECT 7 FROM dual", "(SELECT 7 FROM dual)"} {
		require.NoError(t, db.PingContext(st.th.Context))
		proxy.closeWrite(t)
		var got int
		require.NoError(t, db.QueryRowContext(st.th.Context, query).Scan(&got), query)
		require.Equal(t, 7, got)
	}

	require.NoError(t, db.PingContext(st.th.Context))
	proxy.closeWrite(t)
	_, err = db.ExecContext(st.th.Context, "INSERT INTO "+st.tbl+" VALUES (1)")
	require.EqualError(t, err, "connection to the server was lost")
	require.Zero(t, st.rowCount(t))
	require.NoError(t, db.PingContext(st.th.Context)) // It's a new connection.
}

// TestConn_ResetWhileRunning verifies that a statement doesn't run again if the
// connection is reset while it runs, and that the connection isn't used again.
func TestConn_ResetWhileRunning(t *testing.T) {
	t.Parallel()
	for name, stmt := range map[string]string{
		"select": "SELECT tbl_f() FROM dual",
		"exec":   "DECLARE\n  n NUMBER;\nBEGIN\n  n := tbl_f();\nEND;",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := newScriptTest(t)
			for _, setup := range []string{
				"CREATE TABLE tbl(a NUMBER)",
				"CREATE TABLE tbl_stop(a NUMBER)",
				// After the COMMIT, the function waits until tbl_stop has a row.
				"CREATE FUNCTION tbl_f RETURN NUMBER AS\n  PRAGMA AUTONOMOUS_TRANSACTION;\n  stopped NUMBER;\nBEGIN\n" +
					"  INSERT INTO tbl VALUES (1);\n  COMMIT;\n  FOR i IN 1..900 LOOP\n" +
					"    SELECT count(*) INTO stopped FROM tbl_stop;\n    EXIT WHEN stopped > 0;\n" +
					"    DBMS_SESSION.SLEEP(0.1);\n  END LOOP;\n  RETURN 1;\nEND;",
			} {
				_, err := st.db.ExecContext(st.th.Context, strings.ReplaceAll(setup, "tbl", st.tbl))
				require.NoError(t, err)
			}
			db, proxy := openCutProxy(t, st)

			errCh := make(chan error, 1)
			go func() {
				stmt := strings.ReplaceAll(stmt, "tbl", st.tbl)
				if name == "select" {
					var n int
					errCh <- db.QueryRowContext(st.th.Context, stmt).Scan(&n)
					return
				}
				_, err := db.ExecContext(st.th.Context, stmt)
				errCh <- err
			}()
			require.Eventually(t, func() bool { return st.rowCount(t) > 0 }, time.Minute, 50*time.Millisecond)
			proxy.reset(t)
			err := <-errCh
			_, stopErr := st.db.ExecContext(st.th.Context, "INSERT INTO "+st.tbl+"_stop VALUES (1)")
			require.NoError(t, stopErr)
			require.ErrorContains(t, err, "connection to the server was lost: ")
			require.NotErrorIs(t, err, sqldriver.ErrBadConn)
			require.NoError(t, db.PingContext(st.th.Context)) // It's a new connection.
			require.Equal(t, 1, st.rowCount(t))
		})
	}
}

// TestConn_TxAfterError verifies that a transaction can go on after an error that
// makes go-ora mark the connection as bad, but that the server doesn't end it for.
func TestConn_TxAfterError(t *testing.T) {
	t.Parallel()
	st := newScriptTest(t)
	_, err := st.db.ExecContext(st.th.Context, "CREATE TABLE "+st.tbl+"(a NUMBER)")
	require.NoError(t, err)
	tx, err := st.db.BeginTx(st.th.Context, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	insert := "INSERT INTO " + st.tbl + " VALUES (1)"
	_, err = tx.ExecContext(st.th.Context, insert)
	require.NoError(t, err)
	_, err = tx.ExecContext(st.th.Context, "DECLARE\n  c SYS_REFCURSOR;\nBEGIN\n  CLOSE c;\nEND;")
	require.ErrorContains(t, err, "ORA-01001: ")
	_, err = tx.ExecContext(st.th.Context, insert)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	require.Equal(t, 2, st.rowCount(t))
}

// requireNoLocks requires that no session has uncommitted changes to st.tbl.
func requireNoLocks(t *testing.T, st *scriptTest) {
	t.Helper()
	// If go-ora can't tell the server to roll back, that takes a moment.
	conn, err := st.db.Conn(st.th.Context)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	tx, err := conn.BeginTx(st.th.Context, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, tx.Rollback()) }()
	_, err = tx.ExecContext(st.th.Context, "LOCK TABLE "+st.tbl+" IN EXCLUSIVE MODE WAIT 30")
	require.NoError(t, err)
}

// TestQuery_Panic verifies that a query isn't a crash if go-ora panics, and that
// the connection isn't used again.
func TestQuery_Panic(t *testing.T) {
	t.Parallel()
	st := newScriptTest(t)
	st.db.SetMaxOpenConns(1)
	for range 2 {
		_, err := st.th.QuerySQL(st.grip.Source(), st.db, "SELECT sys.odcinumberlist(1, 2) AS a FROM dual")
		require.ErrorContains(t, err, "go-ora can't read the server's response: ")
		sink, err := st.th.QuerySQL(st.grip.Source(), st.db, "SELECT 'x' AS a FROM dual")
		require.NoError(t, err)
		require.Equal(t, "x", sink.Recs[0][0])
	}
}

// TestExecScript_ConnLost verifies that a script ends soon if the server doesn't
// answer any more, and that the server then rolls back.
func TestExecScript_ConnLost(t *testing.T) {
	shortenCloseTimeout(t)

	const block = "BEGIN\n  UPDATE tbl SET a = 3; -- LOST\nEND;\n/\n"
	const update = "UPDATE /* LOST */ tbl SET a = 3;"
	testCases := []struct {
		name    string
		script  string
		silent  bool // The network connection stays open.
		wantErr string
	}{
		{"query_closed", block, false, "connection to the server was lost"},
		{"exec_closed", update, false, "connection to the server was lost"},
		{"query_silent", block, true, context.Canceled.Error()},
		{"exec_silent", update, true, context.Canceled.Error()},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			st := newScriptTest(t)
			_, err := st.exec(st.th.Context, "CREATE TABLE tbl(a NUMBER);")
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(st.th.Context)
			defer cancel()
			st.grip = openProxied(t, st, func(addr string) string {
				return startProxy(t, addr, "LOST", tc.silent, cancel)
			})

			start := time.Now()
			_, err = st.exec(ctx, "INSERT INTO tbl VALUES (2);\n"+tc.script)
			require.ErrorContains(t, err, tc.wantErr)
			require.Less(t, time.Since(start), 20*time.Second)
			require.Zero(t, st.rowCount(t))
			requireNoLocks(t, st)
		})
	}
}

// openProxied opens the source of st through a proxy. Arg start starts that for the
// server at addr, and returns its address.
func openProxied(t *testing.T, st *scriptTest, start func(addr string) string) driver.Grip {
	t.Helper()
	src := st.th.Source(sakila.Ora).Clone()
	loc, err := url.Parse(src.Location.Reveal())
	require.NoError(t, err)
	loc.Host = start(loc.Host)
	src.Handle += "_proxy"
	src.Location = location.Parse(src.Type(), loc.String())
	return st.th.Open(st.th.Add(src))
}

// cutProxy is a proxy for a server, whose current connection to the client can be
// cut.
type cutProxy struct {
	mu     sync.Mutex
	client *net.TCPConn // The last one.
	closed net.Conn     // The last one that closeWrite closed.
}

// openCutProxy opens the source of st through a cutProxy. The returned db has at
// most one connection.
func openCutProxy(t *testing.T, st *scriptTest) (*sql.DB, *cutProxy) {
	t.Helper()
	p := &cutProxy{}
	grip := openProxied(t, st, func(addr string) string {
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = lis.Close() })
		go func() {
			for {
				client, err := lis.Accept()
				if err != nil {
					return
				}
				p.mu.Lock()
				p.client = client.(*net.TCPConn)
				p.mu.Unlock()
				go p.serve(client, addr)
			}
		}()
		return lis.Addr().String()
	})
	db, err := grip.DB(st.th.Context)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	return db, p
}

func (p *cutProxy) serve(client net.Conn, addr string) {
	defer func() { _ = client.Close() }()
	server, err := net.Dial("tcp", addr)
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	go func() { _, _ = io.Copy(client, server) }()
	buf := make([]byte, 64*1024)
	for {
		n, err := client.Read(buf)
		if err != nil {
			return
		}
		p.mu.Lock()
		closed := p.closed == client
		p.mu.Unlock()
		if closed {
			continue
		}
		if _, err = server.Write(buf[:n]); err != nil {
			return
		}
	}
}

// closeWrite closes the connection as a server does, other than that the proxy still
// reads what the client sends, and discards it. Otherwise, that could cause a reset.
func (p *cutProxy) closeWrite(t *testing.T) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = p.client
	require.NoError(t, p.client.CloseWrite())
}

// reset resets the connection.
func (p *cutProxy) reset(t *testing.T) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	require.NoError(t, p.client.SetLinger(0))
	require.NoError(t, p.client.Close())
}

// shortenCloseTimeout changes CloseTimeout for t, which must not be parallel.
func shortenCloseTimeout(t *testing.T) {
	t.Helper()
	timeout := *oracle.CloseTimeout
	*oracle.CloseTimeout = time.Second
	t.Cleanup(func() { *oracle.CloseTimeout = timeout })
}

// TestExecScript_CancelRows verifies that sq stops waiting for the next rows of a
// query when the script is canceled.
func TestExecScript_CancelRows(t *testing.T) {
	shortenCloseTimeout(t)
	st := newScriptTest(t)
	// From row 100, which isn't among the first that go-ora gets, the function waits
	// until tbl_stop has a row.
	_, err := st.exec(st.th.Context, "CREATE TABLE tbl(a NUMBER);\nCREATE TABLE tbl_stop(a NUMBER);\n"+
		"CREATE FUNCTION tbl_f(n NUMBER) RETURN NUMBER AS\n  stopped NUMBER;\nBEGIN\n"+
		"  FOR i IN 1..600 LOOP\n    SELECT count(*) INTO stopped FROM tbl_stop;\n"+
		"    EXIT WHEN n < 100 OR stopped > 0;\n    DBMS_SESSION.SLEEP(0.1);\n  END LOOP;\n  RETURN n;\nEND;\n")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(st.th.Context)
	defer cancel()
	st.onQuery = func() { time.AfterFunc(500*time.Millisecond, cancel) }
	start := time.Now()
	_, err = st.exec(ctx, "INSERT INTO tbl VALUES (1);\nSELECT tbl_f(LEVEL) FROM dual CONNECT BY LEVEL <= 200;")
	elapsed := time.Since(start)
	st.th.ExecSQL(st.grip.Source(), "INSERT INTO "+st.tbl+"_stop VALUES (1)")
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, elapsed, 20*time.Second)
	require.Zero(t, st.rowCount(t))
	requireNoLocks(t, st)
}

// startProxy starts a proxy for the server at addr, and returns its address. Once a
// client sends something with marker in it, that client gets no more from the
// server. If silent is true, onSilent is called. Otherwise, the connections are
// closed.
func startProxy(t *testing.T, addr, marker string, silent bool, onSilent func()) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = lis.Close() })

	serve := func(client net.Conn) {
		defer func() { _ = client.Close() }()
		server, err := net.Dial("tcp", addr)
		if err != nil {
			return
		}
		defer func() { _ = server.Close() }()
		go func() {
			_, _ = io.Copy(client, server)
			_ = client.Close()
		}()
		buf := make([]byte, 64*1024)
		for {
			n, err := client.Read(buf)
			if err != nil {
				return
			}
			if bytes.Contains(buf[:n], []byte(marker)) {
				if silent {
					onSilent()
					_, _ = io.Copy(io.Discard, client) // Until the client closes it.
				}
				return
			}
			if _, err = server.Write(buf[:n]); err != nil {
				return
			}
		}
	}
	go func() {
		for {
			client, err := lis.Accept()
			if err != nil {
				return
			}
			go serve(client)
		}
	}()
	return lis.Addr().String()
}

// TestConn_Schema verifies that a connection has the schema of its source, which is
// what a script starts with.
func TestConn_Schema(t *testing.T) {
	t.Parallel()
	st := newScriptTest(t)
	src := st.th.Source(sakila.Ora).Clone()
	src.Handle += "_schema"
	src.Schema = "sys"
	db, err := st.th.Open(st.th.Add(src)).DB(st.th.Context)
	require.NoError(t, err)
	for want, db := range map[string]*sql.DB{"": st.db, "SYS": db} {
		conn, err := db.Conn(st.th.Context)
		require.NoError(t, err)
		require.NoError(t, conn.Raw(func(driverConn any) error {
			require.Equal(t, want, oracle.ConnSchema(driverConn))
			return nil
		}))
		require.NoError(t, conn.Close())
	}
}

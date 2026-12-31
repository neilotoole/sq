package sqlserver_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/drivers/sqlserver"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// lockTable locks st's table "locked", so that a statement that uses it waits. The returned func
// returns true if one does.
func (st *scriptTest) lockTable(t *testing.T) (isWaiting func() bool) {
	t.Helper()
	_, err := st.db.ExecContext(st.th.Context, "CREATE TABLE "+st.name+"..locked (a INT); "+
		"INSERT INTO "+st.name+"..locked VALUES (7)")
	require.NoError(t, err)
	locker, err := st.db.Conn(st.th.Context)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, locker.Close()) })
	var id int
	require.NoError(t, locker.QueryRowContext(st.th.Context, "BEGIN TRANSACTION; SELECT @@SPID FROM "+
		st.name+"..locked WITH (TABLOCKX, HOLDLOCK)").Scan(&id))
	t.Cleanup(func() {
		_, err := locker.ExecContext(context.WithoutCancel(st.th.Context), "ROLLBACK")
		require.NoError(t, err)
	})

	return func() bool {
		var n int
		require.NoError(t, st.db.QueryRowContext(st.th.Context,
			"SELECT COUNT(*) FROM sys.dm_exec_requests WHERE blocking_session_id = @p1", id).Scan(&n))
		return n > 0
	}
}

// TestCancel verifies that canceling a statement stops it on the server, and that the error says so
// if the statement can have saved something.
func TestCancel(t *testing.T) {
	exec := func(stmt string, args ...any) func(context.Context, *scriptTest, *sql.Conn) error {
		return func(ctx context.Context, st *scriptTest, conn *sql.Conn) error {
			_, err := libsq.ExecSQL(ctx, st.grip, conn, stmt, args...)
			return err
		}
	}
	query := func(stmt string) func(context.Context, *scriptTest, *sql.Conn) error {
		return func(ctx context.Context, st *scriptTest, conn *sql.Conn) error {
			recw := output.NewRecordWriterAdapter(ctx, &testh.RecordSink{})
			return libsq.QuerySQL(ctx, st.grip, conn, recw, nil, stmt)
		}
	}
	script := func(script string) func(context.Context, *scriptTest, *sql.Conn) error {
		return func(ctx context.Context, st *scriptTest, _ *sql.Conn) error {
			_, err := libsq.ExecScript(ctx, st.grip,
				strings.NewReader("USE "+st.name+"\nGO\n"+script), st.opts())
			return err
		}
	}

	testCases := []struct {
		run  func(ctx context.Context, st *scriptTest, conn *sql.Conn) error
		name string

		// wantRows is the number of rows in table t afterwards.
		wantRows    int64
		wantUnknown bool
	}{
		{name: "select", run: query("SELECT * FROM locked")},
		{name: "exec_select", run: exec("SELECT * FROM locked")},
		{name: "insert", run: exec("INSERT INTO t SELECT a FROM locked"), wantUnknown: true},
		{name: "args", run: exec("INSERT INTO t SELECT a FROM locked WHERE a <> @p1", 1), wantUnknown: true},
		{name: "output", run: query("INSERT INTO t OUTPUT inserted.a SELECT a FROM locked"), wantUnknown: true},
		{name: "select_into", run: exec("SELECT * INTO u FROM locked"), wantUnknown: true},
		{
			name: "several", run: exec("INSERT INTO t VALUES (1) SELECT * FROM locked"),
			wantRows: 1, wantUnknown: true,
		},
		{
			name: "after_result", run: query("SELECT 1 INSERT INTO t VALUES (1) SELECT * FROM locked"),
			wantRows: 1, wantUnknown: true,
		},
		{
			name: "tx",
			run: func(ctx context.Context, st *scriptTest, conn *sql.Conn) error {
				tx, err := conn.BeginTx(st.th.Context, nil)
				require.NoError(t, err)
				defer func() { require.NoError(t, tx.Rollback()) }()
				_, err = libsq.ExecSQL(ctx, st.grip, tx, "INSERT INTO t VALUES (1) INSERT INTO t SELECT a FROM locked")
				return err
			},
		},
		{
			name: "tx_commits",
			run: func(ctx context.Context, st *scriptTest, conn *sql.Conn) error {
				tx, err := conn.BeginTx(st.th.Context, nil)
				require.NoError(t, err)
				defer func() { _ = tx.Rollback() }()
				_, err = libsq.ExecSQL(ctx, st.grip, tx, "INSERT INTO t VALUES (1) COMMIT INSERT INTO t SELECT a FROM locked")
				return err
			},
			wantRows: 1, wantUnknown: true,
		},
		{name: "script_select", run: script("SELECT * FROM locked")},
		{name: "script_insert", run: script("INSERT INTO t SELECT a FROM locked"), wantUnknown: true},
		{
			name: "script_several", run: script("INSERT INTO t VALUES (1) SELECT * FROM locked"),
			wantRows: 1, wantUnknown: true,
		},
		{
			name: "script_tx",
			run:  script("BEGIN TRANSACTION INSERT INTO t VALUES (1)\nGO\nINSERT INTO t SELECT a FROM locked"),
		},
		{
			name: "script_implicit_tx",
			run:  script("SET IMPLICIT_TRANSACTIONS ON\nGO\nINSERT INTO t VALUES (1) INSERT INTO t SELECT a FROM locked"),
		},
		{
			name: "script_late_tx",
			run: script("INSERT INTO t VALUES (1)\nBEGIN TRANSACTION\nINSERT INTO t VALUES (2)\n" +
				"INSERT INTO t SELECT a FROM locked"),
			wantRows: 1, wantUnknown: true,
		},
	}

	st := newScriptTest(t)
	isWaiting := st.lockTable(t)
	_, err := st.db.ExecContext(st.th.Context, "CREATE TABLE "+st.name+"..t (a INT)")
	require.NoError(t, err)

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := st.db.ExecContext(st.th.Context, "DELETE FROM "+st.name+"..t")
			require.NoError(t, err)
			conn, err := st.db.Conn(st.th.Context)
			require.NoError(t, err)
			defer func() {
				_, err = conn.ExecContext(st.th.Context, "USE sakila")
				require.NoError(t, err)
				require.NoError(t, conn.Close())
			}()
			_, err = conn.ExecContext(st.th.Context, "USE "+st.name)
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(st.th.Context)
			defer cancel()
			errCh := make(chan error, 1)
			go func() { errCh <- tc.run(ctx, st, conn) }()
			require.Eventually(t, isWaiting, 30*time.Second, 20*time.Millisecond)
			cancel()
			select {
			case err = <-errCh:
			case <-time.After(30 * time.Second):
				require.Fail(t, "statement not canceled")
			}
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, tc.wantUnknown, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
			require.False(t, isWaiting())
			require.Equal(t, tc.wantRows, st.rowCount(t))

			// The connection is still usable.
			var one int
			require.NoError(t, conn.QueryRowContext(st.th.Context, "SELECT 1").Scan(&one))
		})
	}
}

// silentProxy is a proxy for a server. It can stop passing on what the server sends.
type silentProxy struct {
	addr string

	// silent is true if the client gets nothing more from the server.
	silent atomic.Bool

	// deaf is true if the proxy has stopped reading from the client.
	deaf atomic.Bool

	mu sync.Mutex // For the fields below.

	// onText is called once, when the client sends a packet with text.
	onText func()
	text   []byte
}

func newSilentProxy(t *testing.T, server string) *silentProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	p := &silentProxy{addr: ln.Addr().String()}
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(client, server)
		}
	}()
	return p
}

// on has fn called when the client sends a packet with text.
func (p *silentProxy) on(text string, fn func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text, p.onText = nil, fn
	for _, c := range utf16.Encode([]rune(text)) {
		p.text = binary.LittleEndian.AppendUint16(p.text, c)
	}
}

func (p *silentProxy) serve(client net.Conn, addr string) {
	defer client.Close()
	server, err := net.Dial("tcp", addr)
	if err != nil {
		return
	}
	defer server.Close()

	go func() {
		defer client.Close()
		for {
			packet, err := readPacket(server)
			for err == nil && p.silent.Load() {
				time.Sleep(10 * time.Millisecond)
			}
			if err == nil {
				_, err = client.Write(packet)
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		for p.deaf.Load() {
			time.Sleep(10 * time.Millisecond)
		}
		packet, err := readPacket(client)
		if err != nil {
			return
		}
		p.mu.Lock()
		if p.onText != nil && bytes.Contains(packet, p.text) {
			p.onText()
			p.onText = nil
		}
		p.mu.Unlock()
		if _, err = server.Write(packet); err != nil {
			return
		}
	}
}

// proxyTest has a source whose server is behind proxy.
type proxyTest struct {
	*scriptTest
	proxy *silentProxy
	drvr  driver.SQLDriver
	grace *shutdown.Grace
	open  func() (driver.Grip, *sql.DB)
}

const proxyCancelLimit = 2 * time.Second

func newProxyTest(t *testing.T) *proxyTest {
	t.Helper()
	pt := &proxyTest{scriptTest: newScriptTest(t), grace: shutdown.New()}
	src := proxySource(t, pt.th.Source(sakila.MS), func(server string) string {
		pt.proxy = newSilentProxy(t, server)
		return pt.proxy.addr
	})
	src.Catalog = pt.name
	pt.drvr = sqlserver.NewDriver(lgt.New(t), pt.grace, proxyCancelLimit)
	pt.open = func() (driver.Grip, *sql.DB) {
		grip, err := pt.drvr.Open(pt.th.Context, src, driver.ModeReadWrite)
		require.NoError(t, err)
		t.Cleanup(func() { _ = grip.Close() })
		db, err := grip.DB(pt.th.Context)
		require.NoError(t, err)
		return grip, db
	}
	_, err := pt.db.ExecContext(pt.th.Context, "CREATE TABLE "+pt.name+"..t (a INT IDENTITY, b INT)")
	require.NoError(t, err)
	return pt
}

// TestCancel_Silent verifies that if the server doesn't answer to the cancellation, the driver waits
// for a limited time: longer for a write, unless the write is in a transaction.
func TestCancel_Silent(t *testing.T) {
	const readLimit = time.Second
	const mark = "/* mark */ "

	testCases := []struct {
		run         func(ctx context.Context, grip driver.Grip, db *sql.DB) error
		name        string
		wantWait    time.Duration
		deaf        bool
		wantUnknown bool
	}{
		{
			name: "read", wantWait: readLimit,
			run: func(ctx context.Context, grip driver.Grip, db *sql.DB) error {
				_, err := libsq.ExecSQL(ctx, grip, db, mark+"SELECT 1")
				return err
			},
		},
		{
			name: "write", wantWait: proxyCancelLimit, wantUnknown: true,
			run: func(ctx context.Context, grip driver.Grip, db *sql.DB) error {
				_, err := libsq.ExecSQL(ctx, grip, db, mark+"INSERT INTO t (b) VALUES (1)")
				return err
			},
		},
		{
			name: "script", wantWait: proxyCancelLimit, wantUnknown: true,
			run: func(ctx context.Context, grip driver.Grip, _ *sql.DB) error {
				_, err := libsq.ExecScript(ctx, grip, strings.NewReader(mark+"INSERT INTO t (b) VALUES (1)"),
					(&scriptTest{th: &testh.Helper{Context: ctx}}).opts())
				return err
			},
		},
		{
			name: "tx", wantWait: readLimit,
			run: func(ctx context.Context, grip driver.Grip, db *sql.DB) error {
				tx, err := db.BeginTx(context.WithoutCancel(ctx), nil)
				if err != nil {
					return err
				}
				defer func() { _ = tx.Rollback() }()
				_, err = libsq.ExecSQL(ctx, grip, tx, mark+"INSERT INTO t (b) VALUES (1)")
				return err
			},
		},
		{
			// The client can't send all of the statement, so the server doesn't run it.
			name: "sending", wantWait: proxyCancelLimit, deaf: true,
			run: func(ctx context.Context, _ driver.Grip, db *sql.DB) error {
				// Not with libsq.ExecSQL, which logs the statement.
				_, err := db.ExecContext(ctx, mark+"INSERT INTO t (b) VALUES (1)"+strings.Repeat(" ", 6_000_000))
				return err
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			pt := newProxyTest(t)
			grip, db := pt.open()
			ctx, cancel := context.WithCancel(pt.th.Context)
			defer cancel()
			var canceled time.Time
			pt.proxy.on(mark, func() {
				pt.proxy.silent.Store(true)
				pt.proxy.deaf.Store(tc.deaf)
				time.AfterFunc(200*time.Millisecond, func() {
					canceled = time.Now()
					cancel()
				})
			})
			err := tc.run(ctx, grip, db)
			<-ctx.Done()
			took := time.Since(canceled)
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, tc.wantUnknown, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
			// With -race, it can take a second to read the large statement.
			require.InDelta(t, tc.wantWait.Seconds()+0.7, took.Seconds(), 0.8)
		})
	}
}

// TestCancel_Connect verifies that connecting can be canceled if the server doesn't answer.
func TestCancel_Connect(t *testing.T) {
	pt := newProxyTest(t)
	_, db := pt.open()
	first, err := db.Conn(pt.th.Context)
	require.NoError(t, err)
	defer func() { _ = first.Close() }()

	pt.proxy.silent.Store(true)
	ctx, cancel := context.WithCancel(pt.th.Context)
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	_, err = db.Conn(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, time.Since(start), 2*time.Second)
}

// TestCancel_Rollback verifies that a rollback doesn't take long once the user has interrupted sq.
func TestCancel_Rollback(t *testing.T) {
	pt := newProxyTest(t)
	_, db := pt.open()
	tx, err := db.BeginTx(pt.th.Context, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(pt.th.Context, "INSERT INTO t (b) VALUES (1)")
	require.NoError(t, err)

	pt.proxy.silent.Store(true)
	force := make(chan os.Signal)
	waited := make(chan error, 1)
	time.AfterFunc(200*time.Millisecond, func() { waited <- pt.grace.Wait(force) })
	start := time.Now()
	require.NoError(t, tx.Rollback())
	require.InDelta(t, 1.2, time.Since(start).Seconds(), 0.5)
	force <- os.Interrupt
	require.Error(t, <-waited)
	require.Eventually(t, func() bool { return pt.rowCount(t) == 0 }, 10*time.Second, 50*time.Millisecond)
}

// TestCancel_Truncate verifies that Truncate also resets the identity column if it's canceled after
// it has deleted the rows.
func TestCancel_Truncate(t *testing.T) {
	for _, silent := range []bool{false, true} {
		t.Run("silent_"+map[bool]string{true: "yes", false: "no"}[silent], func(t *testing.T) {
			pt := newProxyTest(t)
			grip, _ := pt.open()
			_, err := pt.db.ExecContext(pt.th.Context, "INSERT INTO "+pt.name+"..t (b) VALUES (1), (2), (3)")
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(pt.th.Context)
			defer cancel()
			pt.proxy.on(", RESEED", func() {
				pt.proxy.silent.Store(silent)
				cancel()
			})
			affected, err := pt.drvr.Truncate(ctx, grip.Source(), "t", true)
			require.Error(t, ctx.Err(), "%+v", err)
			require.Equal(t, int64(3), affected, "%+v", err)
			require.Zero(t, pt.rowCount(t))
			if silent {
				require.True(t, errz.Has[*driver.CanceledWriteError](err), "%+v", err)
				return
			}
			require.NoError(t, err)
			var next int64
			require.NoError(t, pt.db.QueryRowContext(pt.th.Context,
				"INSERT INTO "+pt.name+"..t (b) OUTPUT inserted.a VALUES (1)").Scan(&next))
			require.LessOrEqual(t, next, int64(2))
		})
	}
}

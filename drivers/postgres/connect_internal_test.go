package postgres

import (
	"context"
	"database/sql"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// TestDoOpen_schemaConcurrentConns checks that connections that open at the same
// time each report the result of setting their own search_path. They once shared
// an error variable: under the race detector, this test then fails every time.
func TestDoOpen_schemaConcurrentConns(t *testing.T) {
	const conns = 16
	srvr := newSearchPathServer(t, conns)

	src := &source.Source{
		Handle: "@pg",
		// The simple protocol keeps searchPathServer simple.
		Location: location.Parse(drivertype.Pg,
			"postgres://alice@"+srvr.addr+"/db?sslmode=disable&default_query_exec_mode=simple_protocol"),
		Schema: "reports",
	}

	db, err := (&driveri{log: lg.Discard()}).doOpen(t.Context(), src)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	db.SetMaxOpenConns(0)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	got := make([]error, conns)
	open := make([]*sql.Conn, conns)
	var wg sync.WaitGroup
	for i := range conns {
		wg.Go(func() { open[i], got[i] = db.Conn(ctx) })
	}
	wg.Wait()

	var failed int
	for i, err := range got {
		if err != nil {
			require.ErrorContains(t, err, "permission denied")
			failed++
			continue
		}
		require.NoError(t, open[i].Close())
	}
	// The server refuses every second SET.
	require.Equal(t, conns/2, failed)

	// The connections that failed must not stay open until db is closed. pgx left
	// them open before v5.14.0.
	require.Eventually(t, func() bool { return srvr.refusedClosed.Load() == conns/2 },
		10*time.Second, 10*time.Millisecond)
}

// searchPathServer is a fake Postgres server that can only show and set the
// search_path. It answers no SET until it has received conns of them, so that the
// clients handle the answers at the same time. It refuses every second one.
type searchPathServer struct {
	addr   string
	allSet chan struct{}
	conns  int64
	sets   atomic.Int64

	// refusedClosed is the number of connections that the client has closed after
	// their SET was refused.
	refusedClosed atomic.Int64
}

func newSearchPathServer(t *testing.T, conns int) *searchPathServer {
	t.Helper()
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	s := &searchPathServer{addr: lis.Addr().String(), allSet: make(chan struct{}), conns: int64(conns)}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, err := lis.Accept()
			if err != nil {
				return // The listener is closed.
			}
			wg.Go(func() {
				defer func() { _ = conn.Close() }()
				// Don't wait forever if the client leaves a connection open.
				defer context.AfterFunc(t.Context(), func() { _ = conn.Close() })()
				s.serve(t, conn)
			})
		}
	})
	t.Cleanup(func() {
		_ = lis.Close()
		wg.Wait()
	})
	return s
}

// serve answers conn's queries until either side closes the connection.
func (s *searchPathServer) serve(t *testing.T, conn net.Conn) {
	t.Helper()
	be := pgproto3.NewBackend(conn, conn)
	if _, err := be.ReceiveStartupMessage(); err != nil {
		return
	}
	be.Send(&pgproto3.AuthenticationOk{})
	// The client needs these to use the simple protocol.
	be.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
	be.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})

	var refused bool
	defer func() {
		if refused && t.Context().Err() == nil {
			s.refusedClosed.Add(1)
		}
	}()
	for {
		be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		if err := be.Flush(); err != nil {
			return
		}
		msg, err := be.Receive()
		if err != nil {
			return
		}
		if _, ok := msg.(*pgproto3.Terminate); ok {
			return
		}
		query, ok := msg.(*pgproto3.Query)
		if !ok {
			t.Errorf("fake Postgres server: unexpected message: %T", msg)
			return
		}

		switch {
		case query.String == "SHOW search_path":
			be.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{
				{Name: []byte("search_path"), DataTypeOID: pgtype.TextOID, DataTypeSize: -1, TypeModifier: -1},
			}})
			be.Send(&pgproto3.DataRow{Values: [][]byte{[]byte("public")}})
			be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SHOW")})
		case strings.HasPrefix(query.String, "SET search_path TO "):
			n := s.sets.Add(1)
			if n == s.conns {
				close(s.allSet)
			}
			select {
			case <-s.allSet:
			case <-t.Context().Done():
				return
			}
			if n%2 == 0 {
				refused = true
				be.Send(&pgproto3.ErrorResponse{Severity: "ERROR", Code: "42501", Message: "permission denied"})
			} else {
				be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SET")})
			}
		default:
			t.Errorf("fake Postgres server: unexpected query: %s", query.String)
			return
		}
	}
}

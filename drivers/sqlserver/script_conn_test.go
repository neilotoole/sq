package sqlserver_test

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"net/url"
	"sync/atomic"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/sakila"
)

// losingProxy is a proxy for a server. It ends a connection when the client sends a
// batch that has the text loseMark.
type losingProxy struct {
	addr string

	// packets is how many packets of the server's reply to that batch the client
	// gets. If it's zero, the server doesn't get the batch.
	packets atomic.Int32

	// lost is the number of connections that the proxy has ended because of a batch.
	lost atomic.Int32
}

const loseMark = "/* lose */"

func newLosingProxy(t *testing.T, server string) *losingProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	p := &losingProxy{addr: ln.Addr().String()}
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

func (p *losingProxy) serve(client net.Conn, addr string) {
	defer client.Close()
	server, err := net.Dial("tcp", addr)
	if err != nil {
		return
	}
	defer server.Close()

	var mark []byte
	for _, c := range utf16.Encode([]rune(loseMark)) {
		mark = binary.LittleEndian.AppendUint16(mark, c)
	}
	var isMarked atomic.Bool
	go func() {
		defer server.Close() // Then the loop below ends too.
		for {
			packet, err := readPacket(client)
			if err != nil {
				return
			}
			if bytes.Contains(packet, mark) {
				isMarked.Store(true)
				if p.packets.Load() == 0 {
					return
				}
			}
			if _, err = server.Write(packet); err != nil {
				return
			}
		}
	}()

	var sent int32
	for {
		packet, err := readPacket(server)
		if err == nil {
			_, err = client.Write(packet)
		}
		if isMarked.Load() {
			if sent++; err != nil || sent == p.packets.Load() {
				// All that the client has sent has been read, so it gets the end of the
				// stream, and not an error such as "connection reset by peer".
				p.lost.Add(1)
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// readPacket returns the next packet of SQL Server's protocol, with its header.
func readPacket(r io.Reader) ([]byte, error) {
	header := make([]byte, 8)
	if _, err := io.ReadFull(r, header); err != nil {
		return nil, err
	}
	packet := make([]byte, max(int(binary.BigEndian.Uint16(header[2:])), len(header)))
	copy(packet, header)
	_, err := io.ReadFull(r, packet[len(header):])
	return packet, err
}

// proxySource returns a source like src, but whose server is the proxy that newProxy returns the
// address of. The proxy can read what the client sends.
func proxySource(t *testing.T, src *source.Source, newProxy func(server string) string) *source.Source {
	t.Helper()
	src = src.Clone()
	loc, err := url.Parse(src.Location.Reveal())
	require.NoError(t, err)
	port := loc.Port()
	if port == "" {
		port = "1433"
	}
	loc.Host = newProxy(net.JoinHostPort(loc.Hostname(), port))
	query := loc.Query()
	query.Set("encrypt", "disable")
	loc.RawQuery = query.Encode()
	src.Handle += "_proxy"
	src.Location = location.Parse(src.Type(), loc.String())
	return src
}

// TestExecScript_LostReply verifies that a batch fails if the connection is lost
// before all of the server's reply to it has been read.
func TestExecScript_LostReply(t *testing.T) {
	st := newScriptTest(t)

	var proxy *losingProxy
	src := proxySource(t, st.th.Source(sakila.MS), func(server string) string {
		proxy = newLosingProxy(t, server)
		return proxy.addr
	})
	st.grip = st.th.Open(st.th.Add(src))

	const lost = "connection lost"
	for _, tc := range []struct {
		name     string
		script   string // Starts on line 3.
		packets  int32
		want     string
		wantRows int64
		wantRecs []int // The number of records in each result. It's nil if that varies.
	}{
		{
			"commit", "BEGIN TRAN\nINSERT INTO t VALUES (1)\nGO\nCOMMIT " + loseMark + "\nGO\nSELECT 1 AS a", 0,
			"s.sql:6: statement 3 failed (2 completed): " + lost, 0, nil,
		},
		{
			"last_batch", "INSERT INTO t VALUES (1)\nGO\nINSERT INTO t VALUES (2) " + loseMark, 0,
			"s.sql:5: statement 3 failed (2 completed): " + lost, 1, nil,
		},
		{
			// With NOWAIT, the server sends what it has at once.
			"between_results", "SELECT 1 AS a\nRAISERROR('x', 10, 1) WITH NOWAIT\nSELECT 2 AS b " + loseMark, 1,
			"s.sql:3: statement 2 failed (1 completed): " + lost, 0,
			[]int{1},
		},
		{
			"after_error", "RAISERROR('bad', 16, 1) WITH NOWAIT\nWAITFOR DELAY '00:00:00.1' " + loseMark, 1,
			"s.sql:3: statement 2 failed (1 completed): ERROR 50000: mssql: bad (50000)\n" + lost, 0, nil,
		},
		{
			"in_rows", "SELECT TOP 5000 1 AS a FROM sys.all_columns " + loseMark, 1,
			"s.sql:3: statement 2 failed (1 completed): " + lost, 0, nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proxy.packets.Store(tc.packets)
			before := proxy.lost.Load()
			res, err := st.exec(t, tc.script)
			require.EqualError(t, err, tc.want)
			require.NotErrorIs(t, err, io.EOF)
			require.Equal(t, before+1, proxy.lost.Load())
			require.Equal(t, tc.wantRows, st.rowCount(t))
			if tc.wantRecs != nil {
				require.Equal(t, tc.wantRecs, st.recCounts())
			}
			var scriptErr *libsq.ScriptError
			require.ErrorAs(t, err, &scriptErr)
			require.Equal(t, scriptErr.Completed(), res.Stmts)
		})
	}
}

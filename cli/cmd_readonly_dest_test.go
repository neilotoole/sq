package cli_test

import (
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// newReadOnlyDBXSource returns a Databricks source, @dbx_ro, whose host is a
// local listener, and the count of connections the listener has accepted.
// Each accepted connection is closed at once, so an open of the source fails.
func newReadOnlyDBXSource(t *testing.T) (source.Source, *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	conns := &atomic.Int64{}
	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			conns.Add(1)
			_ = c.Close()
		}
	}()

	return source.Source{
		Handle:   "@dbx_ro",
		Type:     drivertype.Databricks,
		Location: "databricks://token:" + dbxTestPAT + "@" + ln.Addr().String() + dbxTestWH,
	}, conns
}

// TestCmd_ReadOnlyDestNoConnect verifies that sq's write commands refuse a
// destination whose driver is read-only (Databricks) before opening it: the
// error wraps errors.ErrUnsupported, and nothing connects to the
// destination's host, which is a local listener that counts connections.
func TestCmd_ReadOnlyDestNoConnect(t *testing.T) {
	dbxSrc, conns := newReadOnlyDBXSource(t)
	dbxHandle := dbxSrc.Handle
	wantMsg := dbxHandle + ": driver {databricks} is read-only"

	testCases := []struct {
		name string
		args []string
	}{
		{name: "slq_insert", args: []string{sakila.Duck + ".actor", "--insert", dbxHandle + ".actor_copy"}},
		{
			name: "sql_insert",
			args: []string{"sql", "--src", sakila.Duck, "SELECT * FROM actor", "--insert", dbxHandle + ".actor_copy"},
		},
		{name: "slq_self_insert", args: []string{dbxHandle + ".actor", "--insert", dbxHandle + ".actor_copy"}},
		// With --src.schema, the active source's schema is checked by
		// opening the source. Here the active source is the destination.
		{
			name: "slq_src_schema_self_insert",
			args: []string{
				"--src", dbxHandle, "--src.schema", "other", ".actor",
				"--insert", dbxHandle + ".actor_copy",
			},
		},
		{
			name: "sql_src_schema_self_insert",
			args: []string{
				"sql", "--src", dbxHandle, "--src.schema", "other", "SELECT * FROM actor",
				"--insert", dbxHandle + ".actor_copy",
			},
		},
		{name: "tbl_copy", args: []string{"tbl", "copy", dbxHandle + ".actor", dbxHandle + ".actor_copy"}},
		{name: "tbl_drop", args: []string{"tbl", "drop", dbxHandle + ".actor"}},
		{name: "tbl_truncate", args: []string{"tbl", "truncate", dbxHandle + ".actor"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			duckSrc := th.Source(sakila.Duck)

			before := conns.Load()
			tr := testrun.New(th.Context, t, nil).Add(*duckSrc, dbxSrc)
			start := time.Now()
			err := tr.Exec(tc.args...)
			t.Logf("elapsed: %s", time.Since(start))

			requireUnsupported(t, err)
			require.Contains(t, err.Error(), wantMsg)
			require.NotContains(t, err.Error(), dbxTestPAT)
			requireNoDBXSecret(t, tr)
			require.Equal(t, before, conns.Load(), "nothing may connect to the read-only destination")
		})
	}
}

// TestCmdTbl_ReadOnlyCheckedFirst verifies that "tbl drop" and
// "tbl truncate" check every table's source before they modify any: a
// writable table named before a table on a read-only source is left as is.
func TestCmdTbl_ReadOnlyCheckedFirst(t *testing.T) {
	dbxSrc, conns := newReadOnlyDBXSource(t)

	for _, cmdName := range []string{"drop", "truncate"} {
		t.Run(cmdName, func(t *testing.T) {
			th := testh.New(t)
			duckSrc := th.Source(sakila.Duck)
			tbl := th.CopyTable(true, duckSrc, tablefq.From(sakila.TblActor), tablefq.T{}, true)

			tr := testrun.New(th.Context, t, nil).Add(*duckSrc, dbxSrc)
			err := tr.Exec("tbl", cmdName, duckSrc.Handle+"."+tbl, dbxSrc.Handle+".actor")
			requireUnsupported(t, err)
			require.Equal(t, int64(sakila.TblActorCount), th.RowCount(duckSrc, tbl))
			require.Zero(t, conns.Load(), "nothing may connect to the read-only source")
		})
	}
}

package cli_test

import (
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/postgres"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// readOnlyTestPassword is the password in the location of the source that
// newReadOnlySource returns. No output or error may contain it.
const readOnlyTestPassword = "roSecret0123"

// newReadOnlySource returns a source, @ro, of the test-only read-only driver
// type (testh.ReadOnlyType), and the count of connections its host has
// accepted. The driver wraps the Postgres driver, and the source's host is a
// local listener that closes each connection at once, so an open of the
// source fails. A testrun.TestRun that uses the source must register the
// driver, via useReadOnlyDriver.
func newReadOnlySource(t *testing.T) (source.Source, *atomic.Int64) {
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
		Handle: "@ro",
		Location: location.Parse(testh.ReadOnlyType,
			"postgres://sakila:"+readOnlyTestPassword+"@"+ln.Addr().String()+"/sakila"),
	}, conns
}

// useReadOnlyDriver registers the test-only read-only driver
// (testh.ReadOnlyType) with tr, and returns tr.
func useReadOnlyDriver(t *testing.T, tr *testrun.TestRun) *testrun.TestRun {
	t.Helper()
	providers := make(map[drivertype.Type]driver.Provider, 1)
	providers[testh.ReadOnlyType] = &testh.ReadOnlyProvider{
		Inner:     &postgres.Provider{Log: lgt.New(t)},
		InnerType: drivertype.Pg,
	}
	tr.Run.ExtraDriverProviders = providers
	return tr
}

// TestCmd_ReadOnlyDestNoConnect verifies that sq's write commands refuse a
// destination whose driver is read-only before opening it: the error matches
// errors.ErrUnsupported, and nothing connects to the destination's host,
// which is a local listener that counts connections.
func TestCmd_ReadOnlyDestNoConnect(t *testing.T) { //nolint:tparallel // The subtests share conns.
	t.Parallel()

	roSrc, conns := newReadOnlySource(t)
	roHandle := roSrc.Handle
	wantMsg := roHandle + ": driver {" + string(testh.ReadOnlyType) + "} is read-only"

	testCases := []struct {
		name string
		args []string
	}{
		{name: "slq_insert", args: []string{sakila.Duck + ".actor", "--insert", roHandle + ".actor_copy"}},
		{
			name: "sql_insert",
			args: []string{"sql", "--src", sakila.Duck, "SELECT * FROM actor", "--insert", roHandle + ".actor_copy"},
		},
		{name: "slq_self_insert", args: []string{roHandle + ".actor", "--insert", roHandle + ".actor_copy"}},
		// With --src.schema, the active source's schema is checked by
		// opening the source. Here the active source is the destination.
		{
			name: "slq_src_schema_self_insert",
			args: []string{
				"--src", roHandle, "--src.schema", "other", ".actor",
				"--insert", roHandle + ".actor_copy",
			},
		},
		{
			name: "sql_src_schema_self_insert",
			args: []string{
				"sql", "--src", roHandle, "--src.schema", "other", "SELECT * FROM actor",
				"--insert", roHandle + ".actor_copy",
			},
		},
		// With --src, @active is the source that --src names, and not the
		// active source in the config, which here is writable.
		{
			name: "slq_src_schema_insert_active",
			args: []string{
				"--src", roHandle, "--src.schema", "other", ".actor",
				"--insert", source.ActiveHandle + ".actor_copy",
			},
		},
		{
			name: "sql_src_schema_insert_active",
			args: []string{
				"sql", "--src", roHandle, "--src.schema", "other", "SELECT * FROM actor",
				"--insert", source.ActiveHandle + ".actor_copy",
			},
		},
		{name: "tbl_copy", args: []string{"tbl", "copy", roHandle + ".actor", roHandle + ".actor_copy"}},
		{name: "tbl_drop", args: []string{"tbl", "drop", roHandle + ".actor"}},
		{name: "tbl_truncate", args: []string{"tbl", "truncate", roHandle + ".actor"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			duckSrc := th.Source(sakila.Duck)

			before := conns.Load()
			tr := useReadOnlyDriver(t, testrun.New(th.Context, t, nil)).Add(*duckSrc, roSrc)
			start := time.Now()
			err := tr.Exec(tc.args...)
			t.Logf("elapsed: %s", time.Since(start))

			requireUnsupported(t, err)
			require.Contains(t, err.Error(), wantMsg)
			for _, s := range []string{err.Error(), tr.Out.String(), tr.ErrOut.String()} {
				require.NotContains(t, s, readOnlyTestPassword)
			}
			require.Equal(t, before, conns.Load(), "nothing may connect to the read-only destination")
		})
	}
}

// TestCmdTbl_ReadOnlyCheckedFirst verifies that "tbl drop" and
// "tbl truncate" check every table's source before they modify any: a
// writable table named before a table on a read-only source is left as is.
func TestCmdTbl_ReadOnlyCheckedFirst(t *testing.T) { //nolint:tparallel // The subtests share conns.
	t.Parallel()

	roSrc, conns := newReadOnlySource(t)

	for _, cmdName := range []string{"drop", "truncate"} {
		t.Run(cmdName, func(t *testing.T) {
			th := testh.New(t)
			duckSrc := th.Source(sakila.Duck)
			tbl := th.CopyTable(true, duckSrc, tablefq.New(sakila.TblActor), tablefq.T{}, true)

			tr := useReadOnlyDriver(t, testrun.New(th.Context, t, nil)).Add(*duckSrc, roSrc)
			err := tr.Exec("tbl", cmdName, duckSrc.Handle+"."+tbl, roSrc.Handle+".actor")
			requireUnsupported(t, err)
			require.Equal(t, int64(sakila.TblActorCount), th.RowCount(duckSrc, tbl))
			require.Zero(t, conns.Load(), "nothing may connect to the read-only source")
		})
	}
}

// TestCmd_InsertActive_SrcFlag verifies that --insert=@active.tbl with --src
// inserts into the source that --src names, although the active source in the
// config is a document, which is read-only (gh2376).
func TestCmd_InsertActive_SrcFlag(t *testing.T) {
	testCases := []struct {
		name  string
		cmd   string
		query string
	}{
		{name: "slq", cmd: "slq", query: ".actor | .[0:5]"},
		{name: "sql", cmd: "sql", query: "SELECT * FROM actor LIMIT 5"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			src, csvSrc := th.Source(sakila.SL3), th.Source(sakila.CSVActor)
			destTbl := stringz.UniqSuffix("copy")

			tr := testrun.New(th.Context, t, nil).Add(*src, *csvSrc).Hush()
			require.NoError(t, tr.Exec("src", csvSrc.Handle))
			err := tr.Reset().Exec(tc.cmd, "--src", src.Handle,
				"--insert", source.ActiveHandle+"."+destTbl, tc.query)
			require.NoError(t, err)

			sink, err := th.QuerySQL(src, nil, "SELECT * FROM "+destTbl)
			require.NoError(t, err)
			require.Len(t, sink.Recs, 5)
		})
	}
}

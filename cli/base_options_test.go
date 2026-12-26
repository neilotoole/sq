package cli_test

import (
	"context"
	"encoding/csv"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// silentServerLoc returns the location of a Postgres source whose server
// accepts connections, but never replies, so that opening the source takes
// until conn.open-timeout.
func silentServerLoc(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	lis, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = lis.Close() })
	return "postgres://alice:pw@" + lis.Addr().String() + "/db?sslmode=disable"
}

// newBaseOptsRun returns a new run whose base config has opts.
func newBaseOptsRun(t *testing.T, opts options.Options, srcs ...source.Source) *testrun.TestRun {
	t.Helper()
	tr := testrun.New(testh.New(t).Context, t, nil).Hush()
	tr.Run.Config.Options = opts
	// Save the config, because Reset reloads it.
	require.NoError(t, tr.Run.ConfigStore.Save(tr.Context, tr.Run.Config))
	return tr.Add(srcs...).Reset()
}

// baseTimeoutLimit is longer than the conn.open-timeout that the tests set in
// base config, and shorter than the option's default.
const baseTimeoutLimit = 5 * time.Second

// TestBaseOptions_Ping verifies that sq ping applies conn.open-timeout in base
// config, and that when it ends the ping, sq ping reports the time that the
// ping took, rather than the ping timeout. See #2245.
func TestBaseOptions_Ping(t *testing.T) {
	t.Parallel()
	require.Greater(t, driver.OptConnOpenTimeout.Get(nil), baseTimeoutLimit)

	tr := newBaseOptsRun(t, options.Options{driver.OptConnOpenTimeout.Key(): 200 * time.Millisecond},
		source.Source{Handle: "@pg", Type: drivertype.Pg, Location: silentServerLoc(t)})
	require.Error(t, tr.Exec("ping", "@pg", "--ping.timeout=1m", "--csv"))

	recs, err := csv.NewReader(tr.Out).ReadAll()
	require.NoError(t, err)
	require.Len(t, recs, 1)
	require.Equal(t, "timeout exceeded", recs[0][2])
	took, err := time.ParseDuration(recs[0][1])
	require.NoError(t, err)
	require.GreaterOrEqual(t, took, 200*time.Millisecond)
	require.Less(t, took, baseTimeoutLimit)
}

// TestPing_TimeoutDuration verifies that when the ping timeout ends a ping, sq
// ping reports it as the ping's duration.
func TestPing_TimeoutDuration(t *testing.T) {
	t.Parallel()

	tr := newBaseOptsRun(t, nil,
		source.Source{Handle: "@pg", Type: drivertype.Pg, Location: silentServerLoc(t)})
	require.Error(t, tr.Exec("ping", "@pg", "--ping.timeout=300ms", "--csv"))
	recs, err := csv.NewReader(tr.Out).ReadAll()
	require.NoError(t, err)
	require.Len(t, recs, 1)
	require.Equal(t, "timeout exceeded", recs[0][2])
	took, err := time.ParseDuration(recs[0][1])
	require.NoError(t, err)
	require.Equal(t, 300*time.Millisecond, took)
}

// TestBaseOptions_Add verifies that sq add applies conn.open-timeout in base
// config when it pings the new source. See #2245.
func TestBaseOptions_Add(t *testing.T) {
	t.Parallel()

	tr := newBaseOptsRun(t, options.Options{driver.OptConnOpenTimeout.Key(): 200 * time.Millisecond})
	start := time.Now()
	err := tr.Exec("add", "--driver=postgres", "--handle=@pg", silentServerLoc(t))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), baseTimeoutLimit)
}

// TestBaseOptions_Add_NotSaved verifies that sq add doesn't save the base
// config options on the new source.
func TestBaseOptions_Add_NotSaved(t *testing.T) {
	t.Parallel()

	tr := newBaseOptsRun(t, options.Options{driver.OptConnMaxOpen.Key(): 3})
	require.NoError(t, tr.Exec("add", "--handle=@db", "sqlite3://"+filepath.Join(tu.TempDir(t), "a.db")))
	tr.Reset() // Reload the config.
	src, err := tr.Run.Config.Collection.Get("@db")
	require.NoError(t, err)
	require.Empty(t, src.Options)
}

// TestBaseOptions_Add_DetectConnParams verifies that sq add applies
// conn.open-timeout in base config when it probes an rqlite server for
// connection parameters, before it pings the source. See #2245.
func TestBaseOptions_Add_DetectConnParams(t *testing.T) {
	t.Parallel()

	// The server never replies to the first request, which is the probe. It
	// sends the request, and how long the client waited for the reply.
	type probe struct {
		req    string
		waited time.Duration
	}
	var reqs atomic.Int64
	probeCh := make(chan probe, 1)
	srvr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reqs.Add(1) > 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		start := time.Now()
		select {
		case <-r.Context().Done():
		case <-time.After(baseTimeoutLimit):
		}
		probeCh <- probe{req: r.Method + " " + r.URL.Path, waited: time.Since(start)}
	}))
	t.Cleanup(srvr.Close)

	tr := newBaseOptsRun(t, options.Options{driver.OptConnOpenTimeout.Key(): 200 * time.Millisecond})
	// The ping fails, as the server isn't rqlite.
	require.Error(t, tr.Exec("add", "--driver=rqlite", "--handle=@rq",
		"rqlite://"+strings.TrimPrefix(srvr.URL, "http://")))
	select {
	case got := <-probeCh:
		require.Equal(t, "GET /status", got.req)
		require.Less(t, got.waited, baseTimeoutLimit)
	case <-time.After(2 * baseTimeoutLimit):
		t.Fatal("sq add didn't probe the server")
	}
}

// TestBaseOptions_ScratchSource verifies that the pool of a user's scratch
// source gets conn.max-open from base config, and not from the document source
// that's ingested into it. See #2245.
func TestBaseOptions_ScratchSource(t *testing.T) {
	t.Parallel()

	dir := tu.TempDir(t)
	fp := filepath.Join(dir, "a.csv")
	require.NoError(t, os.WriteFile(fp, []byte("x\n1\n"), 0o600))

	tr := newBaseOptsRun(t, options.Options{driver.OptConnMaxOpen.Key(): 2},
		source.Source{
			Handle:   "@scratch_db",
			Type:     drivertype.SQLite,
			Location: "sqlite3://" + filepath.Join(dir, "scratch.db"),
		},
		source.Source{
			Handle:   "@doc",
			Type:     drivertype.CSV,
			Location: fp,
			Options:  options.Options{driver.OptConnMaxOpen.Key(): 3},
		})
	coll := tr.Run.Config.Collection
	_, err := coll.SetScratch("@scratch_db")
	require.NoError(t, err)
	require.NoError(t, cli.FinishRunInit(tr.Context, tr.Run))
	t.Cleanup(func() { require.NoError(t, tr.Run.Close()) })

	doc, err := coll.Get("@doc")
	require.NoError(t, err)
	grip, err := tr.Run.Grips.Open(tr.Context, doc, driver.ModeReadOnly)
	require.NoError(t, err)
	db, err := grip.DB(tr.Context)
	require.NoError(t, err)
	require.Equal(t, 2, db.Stats().MaxOpenConnections)
	require.Empty(t, coll.Scratch().Options, "the user's source must not change")
}

// TestBaseOptions_ScratchSource_Memory verifies that an in-memory scratch
// source keeps the data ingested into it, even if base config has pool options
// that would close every idle connection.
func TestBaseOptions_ScratchSource_Memory(t *testing.T) {
	t.Parallel()

	dir := tu.TempDir(t)
	fp := filepath.Join(dir, "a.csv")
	require.NoError(t, os.WriteFile(fp, []byte("x\n1\n2\n"), 0o600))

	for _, args := range [][]string{
		{"sql", "--src=@doc", "--csv", "--no-header", "SELECT count(*) FROM data"},
		{"@doc.data | count", "--csv", "--no-header"},
	} {
		tr := newBaseOptsRun(t, options.Options{driver.OptConnMaxIdle.Key(): 0},
			source.Source{
				Handle:   "@mem",
				Type:     drivertype.SQLite,
				Location: "sqlite3://" + filepath.Join(dir, "mem.db") + "?mode=memory",
			},
			source.Source{
				Handle:   "@doc",
				Type:     drivertype.CSV,
				Location: fp,
				Options:  options.Options{driver.OptIngestHeader.Key(): true},
			})
		_, err := tr.Run.Config.Collection.SetScratch("@mem")
		require.NoError(t, err)
		require.NoError(t, tr.Run.ConfigStore.Save(tr.Context, tr.Run.Config))
		require.NoError(t, tr.Reset().Exec(args...))
		require.Equal(t, "2", strings.TrimSpace(tr.Out.String()))
	}
}

// TestBaseOptions_InsertDest verifies that conn.max-open in base config
// applies to the destination of --insert, and that an insert that creates the
// destination table needs only one connection to the destination. The check
// for an existing table used to wait forever for a second one. See #2245.
func TestBaseOptions_InsertDest(t *testing.T) {
	t.Parallel()

	for _, destHandle := range []string{sakila.SL3, sakila.Duck} {
		for _, cmd := range []string{"sql", "slq"} {
			t.Run(destHandle+"/"+cmd, func(t *testing.T) {
				t.Parallel()

				th := testh.New(t)
				ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
				t.Cleanup(cancel)

				origin, dest := th.Source(sakila.CSVActor), th.Source(destHandle)
				destTbl := stringz.UniqSuffix("copy")
				args := []string{origin.Handle + ".data | .[0:5]", "--insert=" + dest.Handle + "." + destTbl}
				if cmd == "sql" {
					args = []string{
						"sql", "--src=" + origin.Handle, "--insert=" + dest.Handle + "." + destTbl,
						"SELECT * FROM data LIMIT 5",
					}
				}

				tr := newBaseOptsRun(t, options.Options{driver.OptConnMaxOpen.Key(): 1}, *origin, *dest)
				tr.Context = ctx
				require.NoError(t, tr.Exec(args...))

				gotDest, err := tr.Run.Config.Collection.Get(dest.Handle)
				require.NoError(t, err)
				require.Equal(t, 1, driver.OptConnMaxOpen.Get(gotDest.Options))

				require.NoError(t, tr.Reset().Exec("sql", "--src="+dest.Handle, "--csv", "--no-header",
					"SELECT count(*) FROM "+destTbl))
				require.Equal(t, "5", strings.TrimSpace(tr.Out.String()))
			})
		}
	}
}

// TestDocumentSourceOptions_NotAppliedToCacheDB verifies that a document
// source's options don't reach the cache DB that holds its ingested data,
// whether the source is ingested by this open, or was cached already.
func TestDocumentSourceOptions_NotAppliedToCacheDB(t *testing.T) {
	t.Parallel()

	fp := filepath.Join(tu.TempDir(t), "a.csv")
	require.NoError(t, os.WriteFile(fp, []byte("x\n1\n"), 0o600))
	src := &source.Source{
		Handle:   "@doc",
		Type:     drivertype.CSV,
		Location: fp,
		Options:  options.Options{driver.OptConnMaxOpen.Key(): 3},
	}

	th := testh.New(t)
	for _, name := range []string{"ingest", "cached"} {
		grip, err := th.Grips().Open(th.Context, src, driver.ModeReadOnly)
		require.NoError(t, err, name)
		db, err := grip.DB(th.Context)
		require.NoError(t, err, name)
		require.Zero(t, db.Stats().MaxOpenConnections, name)
		require.NoError(t, th.Grips().Reset(), name)
	}
}

// TestInsert_SelfInsert_ConnMaxOpen verifies that --insert into the source that
// the query reads fails, instead of waiting forever, if the source's
// conn.max-open is 1: the query and the insert each need a connection. The
// query must not run, because it could change data. See #2254.
//
// With --readonly, SQLite's query and insert use separate pools, so the insert
// works. DuckDB refuses --readonly for any self-insert.
func TestInsert_SelfInsert_ConnMaxOpen(t *testing.T) {
	t.Parallel()

	const wantErr = "needs two connections, but its conn.max-open is 1"

	for _, handle := range []string{sakila.SL3, sakila.Duck} {
		for _, tc := range []struct {
			name    string
			maxOpen int
			// srcOpt sets the option on the source instead of in base config.
			srcOpt  bool
			args    func(handle, destTbl string) []string
			wantErr string
			// wantDuckErr overrides wantErr for DuckDB, if it isn't empty.
			wantDuckErr string
		}{
			{name: "sql_base", maxOpen: 1, args: selfInsertSQL, wantErr: wantErr},
			{name: "sql_src", maxOpen: 1, srcOpt: true, args: selfInsertSQL, wantErr: wantErr},
			{name: "slq_base", maxOpen: 1, args: selfInsertSLQ, wantErr: wantErr},
			{name: "slq_src", maxOpen: 1, srcOpt: true, args: selfInsertSLQ, wantErr: wantErr},
			{name: "sql_max_open_2", maxOpen: 2, args: selfInsertSQL},
			{name: "slq_max_open_2", maxOpen: 2, args: selfInsertSLQ},
			{
				name: "sql_readonly", maxOpen: 1, wantDuckErr: "--readonly can't be used with --insert",
				args: func(handle, destTbl string) []string {
					return append(selfInsertSQL(handle, destTbl), "--readonly")
				},
			},
			{
				name: "query_not_run", maxOpen: 1, wantErr: wantErr,
				args: func(handle, destTbl string) []string {
					return []string{
						"sql", "--src=" + handle, "--insert=" + handle + "." + destTbl,
						"DELETE FROM film_text RETURNING film_id",
					}
				},
			},
		} {
			t.Run(handle+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				wantErr := tc.wantErr
				if handle == sakila.Duck && tc.wantDuckErr != "" {
					wantErr = tc.wantDuckErr
				}

				th := testh.New(t)
				ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
				t.Cleanup(cancel)

				src := th.Source(handle)
				opts := options.Options{driver.OptConnMaxOpen.Key(): tc.maxOpen}
				baseOpts := opts
				if tc.srcOpt {
					src.Options = options.Merge(src.Options, opts)
					baseOpts = options.Options{}
				}
				tr := newBaseOptsRun(t, baseOpts, *src)
				tr.Context = ctx

				count := func(tbl string) string {
					require.NoError(t, tr.Reset().Exec("sql", "--src="+src.Handle, "--csv", "--no-header",
						"SELECT count(*) FROM "+tbl))
					return strings.TrimSpace(tr.Out.String())
				}
				wantFilmText := count("film_text")

				destTbl := stringz.UniqSuffix("copy")
				err := tr.Reset().Exec(tc.args(src.Handle, destTbl)...)
				if wantErr != "" {
					require.ErrorContains(t, err, wantErr)
					require.Equal(t, wantFilmText, count("film_text"))
					return
				}
				require.NoError(t, err)
				require.Equal(t, "5", count(destTbl))
			})
		}
	}
}

func selfInsertSQL(handle, destTbl string) []string {
	return []string{
		"sql", "--src=" + handle, "--insert=" + handle + "." + destTbl,
		"SELECT * FROM actor LIMIT 5",
	}
}

func selfInsertSLQ(handle, destTbl string) []string {
	return []string{handle + ".actor | .[0:5]", "--insert=" + handle + "." + destTbl}
}

// TestInsert_JoinIncludingDest_ConnMaxOpen verifies that --insert of a
// cross-source join that includes the destination still works if conn.max-open
// is 1: the join runs against the join DB, not the destination.
func TestInsert_JoinIncludingDest_ConnMaxOpen(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	ctx, cancel := context.WithTimeout(th.Context, 30*time.Second)
	t.Cleanup(cancel)

	origin, dest := th.Source(sakila.CSVActor), th.Source(sakila.SL3)
	destTbl := stringz.UniqSuffix("copy")
	tr := newBaseOptsRun(t, options.Options{driver.OptConnMaxOpen.Key(): 1}, *origin, *dest)
	tr.Context = ctx
	require.NoError(t, tr.Exec(dest.Handle+".actor | join("+origin.Handle+".data, .actor_id) | .actor.first_name | .[0:5]",
		"--insert="+dest.Handle+"."+destTbl))
	require.NoError(t, tr.Reset().Exec("sql", "--src="+dest.Handle, "--csv", "--no-header",
		"SELECT count(*) FROM "+destTbl))
	require.Equal(t, "5", strings.TrimSpace(tr.Out.String()))
}

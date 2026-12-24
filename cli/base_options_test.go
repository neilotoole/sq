package cli_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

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

// TestBaseOptions_ConnOpenTimeout verifies that conn.open-timeout in base
// config applies in the commands that ping a source directly, rather than
// opening it with Grips.Open. The option's default is much longer than this test's limit.
// See #2245.
func TestBaseOptions_ConnOpenTimeout(t *testing.T) {
	t.Parallel()

	const limit = 5 * time.Second
	require.Greater(t, driver.OptConnOpenTimeout.Get(nil), limit)

	testCases := []struct {
		name string
		args func(loc string) []string
		// noSrc is true if the command adds the source itself.
		noSrc bool
	}{
		{name: "ping", args: func(string) []string { return []string{"ping", "@pg", "--ping.timeout=1m"} }},
		{
			name:  "add",
			noSrc: true,
			args: func(loc string) []string {
				return []string{"add", "--driver=postgres", "--handle=@pg", loc}
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			loc := silentServerLoc(t)
			tr := testrun.New(th.Context, t, nil).Hush()
			// Set the options before Add, which saves the config: Reset reloads it.
			tr.Run.Config.Options = options.Options{driver.OptConnOpenTimeout.Key(): 200 * time.Millisecond}
			tr.Add(*th.Source(sakila.SL3))
			if !tc.noSrc {
				tr.Add(source.Source{Handle: "@pg", Type: drivertype.Pg, Location: loc})
			}

			start := time.Now()
			err := tr.Reset().Exec(tc.args(loc)...)
			require.Error(t, err)
			require.Less(t, time.Since(start), limit, "base config conn.open-timeout was ignored")
		})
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

				tr := testrun.New(ctx, t, nil).Hush()
				// Set the options before Add, which saves the config: Reset reloads it.
				tr.Run.Config.Options = options.Options{driver.OptConnMaxOpen.Key(): 1}
				tr.Add(*origin, *dest)
				require.NoError(t, tr.Reset().Exec(args...))

				gotDest, err := tr.Run.Config.Collection.Get(dest.Handle)
				require.NoError(t, err)
				require.Equal(t, 1, driver.OptConnMaxOpen.Get(gotDest.Options))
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

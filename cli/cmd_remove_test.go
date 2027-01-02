package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	yaml "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

func TestCmdRemove(t *testing.T) {
	th := testh.New(t)

	// 1. Should fail if bad handle
	tr := testrun.New(th.Context, t, nil)
	err := tr.Exec("rm", "@not_a_source")
	require.Error(t, err)

	// 2. Check normal operation
	src := th.Source(sakila.SL3)
	tr = testrun.New(th.Context, t, nil).Add(*src)

	// The src we just added should be the active src
	activeSrc := tr.Run.Config.Collection.Active()
	require.NotNil(t, activeSrc)
	require.Equal(t, src.Handle, activeSrc.Handle)

	err = tr.Exec("rm", src.Handle)
	require.NoError(t, err)

	activeSrc = tr.Run.Config.Collection.Active()
	require.Nil(t, activeSrc, "should be no active src anymore")
}

func TestCmdRemoveOutput(t *testing.T) {
	t.Parallel()

	const loc = "postgres://user:example_password@localhost/demo"
	src := func(handle string) source.Source {
		return source.Source{Handle: handle, Location: location.Parse(drivertype.Pg, loc)}
	}
	for _, format := range []string{"--json", "--yaml"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			for _, verbose := range []string{"--verbose=false", "--verbose"} {
				t.Run(verbose, func(t *testing.T) {
					tr := testrun.New(t.Context(), t, nil).Hush().Add(src("@solo"), src("@prod/sub/db"), src("@prod/pg"))
					check := func(handles ...string) {
						t.Helper()
						require.NotContains(t, tr.Out.String(), "example_password")
						var rows []source.Record
						if format == "--json" {
							require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &rows))
						} else {
							require.NoError(t, yaml.Unmarshal(tr.Out.Bytes(), &rows))
						}
						require.Len(t, rows, len(handles))
						for i, row := range rows {
							require.Equal(t, handles[i], row.Handle)
							require.Contains(t, row.Location, "localhost/demo")
						}
					}
					require.NoError(t, tr.Exec("rm", "@solo", format, verbose, "-M"))
					check("@solo")
					require.NoError(t, tr.Reset().Exec("rm", "prod", "@prod/pg", format, verbose, "-M"))
					check("@prod/pg", "@prod/sub/db")
					require.NoError(t, tr.Reset().Exec("rm", "/", format, verbose, "-M"))
					require.Equal(t, "[]", strings.TrimSpace(tr.Out.String()))
				})
			}
		})
	}
	tr := testrun.New(t.Context(), t, nil).Hush().Add(src("@one"), src("@two"))
	require.NoError(t, tr.Exec("rm", "@one", "--text", "--verbose=false", "-M"))
	require.Empty(t, tr.Out.String())
	require.NoError(t, tr.Reset().Exec("rm", "@two", "--text", "--verbose", "-M"))
	require.Contains(t, tr.Out.String(), "@two")
}

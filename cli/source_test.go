package cli_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestFlagActiveSchema_DocumentSource verifies that --src.schema on a
// document source is rejected with an error naming the source and the flag,
// for each command that accepts the flag. See
// https://github.com/neilotoole/sq/issues/1803.
func TestFlagActiveSchema_DocumentSource(t *testing.T) {
	t.Parallel()

	handles := []string{sakila.CSVActor, sakila.XLSXSubset}
	vals := []string{"main", "foo", "default.main"}

	for _, handle := range handles {
		for _, val := range vals {
			for _, cmd := range []string{"slq", "inspect"} {
				t.Run(handle+"/"+val+"/"+cmd, func(t *testing.T) {
					t.Parallel()

					th := testh.New(t)
					src := th.Source(handle)
					tr := testrun.New(th.Context, t, nil).Hush().Add(*src)

					var args []string
					switch cmd {
					case "slq":
						args = []string{"--src", src.Handle, "--src.schema=" + val, ".data | .[0:1]"}
					default:
						args = []string{"inspect", "--src.schema=" + val, src.Handle}
					}

					err := tr.Exec(args...)
					require.Error(t, err)
					require.Equal(t,
						src.Handle+": driver {"+src.Type.String()+"} does not support --src.schema",
						err.Error())
				})
			}
		}
	}
}

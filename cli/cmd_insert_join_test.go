package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestCmdInsert_JoinsWriter verifies that when an --insert's source query
// fails after the writer has opened, the command waits for the writer, and
// its error holds the source error once. The writer's outcome here is only
// the cancellation that the failed query caused, so the error omits it.
func TestCmdInsert_JoinsWriter(t *testing.T) {
	th := testh.New(t)

	// An INTEGER column whose second row holds a text value: the first row
	// scans, so the writer opens, and the second row then fails to scan into
	// an int64.
	src := source.Source{
		Handle:   "@bad_" + stringz.Uniq8(),
		Type:     drivertype.SQLite,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "bad.db"))),
	}
	db := th.OpenDB(&src)
	_, err := db.ExecContext(th.Context,
		`CREATE TABLE src (x INTEGER); INSERT INTO src VALUES (1), ('bad_int')`)
	require.NoError(t, err)

	testCases := []struct {
		name string
		args func(destHandle string) []string
	}{
		{
			name: "sql",
			args: func(destHandle string) []string {
				return []string{"sql", "--src", src.Handle, "--insert=" + destHandle + ".out", "SELECT x FROM src"}
			},
		},
		{
			name: "slq",
			args: func(destHandle string) []string {
				return []string{"slq", "--insert=" + destHandle + ".out", src.Handle + ".src"}
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dest := source.Source{
				Handle:   "@dest_" + stringz.Uniq8(),
				Type:     drivertype.SQLite,
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "dest.db"))),
			}

			tr := testrun.New(th.Context, t, nil).Add(src, dest).Hush()
			err := tr.Exec(tc.args(dest.Handle)...)
			require.Error(t, err)
			msg := err.Error()
			// The source error.
			require.Equal(t, 1, strings.Count(msg, "bad_int"), msg)
			// The writer rolled back because the failed query canceled its
			// ctx: that self-caused cancel adds nothing to the source error.
			require.NotContains(t, msg, "context canceled")
		})
	}
}

// These tests install a POSIX shell stub on PATH, so they can't run on Windows.
//go:build !windows

package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/secret/pass"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestCmdAdd_Placeholder_Pass verifies that "sq add" infers the driver from
// the DSN on the first line of a password-store entry, suggests a handle, and
// stores the placeholder instead of the DSN.
func TestCmdAdd_Placeholder_Pass(t *testing.T) {
	for _, bin := range []string{"pass", "gopass", "passage"} {
		t.Run(bin, func(t *testing.T) {
			dir := tu.TempDir(t)
			const stub = "#!/bin/sh\nprintf 'postgres://alice:hunter2@localhost:5432/sakila\\nuser: alice\\n'\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, bin), []byte(stub), 0o755))
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv(pass.EnvarBinary, bin)

			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil)
			require.NoError(t, tr.Exec("add", "${pass://db/sakila_pg}", "--skip-verify"))

			src, err := tr.Run.Config.Collection.Get("@sakila_pg")
			require.NoError(t, err)
			require.Equal(t, "${pass://db/sakila_pg}", src.Location.Reveal())
			require.Equal(t, drivertype.Pg, src.Type())
		})
	}
}

// TestCmdAdd_Placeholder_Pass_ExplicitDriver verifies that --driver lets a
// source be added when the store can't be read.
func TestCmdAdd_Placeholder_Pass_ExplicitDriver(t *testing.T) {
	t.Setenv("PATH", tu.TempDir(t))
	t.Setenv(pass.EnvarBinary, "")

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)
	require.NoError(t, tr.Exec("add", "${pass://db/sakila/dsn}", "--handle", "@sakila_pass",
		"--driver", "postgres", "--skip-verify"))

	src, err := tr.Run.Config.Collection.Get("@sakila_pass")
	require.NoError(t, err)
	require.Equal(t, "${pass://db/sakila/dsn}", src.Location.Reveal())
	require.Equal(t, drivertype.Pg, src.Type())
}

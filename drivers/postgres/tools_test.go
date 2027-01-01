package postgres

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/execz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

func toolSrc() *source.Source {
	return &source.Source{Handle: "@h", Location: location.Parse(drivertype.Pg, pgLoc)}
}

func TestDumpCatalogCmd(t *testing.T) {
	src := toolSrc()

	// Short flags.
	cmd, err := DumpCatalogCmd(src, &ToolParams{Verbose: true, NoOwner: true, File: "out.dump"})
	require.NoError(t, err)
	require.Equal(t, "pg_dump", cmd.Name)
	require.True(t, cmd.ProgressFromStderr)
	require.Equal(t, "out.dump", cmd.UsesOutputFile)
	require.True(t, slices.Contains(cmd.Args, "-v"))
	require.True(t, slices.Contains(cmd.Args, "-Fc"))
	require.True(t, slices.Contains(cmd.Args, "-x")) // --no-acl from NoOwner
	require.True(t, slices.Contains(cmd.Args, "-f"))

	// Long flags, no file, no verbose.
	cmd, err = DumpCatalogCmd(src, &ToolParams{LongFlags: true})
	require.NoError(t, err)
	require.False(t, cmd.ProgressFromStderr)
	require.Empty(t, cmd.UsesOutputFile)
	require.True(t, slices.Contains(cmd.Args, "--format=custom"))
	require.False(t, slices.Contains(cmd.Args, "--verbose"))
	require.False(t, slices.Contains(cmd.Args, "--file"))
}

func TestDumpCatalogCmd_RedactsResolvedPassword(t *testing.T) {
	for _, tc := range []struct {
		name     string
		key      string
		password string
	}{
		{"literal_reference", "password", "${env:TEST_LITERAL_PASSWORD}"},
		{"padded_key", " password ", "pass;word"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := toolSrc()
			src.Location = location.ParseLiteral(src.Type(),
				"postgres://alice@localhost:5432/original?dbname=original&"+tc.key+"="+tc.password)
			src.Catalog = "selected"

			cmd, err := DumpCatalogCmd(src, &ToolParams{})
			require.NoError(t, err)
			cfg, err := pgxpool.ParseConfig(cmd.Args[len(cmd.Args)-1])
			require.NoError(t, err)
			require.Equal(t, "selected", cfg.ConnConfig.Database)
			require.Equal(t, tc.password, cfg.ConnConfig.Password)
			logged := cmd.LogValue().String()
			require.NotContains(t, logged, tc.password)
			require.Contains(t, logged, tc.key+"=xxxxx")
		})
	}
}

// TestToolCmd_LogValue checks that logging a tool's command shows no password,
// and that the tool still gets it.
func TestToolCmd_LogValue(t *testing.T) {
	cmdFns := map[string]func(*source.Source) (*execz.Cmd, error){
		"dump_catalog":    func(src *source.Source) (*execz.Cmd, error) { return DumpCatalogCmd(src, &ToolParams{}) },
		"restore_catalog": func(src *source.Source) (*execz.Cmd, error) { return RestoreCatalogCmd(src, &ToolParams{}) },
		"dump_cluster":    func(src *source.Source) (*execz.Cmd, error) { return DumpClusterCmd(src, &ToolParams{}) },
		"restore_cluster": func(src *source.Source) (*execz.Cmd, error) { return RestoreClusterCmd(src, &ToolParams{}) },
		"exec":            func(src *source.Source) (*execz.Cmd, error) { return ExecCmd(src, &ExecToolParams{}) },
	}
	locs := []string{
		"postgres://alice:hunter2@localhost:5432/sakila",
		"postgresql://alice:hunter2@localhost:5432/sakila",
		"postgresql://localhost/sakila?user=alice&password=hunter2",
		"host=localhost user=alice password=hunter2 dbname=sakila",
		"host=localhost user=alice password='hunter2 x' dbname=sakila",
	}
	for name, cmdFn := range cmdFns {
		for _, loc := range locs {
			t.Run(name+"/"+loc, func(t *testing.T) {
				src := &source.Source{
					Handle:   "@h",
					Location: location.ParseLiteral(drivertype.Pg, loc),
					// A keyword string works only without a timeout.
					Options: options.Options{driver.OptConnOpenTimeout.Key(): time.Duration(0)},
				}
				cmd, err := cmdFn(src)
				require.NoError(t, err)
				require.Contains(t, cmd.String(), "hunter2")
				require.NotContains(t, cmd.LogValue().String(), "hunter2")
			})
		}
	}
}

func TestRestoreCatalogCmd(t *testing.T) {
	src := toolSrc()
	cmd, err := RestoreCatalogCmd(src, &ToolParams{Verbose: true, NoOwner: true, File: "in.dump", LongFlags: true})
	require.NoError(t, err)
	require.Equal(t, "pg_restore", cmd.Name)
	require.True(t, cmd.CmdDirPath)
	require.Empty(t, cmd.UsesOutputFile) // The dump is the input.
	require.True(t, slices.Contains(cmd.Args, "--no-owner"))
	require.True(t, slices.Contains(cmd.Args, "--create"))
	require.Equal(t, "in.dump", cmd.Args[len(cmd.Args)-1])
}

// TestRestoreCatalogCmd_KeepsDump checks that the dump is still there, and
// unchanged, after a restore that fails.
func TestRestoreCatalogCmd_KeepsDump(t *testing.T) {
	for _, verbose := range []bool{false, true} {
		t.Run(fmt.Sprintf("verbose_%v", verbose), func(t *testing.T) {
			dir := tu.TempDir(t)
			dump := filepath.Join(dir, "sakila.dump")
			require.NoError(t, os.WriteFile(dump, []byte("the only backup"), 0o600))

			cmd, err := RestoreCatalogCmd(toolSrc(), &ToolParams{File: dump, Verbose: verbose})
			require.NoError(t, err)
			cmd.Name = filepath.Join(dir, "no-such-tool") // So that it fails.
			cmd.Stdout, cmd.Stderr = &bytes.Buffer{}, &bytes.Buffer{}
			require.Error(t, execz.Exec(t.Context(), cmd, nil))

			got, err := os.ReadFile(dump)
			require.NoError(t, err)
			require.Equal(t, "the only backup", string(got))
		})
	}
}

func TestDumpClusterCmd(t *testing.T) {
	src := toolSrc()
	cmd, err := DumpClusterCmd(src, &ToolParams{Verbose: true, NoOwner: true, File: "cluster.dump"})
	require.NoError(t, err)
	require.Equal(t, "pg_dumpall", cmd.Name)
	require.True(t, cmd.CmdDirPath)
	// The password is passed via PGPASSWORD env var.
	require.True(t, slices.Contains(cmd.Env, "PGPASSWORD=secret"))
	require.True(t, slices.Contains(cmd.Args, "-w")) // --no-password
	require.True(t, slices.Contains(cmd.Args, "-f"))
}

func TestRestoreClusterCmd(t *testing.T) {
	src := toolSrc()
	cmd, err := RestoreClusterCmd(src, &ToolParams{Verbose: true, File: "cluster.dump"})
	require.NoError(t, err)
	require.Equal(t, "psql", cmd.Name)
	require.True(t, slices.Contains(cmd.Args, "-v"))
	require.True(t, slices.Contains(cmd.Args, "-f"))
	// Some statements in a cluster dump are expected to fail.
	require.NotContains(t, cmd.Args, "ON_ERROR_STOP=1")
}

func TestExecCmd(t *testing.T) {
	src := toolSrc()

	// Script file, non-verbose -> quiet flag present.
	cmd, err := ExecCmd(src, &ExecToolParams{ScriptFile: "query.sql"})
	require.NoError(t, err)
	require.Equal(t, "psql", cmd.Name)
	require.True(t, slices.Contains(cmd.Args, "-q"))
	require.True(t, slices.Contains(cmd.Args, "-f"))
	require.Contains(t, cmd.Args, "ON_ERROR_STOP=1")

	// Command string, verbose -> no quiet flag.
	cmd, err = ExecCmd(src, &ExecToolParams{CmdString: "SELECT 1", Verbose: true})
	require.NoError(t, err)
	require.False(t, slices.Contains(cmd.Args, "-q"))
	require.True(t, slices.Contains(cmd.Args, "-c"))

	// Both script file and command string is an error.
	_, err = ExecCmd(src, &ExecToolParams{ScriptFile: "query.sql", CmdString: "SELECT 1"})
	require.Error(t, err)

	// A malformed location surfaces the getPoolConfig error.
	_, err = ExecCmd(&source.Source{
		Handle: "@h", Location: location.Parse(drivertype.Pg, "://bad"),
	}, &ExecToolParams{})
	require.Error(t, err)
}

package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"image/gif"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestConfigWriteOnFreshInstall verifies that sq can write
// to the config store when there is no existing config.
func TestConfigWriteOnFreshInstall(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	cfgDir := tu.TempDir(t)
	t.Setenv(config.EnvarConfigDir, cfgDir)
	ctx := context.Background()

	// We want to write to the config, it doesn't matter what
	// we write, just that we write something.
	args := []string{"config", "set", cli.OptPingCmdTimeout.Key(), "3m33s"}

	err := cli.Execute(ctx, nil, os.Stdin, os.Stdout, os.Stderr, args)
	require.NoError(t, err)

	args = []string{"config", "get", cli.OptPingCmdTimeout.Key()}
	buf := &bytes.Buffer{}
	err = cli.Execute(ctx, nil, os.Stdin, buf, os.Stderr, args)
	require.NoError(t, err)
	require.Equal(t, "3m33s\n", buf.String())
}

// TestExecute_FlagArgBootstrap uses Execute because ExecuteWith receives
// a run whose config has already been loaded.
func TestExecute_FlagArgBootstrap(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	t.Setenv(config.EnvarConfigDir, tu.TempDir(t))
	t.Setenv(config.EnvarLogEnabled, "false")
	logPath := filepath.Join(tu.TempDir(t), "sq.log")
	t.Setenv(config.EnvarLogPath, logPath)
	stdin, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, stdin.Close()) })

	// Only the explicitly selected config produces JSON.
	cfgDir := tu.TempDir(t)
	exec := func(t *testing.T, args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		err := cli.Execute(t.Context(), nil, stdin, &stdout, &stderr, args)
		require.NoError(t, err, stderr.String())
		return stdout.String()
	}
	exec(t, "--config", cfgDir, "config", "set", "format", "json")
	exec(t, "--config", cfgDir, "config", "set", "error.format", "json")

	for _, value := range []string{"--config", "--help", "--debug.pprof", "--log=true"} {
		t.Run(value, func(t *testing.T) {
			want := fmt.Sprintf(`[{"$name":%q}]`, value)
			require.JSONEq(t, want, exec(t, "--config", cfgDir, "slq", "--arg", "name", value, "$name"))
			require.JSONEq(t, want, exec(t, "--config", cfgDir, "--arg", "name", value, "$name"))
			require.NoFileExists(t, logPath)
		})
	}

	require.JSONEq(t, `[{"$name":"--"}]`, exec(t, "slq", "--arg", "name", "--", "--config", cfgDir, "$name"))

	t.Run("config_after_invalid_key", func(t *testing.T) {
		// A fallback config error must not hide the invalid key.
		fallback := tu.TempDir(t)
		t.Setenv(config.EnvarConfigDir, fallback)
		require.NoError(t, os.WriteFile(filepath.Join(fallback, "sq.yml"), []byte("options: ["), 0o600))

		for _, args := range [][]string{
			{"--arg", "bad.key", "VALUE", "--config", cfgDir, ".data"},
			{"slq", "--arg", "bad.key", "--log=true", "--config", cfgDir, "--arg", "other.key", "VALUE", "--", ".data"},
		} {
			var stdout, stderr bytes.Buffer
			err := cli.Execute(t.Context(), nil, stdin, &stdout, &stderr, args)
			require.ErrorContains(t, err, "invalid --arg key: bad.key")
			require.JSONEq(t, `{"error":"invalid --arg key: bad.key"}`, stderr.String())
			require.NoFileExists(t, logPath)
		}
	})
}

func TestCmdX(t *testing.T) {
	t.Parallel()

	tr := testrun.New(context.Background(), t, nil)
	require.NoError(t, tr.Exec("x"))
	require.Contains(t, tr.OutString(), "Run hidden dev/test commands")

	tr = testrun.New(context.Background(), t, nil)
	require.ErrorContains(t, tr.Exec("x", "lock-configg"), `unknown command "lock-configg"`)
}

// TestExecute_headerShorthand checks that -h means --header. pflag treats -h
// as a request for help in a flag set that doesn't define it, which made the
// startup code that reads --config and the log flags fail.
func TestExecute_headerShorthand(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	t.Setenv(config.EnvarConfigDir, tu.TempDir(t))
	t.Setenv(config.EnvarLogEnabled, "false")
	stdin, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, stdin.Close()) })

	exec := func(args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		require.NoError(t, cli.Execute(t.Context(), nil, stdin, &stdout, &stderr, args), "args: %q", args)
		return stdout.String()
	}

	// Turn the header off, so that only the flag prints it.
	exec("config", "set", "header", "false")
	require.Equal(t, "1\n", exec("1:n", "--csv"))
	require.Equal(t, "n\n1\n", exec("1:n", "--csv", "--header"))
	require.Equal(t, "n\n1\n", exec("1:n", "--csv", "-h"))
	require.Equal(t, "n\n1\n", exec("1:n", "-Ch"))
}

func TestExecute_groupedOutputFlag(t *testing.T) {
	t.Chdir(tu.TempDir(t))

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Add(*th.Source(sakila.SL3))
	require.NoError(t, tr.Exec("-Mo", "out", "inspect", sakila.SL3))
	require.Empty(t, tr.OutString())
	inspectOut, err := os.ReadFile("out")
	require.NoError(t, err)
	require.Contains(t, string(inspectOut), sakila.SL3)

	for _, args := range [][]string{
		nil,
		{"--arg", "name", "-M"},
		{"--arg", "name:-M"},
		{"--arg=name:-M"},
	} {
		tr = testrun.New(th.Context, t, nil)
		args = append(args, "-Mo", "completion", "1+2", "--json")
		require.NoError(t, tr.Exec(args...), "args: %q", args)
		require.Empty(t, tr.OutString())
		queryOut, err := os.ReadFile("completion")
		require.NoError(t, err)
		require.JSONEq(t, `[{"1+2":3}]`, string(queryOut))
	}
}

func TestExecute_groupedShorthandUsesCommandFlags(t *testing.T) {
	t.Chdir(tu.TempDir(t))
	require.NoError(t, os.WriteFile("db", []byte("keep"), 0o600))

	th := testh.New(t)
	for _, args := range [][]string{
		{"-co", "db", "exec"},
		{"-c", "-Mo", "db", "exec"},
	} {
		tr := testrun.New(th.Context, t, nil).Add(*th.Source(sakila.SL3))
		require.ErrorContains(t, tr.Exec(args...), "db exec:", "args: %q", args)
		out, err := os.ReadFile("db")
		require.NoError(t, err)
		require.Equal(t, "keep", string(out))
	}
}

func TestCmdHelp_topic(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	for _, topic := range [][]string{
		nil,
		{"inspect"},
		{"config", "keyring"},
		{"config", "set"},
		{"slq"},
		{"man"},
		{"x", "progress"},
	} {
		want := testrun.New(th.Context, t, nil)
		require.NoError(t, want.Exec(append(topic, "--help")...))
		got := testrun.New(th.Context, t, nil)
		require.NoError(t, got.Exec(append([]string{"help"}, topic...)...))
		require.Equal(t, want.OutString(), got.OutString())
	}

	tr := testrun.New(th.Context, t, nil)
	require.ErrorContains(t, tr.Exec("help", "inspect", "unknown"), "unknown help topic")
}

func TestCmdHelp_unusableTempDir(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	dir := tu.TempDir(t)
	tempFile := filepath.Join(dir, "temp-file")
	require.NoError(t, os.WriteFile(tempFile, nil, 0o600))
	t.Setenv("TMPDIR", tempFile)
	t.Setenv("TMP", tempFile)
	t.Setenv("TEMP", tempFile)
	t.Setenv(config.EnvarConfig, dir)
	t.Setenv(config.EnvarLogEnabled, "false")

	var want, got, stderr bytes.Buffer
	require.NoError(t,
		cli.Execute(t.Context(), nil, os.Stdin, &want, &stderr, []string{"inspect", "--help"}),
		stderr.String())
	require.NoError(t,
		cli.Execute(t.Context(), nil, os.Stdin, &got, &stderr, []string{"help", "inspect"}),
		stderr.String())
	require.Equal(t, want.String(), got.String())

	args := []string{"help", "unknown", "--error.format", "json"}
	require.ErrorContains(t, cli.Execute(t.Context(), nil, os.Stdin, &got, &stderr, args), "unknown help topic")
	require.JSONEq(t, `{"error":"unknown help topic \"unknown\""}`, stderr.String())
}

func TestSmoke(t *testing.T) {
	t.Parallel()
	// Execute a bunch of smoke test cases.

	testCases := []struct {
		// errBecause, if non-empty, indicates an error is expected.
		errBecause string
		a          []string
	}{
		{a: []string{"ls"}},
		{a: []string{"ls", "-v"}},
		{a: []string{"ls", "--help"}},
		{a: []string{"inspect"}, errBecause: "no active data source"},
		{a: []string{"inspect", "--help"}},
		{a: []string{"version"}},
		{a: []string{"version", "--help"}},
		{a: []string{"--version"}},
		{a: []string{"help"}},
		{a: []string{"--help"}},
		{a: []string{"ping", "/"}},
		{a: []string{"ping", "--help"}},
		{a: []string{"ping"}, errBecause: "no active data source"},
	}

	for _, tc := range testCases {
		t.Run(strings.Join(tc.a, "_"), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()

			tr := testrun.New(ctx, t, nil)
			ru, out, errOut := tr.Run, tr.Out, tr.ErrOut
			err := cli.ExecuteWith(ctx, ru, tc.a)

			// We log sq's output before doing assert, because it reads
			// better in testing's output that way.
			if out.Len() > 0 {
				t.Log(strings.TrimSuffix(out.String(), "\n"))
			}
			if errOut.Len() > 0 {
				t.Log(strings.TrimSuffix(errOut.String(), "\n"))
			}

			if tc.errBecause != "" {
				assert.Error(t, err, tc.errBecause)
			} else {
				assert.NoError(t, err, tc.errBecause)
			}
		})
	}
}

// TestCreateTable_bytes verifies that binary data (kind.Bytes) can be correctly
// inserted into SQL databases via the driver's table creation and batch insert
// mechanisms. This is a critical test because binary data handling varies
// significantly across database drivers and requires proper encoding/escaping.
//
// The test performs the following steps for each SQL database:
//  1. Creates a new table with two columns: a text column (col_name) and a
//     bytes column (col_bytes)
//  2. Reads a binary GIF image file (the Go gopher mascot) from the test fixtures
//  3. Inserts a single row containing the filename and the raw image bytes
//  4. Verifies that exactly 1 row was inserted successfully
//  5. Cleans up by dropping the test table
//
// This exercises the full write path for binary data: schema creation via
// CreateTable, type mapping for kind.Bytes to the database-specific binary type
// (e.g., BLOB, BYTEA, VARBINARY), and data insertion via the batch insert
// mechanism with proper binary encoding.
func TestCreateTable_bytes(t *testing.T) {
	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			th, src, _, _, _ := testh.NewWith(t, handle)

			tblDef := schema.NewTable(
				stringz.UniqTableName("test_bytes"),
				[]string{"col_name", "col_bytes"},
				[]kind.Kind{kind.Text, kind.Bytes},
			)

			fBytes := proj.ReadFile(fixt.GopherPath)
			data := []any{fixt.GopherFilename, fBytes}

			require.Equal(t, int64(1), th.CreateTable(true, src, tblDef, data))
			th.DropTable(src, tablefq.New(tblDef.Name))
		})
	}
}

// TestOutputRaw verifies that the --raw output format correctly outputs binary
// data without any encoding or transformation. This is critical for use cases
// where users want to extract binary content (images, documents, etc.) directly
// from a database to a file or pipe it to another program.
//
// The test performs the following steps for each SQL database:
//  1. Reads a binary GIF image file (the Go gopher mascot) and validates it
//     can be decoded as a valid GIF
//  2. Creates a table with text and bytes columns, inserting the image data
//  3. Queries the data back via libsq and verifies the bytes match exactly,
//     confirming the database driver correctly handles binary roundtrip
//  4. Tests CLI raw output to a file using "sq sql --raw --output=/path/to/file"
//     and verifies the output file contains the exact original bytes and is
//     a valid GIF
//  5. Tests CLI raw output to stdout using "sq sql --raw" and verifies stdout
//     contains the exact original bytes
//
// This exercises the complete binary data pipeline: storage in the database,
// retrieval through the driver, and output through the CLI's raw format writer
// without corruption or unwanted encoding (e.g., base64, hex).
func TestOutputRaw(t *testing.T) {
	t.Parallel()

	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th, src, _, _, _ := testh.NewWith(t, handle)
			tu.SkipIf(t, src.Type() == drivertype.ClickHouse,
				"ClickHouse: kind.Bytes roundtrips as kind.Text (see drivers/clickhouse/README.md Known Limitation #4)")

			// Sanity check
			wantBytes := proj.ReadFile(fixt.GopherPath)
			require.Equal(t, fixt.GopherSize, len(wantBytes))
			_, err := gif.Decode(bytes.NewReader(wantBytes))
			require.NoError(t, err)

			tblDef := schema.NewTable(
				stringz.UniqTableName("test_bytes"),
				[]string{"col_name", "col_bytes"},
				[]kind.Kind{kind.Text, kind.Bytes},
			)

			// Create the table and insert data
			insertRow := []any{fixt.GopherFilename, wantBytes}
			require.Equal(t, int64(1), th.CreateTable(true, src, tblDef, insertRow))
			defer th.DropTable(src, tablefq.New(tblDef.Name))

			// 1. Query and check that libsq is returning bytes correctly.
			query := fmt.Sprintf("SELECT col_bytes FROM %s WHERE col_name = '%s'",
				tblDef.Name, fixt.GopherFilename)
			sink, err := th.QuerySQL(src, nil, query)
			require.NoError(t, err)

			require.Equal(t, 1, len(sink.Recs))
			require.Equal(t, kind.Bytes, sink.RecMeta[0].Kind())
			dbBytes, ok := sink.Recs[0][0].([]byte)
			require.True(t, ok)
			require.Equal(t, fixt.GopherSize, len(dbBytes))
			require.Equal(t, wantBytes, dbBytes)

			// 1. Now that we've verified libsq, we'll test cli. First
			// using using --output=/path/to/file
			tmpDir, err := os.MkdirTemp("", "")
			require.NoError(t, err)
			outputPath := filepath.Join(tmpDir, "gopher.gif")
			t.Cleanup(func() {
				os.RemoveAll(outputPath)
			})

			tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
			err = tr.Exec("sql", "--raw", "--output="+outputPath, query)
			require.NoError(t, err)

			outputBytes, err := os.ReadFile(outputPath)
			require.NoError(t, err)
			require.Equal(t, fixt.GopherSize, len(outputBytes))
			_, err = gif.Decode(bytes.NewReader(outputBytes))
			require.NoError(t, err)

			// 2. Now test that stdout also gets the same data
			tr = testrun.New(th.Context, t, nil).Add(*src).Hush()
			err = tr.Exec("sql", "--raw", query)
			require.NoError(t, err)
			require.Equal(t, wantBytes, tr.Out.Bytes())
		})
	}
}

func TestExprNoSource(t *testing.T) {
	testCases := []struct {
		in   string
		want []string
	}{
		{"1+2", []string{"3"}},
		{"1+2*3", []string{"7"}},
		{"( 1+2 ) *3", []string{"9"}},
		{"( 1+2 ) *3, 9*11+1", []string{"9", "100"}},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			tr := testrun.New(context.Background(), t, nil).Hush()
			err := tr.Exec("--csv", "--no-header", tc.in)
			require.NoError(t, err)
			results := tr.BindCSV()
			require.Len(t, results, 1)
			require.Equal(t, tc.want, results[0])
		})
	}
}

func TestSQLiteStdin(t *testing.T) {
	t.Parallel()

	tr := testrun.New(context.Background(), t, nil).Hush()

	// Test SLQ query
	err := tr.Exec(
		"--input",
		proj.Abs("drivers/sqlite3/testdata/sakila.db"),
		"--csv",
		"--header",
		".actor",
	)
	require.NoError(t, err)
	gotCSV := tr.BindCSV()
	require.Len(t, gotCSV, sakila.TblActorCount+1) // +1 for header
	require.Equal(t, gotCSV[0], sakila.TblActorCols())

	// Test SQL query
	err = tr.Reset().Exec(
		"sql",
		"--input",
		proj.Abs("drivers/sqlite3/testdata/sakila.db"),
		"--csv",
		"--header",
		"SELECT * FROM actor",
	)
	require.NoError(t, err)
	gotCSV = tr.BindCSV()
	require.Len(t, gotCSV, sakila.TblActorCount+1) // +1 for header
	require.Equal(t, gotCSV[0], sakila.TblActorCols())

	// Test inspect
	err = tr.Reset().Exec(
		"--input",
		proj.Abs("drivers/sqlite3/testdata/sakila.db"),
		"inspect",
		"--json",
	)
	require.NoError(t, err)
	gotMap := tr.BindMap()
	require.Equal(t, drivertype.SQLite.String(), gotMap["db_driver"])
	require.Equal(t, source.StdinHandle, gotMap["handle"])
	require.Len(t, gotMap["tables"], 23) // 16 tables + 7 views
}

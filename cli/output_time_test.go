package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// newTimeTextRun returns a run with a SQLite source that has a TIME column.
// SQLite returns such a column's values as text, as it does for the time
// columns of an ingested CSV.
func newTimeTextRun(t *testing.T) *testrun.TestRun {
	t.Helper()
	tr := testrun.New(t.Context(), t, nil).Hush()
	src := source.Source{
		Handle:   "@times",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.Join(tu.TempDir(t), "times.db")),
	}
	tr.Add(src)
	require.NoError(t, tr.Exec("sql", "--src=@times",
		"CREATE TABLE t (id INTEGER PRIMARY KEY, t TIME); "+
			"INSERT INTO t VALUES (1, '13:14:15.5'), (2, '100:00:00'), (3, NULL)"))
	return tr
}

// TestFormatTime_Text verifies that format.time applies to a time that the
// driver returns as text, in each output format.
func TestFormatTime_Text(t *testing.T) {
	tr := newTimeTextRun(t)

	testCases := []struct {
		format string
		want   string
	}{
		{"--text", "1   13h14\n2   100:00:00\n3   NULL\n"},
		{"--csv", "1,13h14\n2,100:00:00\n3,\n"},
		{"--tsv", "1\t13h14\n2\t100:00:00\n3\t\n"},
		{"--jsonl", `{"id": 1, "t": "13h14"}` + "\n" + `{"id": 2, "t": "100:00:00"}` + "\n" + `{"id": 3, "t": null}` + "\n"},
		{"--jsona", `[1, "13h14"]` + "\n" + `[2, "100:00:00"]` + "\n" + "[3, null]\n"},
		{"--json", `"t": "13h14"`},
		{"--yaml", "- id: 1\n  t: 13h14\n- id: 2\n  t: 100:00:00\n- id: 3\n  t: null\n"},
		{"--xml", "<t>13h14</t>"},
		{"--html", "<td>13h14</td>"},
		{"--markdown", "| 1 | 13h14 |\n| 2 | 100:00:00 |\n| 3 |  |\n"},
		{"--raw", "113h142100:00:003"},
	}

	for _, tc := range testCases {
		t.Run(tc.format, func(t *testing.T) {
			tr := testrun.New(t.Context(), t, tr).Hush()
			require.NoError(t, tr.Exec("@times.t", tc.format, "--format.time=%Hh%M"))
			require.Contains(t, tr.Out.String(), tc.want)

			// If format.time isn't set, the text is printed as it is. The default
			// format would drop the fractional seconds.
			tr = testrun.New(t.Context(), t, tr).Hush()
			require.NoError(t, tr.Exec("@times.t", tc.format))
			require.Contains(t, tr.Out.String(), "13:14:15.5")
			require.Contains(t, tr.Out.String(), "100:00:00")
		})
	}
}

// TestFormatTime_Text_Number verifies that format.time.number applies to a
// time that the driver returns as text.
func TestFormatTime_Text_Number(t *testing.T) {
	tr := newTimeTextRun(t)

	for _, tc := range []struct{ number, want string }{
		{"true", `{"t": 13}`},
		{"false", `{"t": "13"}`},
	} {
		tr := testrun.New(t.Context(), t, tr).Hush()
		require.NoError(t, tr.Exec("@times.t | .t | .[0:1]", "--jsonl",
			"--format.time=%H", "--format.time.number="+tc.number))
		require.Equal(t, tc.want+"\n", tr.Out.String())
	}
}

// TestFormatTime_CSV verifies that format.time applies to a time column of a
// CSV file.
func TestFormatTime_CSV(t *testing.T) {
	tr := testrun.New(t.Context(), t, nil).Hush().PipeStdin("id,t\n1,13:14:15\n2,14:15:16\n")
	require.NoError(t, tr.Exec("--ingest.driver=csv", "--ingest.header=true", ".data", "--csv", "--format.time=%Hh%M"))
	require.Equal(t, "id,t\n1,13h14\n2,14h15\n", tr.Out.String())
}

// TestFormatTime_Text_Diff verifies that sq diff applies format.time to a time
// that the driver returns as text, and prints it in full if it isn't set.
func TestFormatTime_Text_Diff(t *testing.T) {
	dir := tu.TempDir(t)
	c1, c2 := filepath.Join(dir, "c1.csv"), filepath.Join(dir, "c2.csv")
	require.NoError(t, os.WriteFile(c1, []byte("id,t\n1,13:14:15\n2,14:15:16\n"), 0o600))
	require.NoError(t, os.WriteFile(c2, []byte("id,t\n1,13:14:15\n2,15:15:16\n"), 0o600))

	tr := testrun.New(t.Context(), t, nil).Hush()
	tr.Add(
		source.Source{Handle: "@c1", Location: location.Parse(drivertype.CSV, c1)},
		source.Source{Handle: "@c2", Location: location.Parse(drivertype.CSV, c2)},
	)

	for _, format := range []string{"text", "csv", "tsv", "jsonl", "json", "yaml", "xml", "html", "markdown"} {
		t.Run(format, func(t *testing.T) {
			tr := testrun.New(t.Context(), t, tr).Hush()
			err := tr.Exec("diff", "--data", "@c1.data", "@c2.data", "--format", format)
			require.Equal(t, 1, errz.ExitCode(err))
			require.Contains(t, tr.Out.String(), "14:15:16")
			require.Contains(t, tr.Out.String(), "15:15:16")

			tr = testrun.New(t.Context(), t, tr).Hush()
			require.NoError(t, tr.Exec("config", "set", "format.time", "%Hh%M"))
			tr = testrun.New(t.Context(), t, tr).Hush()
			err = tr.Exec("diff", "--data", "@c1.data", "@c2.data", "--format", format)
			require.Equal(t, 1, errz.ExitCode(err))
			require.Contains(t, tr.Out.String(), "14h15")
			require.Contains(t, tr.Out.String(), "15h15")
			require.NotContains(t, tr.Out.String(), ":15:16")

			tr = testrun.New(t.Context(), t, tr).Hush()
			require.NoError(t, tr.Exec("config", "set", "format.time", "-D"))
		})
	}
}

// TestIngestTime_Fraction verifies that a time in a CSV, JSON or JSONL file
// keeps its fractional seconds.
func TestIngestTime_Fraction(t *testing.T) {
	const want = `{"id": 1, "t": "13:14:15.5"}` + "\n" +
		`{"id": 2, "t": "13:14:15.123456789"}` + "\n" +
		`{"id": 3, "t": "13:14:15"}` + "\n"

	for _, tc := range []struct{ name, data string }{
		{"t.csv", "id,t\n1,13:14:15.5\n2,13:14:15.123456789\n3,13:14:15\n"},
		{"t.jsonl", `{"id":1,"t":"13:14:15.5"}` + "\n" + `{"id":2,"t":"13:14:15.123456789"}` + "\n" +
			`{"id":3,"t":"13:14:15"}` + "\n"},
		{"t.json", `[{"id":1,"t":"13:14:15.5"},{"id":2,"t":"13:14:15.123456789"},{"id":3,"t":"13:14:15"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(tu.TempDir(t), tc.name)
			require.NoError(t, os.WriteFile(path, []byte(tc.data), 0o600))
			tr := testrun.New(t.Context(), t, nil).Hush()
			require.NoError(t, tr.Exec("add", path, "--handle=@times"))

			tr = testrun.New(t.Context(), t, tr).Hush()
			require.NoError(t, tr.Exec("@times.data", "--jsonl"))
			require.Equal(t, want, tr.Out.String())
		})
	}
}

// TestIngestTime_Fraction_Diff verifies that sq diff --data finds a change in
// only the fractional seconds of a time in a CSV.
func TestIngestTime_Fraction_Diff(t *testing.T) {
	dir := tu.TempDir(t)
	tr := testrun.New(t.Context(), t, nil).Hush()
	for handle, data := range map[string]string{"left": "id,t\n1,13:14:15.5\n", "right": "id,t\n1,13:14:15.6\n"} {
		path := filepath.Join(dir, handle+".csv")
		require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
		require.NoError(t, tr.Exec("add", path, "--handle=@"+handle))
		tr = testrun.New(t.Context(), t, tr).Hush()
	}

	err := tr.Exec("diff", "@left.data", "@right.data", "--data", "--format=csv")
	require.Equal(t, 1, errz.ExitCode(err))
	require.Contains(t, tr.Out.String(), "-1,13:14:15.5\n+1,13:14:15.6\n")
}

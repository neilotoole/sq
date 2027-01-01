package cli_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	excelize "github.com/xuri/excelize/v2"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// xlsxSheet is a worksheet, as returned by readXLSX.
type xlsxSheet struct {
	name string
	rows [][]string
}

// readXLSX returns the worksheets of the XLSX file in data, in order.
func readXLSX(t *testing.T, data []byte) []xlsxSheet {
	t.Helper()
	xf, err := excelize.OpenReader(bytes.NewReader(data))
	require.NoError(t, err)
	defer func() { require.NoError(t, xf.Close()) }()

	var sheets []xlsxSheet
	for _, name := range xf.GetSheetList() {
		rows, err := xf.GetRows(name)
		require.NoError(t, err)
		sheets = append(sheets, xlsxSheet{name: name, rows: rows})
	}
	return sheets
}

// TestCmdSQL_XLSX verifies that each result gets its own worksheet. See gh2481.
func TestCmdSQL_XLSX(t *testing.T) {
	t.Parallel()
	const three = "SELECT 1 AS a; PRAGMA shrink_memory; SELECT 2 AS b, 'x' AS c;\nCREATE TABLE t(a); SELECT 3 AS d WHERE 0"
	wantThree := []xlsxSheet{
		{"data", [][]string{{"a"}, {"1"}}},
		{"data2", [][]string{{"b", "c"}, {"2", "x"}}},
		{"data3", [][]string{{"d"}}},
	}

	testCases := []struct {
		name        string
		sql         string
		args        []string
		want        []xlsxSheet
		wantSummary string
	}{
		{name: "one", sql: "SELECT 1 AS a", want: wantThree[:1]},
		{
			name: "one_after_no_result", sql: "PRAGMA foreign_keys(1); SELECT 1 AS a", want: wantThree[:1],
			wantSummary: "2 statements executed, 0 rows affected\n",
		},
		{name: "three", sql: three, want: wantThree, wantSummary: "5 statements executed, 0 rows affected\n"},
		{
			name: "no_header", sql: "SELECT 1 AS a; SELECT 2 AS b", args: []string{"--no-header"},
			want:        []xlsxSheet{{"data", [][]string{{"1"}}}, {"data2", [][]string{{"2"}}}},
			wantSummary: "2 statements executed, 0 rows affected\n",
		},
	}

	for _, tc := range testCases {
		for _, isScript := range []bool{false, true} {
			name := tc.name + "/arg"
			sqlArgs := []string{tc.sql}
			wantSummary := tc.wantSummary
			if isScript {
				name = tc.name + "/script"
				sqlArgs = []string{"--script", writeScript(t, tc.sql)}
				if wantSummary == "" {
					wantSummary = "1 statement executed, 0 rows affected\n"
				}
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				args := append(append([]string{"sql", "--xlsx"}, tc.args...), sqlArgs...)

				tr := newScriptRun(t).Hush()
				require.NoError(t, tr.Exec(args...))
				require.Equal(t, tc.want, readXLSX(t, tr.Out.Bytes()))
				require.Equal(t, wantSummary, tr.ErrOut.String())

				out := filepath.Join(tu.TempDir(t), "out.xlsx")
				tr = newScriptRun(t).Hush()
				require.NoError(t, tr.Exec(append(args, "-o", out)...))
				require.Empty(t, tr.Out.String())
				got, err := os.ReadFile(out)
				require.NoError(t, err)
				require.Equal(t, tc.want, readXLSX(t, got))
			})
		}
	}
}

// TestCmdSQL_XLSX_NoResults verifies that no workbook is written if there are no
// results.
func TestCmdSQL_XLSX_NoResults(t *testing.T) {
	t.Parallel()
	tr := newScriptRun(t)
	require.NoError(t, tr.Exec("sql", "--xlsx", "CREATE TABLE t(a); INSERT INTO t VALUES (1)"))
	require.Equal(t, "2 statements executed, 1 row affected\n", tr.Out.String())

	require.Error(t, tr.Reset().Exec("sql", "--xlsx", "nope; SELECT 1"))
	require.Empty(t, tr.Out.String())
}

// TestCmdSQL_XLSX_StmtFails verifies that if a statement fails, the workbook on
// stdout has the results until then, but --output writes no file.
func TestCmdSQL_XLSX_StmtFails(t *testing.T) {
	t.Parallel()
	first := []xlsxSheet{{"data", [][]string{{"a"}, {"1"}}}, {"data2", [][]string{{"b"}, {"2"}}}}

	t.Run("syntax", func(t *testing.T) {
		t.Parallel()
		tr := newScriptRun(t).Hush()
		const input = "SELECT 1 AS a; SELECT 2 AS b;\nnope; SELECT 3 AS c"
		require.EqualError(t, tr.Exec("sql", "--xlsx", input),
			`sql: <sql>:2: statement 3 failed (2 completed): near "nope": syntax error`)
		require.Equal(t, first, readXLSX(t, tr.Out.Bytes()))
	})

	// As in other formats, the rows that the failed statement returned are in the
	// output.
	t.Run("partway", func(t *testing.T) {
		t.Parallel()
		const numRows = 5000
		const input = `SELECT 1 AS a; SELECT 2 AS b;
WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c WHERE x < 5000)
SELECT CASE WHEN x < 5000 THEN x ELSE abs(-9223372036854775807-1) END AS y FROM c`
		tr := newScriptRun(t).Hush()
		require.EqualError(t, tr.Exec("sql", "--xlsx", input),
			`sql: <sql>:2: statement 3 failed (2 completed): integer overflow`)
		got := readXLSX(t, tr.Out.Bytes())
		require.Len(t, got, 3)
		require.Equal(t, first, got[:2])
		require.Equal(t, "data3", got[2].name)
		// The last rows may not have reached the writer when the statement failed.
		require.Greater(t, len(got[2].rows), 1)
		require.Equal(t, [][]string{{"y"}, {"1"}}, got[2].rows[:2])
		require.LessOrEqual(t, len(got[2].rows), numRows)
	})

	t.Run("output_file", func(t *testing.T) {
		t.Parallel()
		fpath := writeOldOutput(t)
		tr := newScriptRun(t).Hush()
		require.Error(t, tr.Exec("sql", "--xlsx", "-o", fpath, "SELECT 1; nope"))
		requireOnlyFile(t, fpath, oldOutput)

		dir := tu.TempDir(t)
		require.Error(t, tr.Reset().Exec("sql", "--xlsx", "-o", filepath.Join(dir, "new.xlsx"), "SELECT 1; nope"))
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Empty(t, entries)
	})
}

// TestCmdSQL_XLSX_LongText verifies that sq returns an error if text is too long for
// a cell, and that --output writes no file. See gh2084.
func TestCmdSQL_XLSX_LongText(t *testing.T) {
	t.Parallel()
	const long = "SELECT 1 AS a, printf('%.*c', 40000, 'x') AS b"
	const wantErr = "excel: column {b}: cell B2: text has 40000 characters, but Excel allows 32767"

	t.Run("slq", func(t *testing.T) {
		t.Parallel()
		tr := newScriptRun(t).Hush()
		require.NoError(t, tr.Exec("sql", "CREATE TABLE t AS "+long))
		require.EqualError(t, tr.Reset().Exec("slq", "--xlsx", ".t"), wantErr)
		require.Empty(t, tr.Out.String())
	})

	// As with a statement that fails, stdout gets the results until then.
	t.Run("one", func(t *testing.T) {
		t.Parallel()
		tr := newScriptRun(t).Hush()
		require.EqualError(t, tr.Exec("sql", "--xlsx", long), wantErr)
		got := readXLSX(t, tr.Out.Bytes())
		require.Len(t, got, 1)
		require.Equal(t, []string{"a", "b"}, got[0].rows[0])
	})

	t.Run("output_file", func(t *testing.T) {
		t.Parallel()
		fpath := writeOldOutput(t)
		require.EqualError(t, newScriptRun(t).Hush().Exec("sql", "--xlsx", "-o", fpath, long), wantErr)
		requireOnlyFile(t, fpath, oldOutput)
	})

	t.Run("several", func(t *testing.T) {
		t.Parallel()
		tr := newScriptRun(t).Hush()
		err := tr.Exec("sql", "--xlsx", "SELECT 1 AS a; "+long+"; SELECT 3 AS c")
		require.ErrorContains(t, err, wantErr)
		require.ErrorContains(t, err, "statement 2")
		got := readXLSX(t, tr.Out.Bytes())
		require.Len(t, got, 2)
		require.Equal(t, xlsxSheet{"data", [][]string{{"a"}, {"1"}}}, got[0])
	})
}

// TestCmdSQL_XLSX_OutputFails verifies that sq returns an error if the workbook
// can't be written. That's only known once all the statements have run, because
// the workbook is written at the end.
func TestCmdSQL_XLSX_OutputFails(t *testing.T) {
	t.Parallel()
	const wantErr = "excel: unable to write XLSX: disk full"

	testCases := []struct {
		name string
		args func(t *testing.T) []string
		want string
	}{
		{"one", func(*testing.T) []string { return []string{"SELECT 1"} }, wantErr},
		{"several", func(*testing.T) []string { return []string{"SELECT 1; SELECT 2"} }, "sql: " + wantErr},
		{"script", func(t *testing.T) []string {
			t.Helper()
			return []string{"--script", writeScript(t, "SELECT 1; SELECT 2")}
		}, "sql: " + wantErr},
		{
			// The error of the statement is the one that matters.
			"stmt_fails_too", func(*testing.T) []string { return []string{"SELECT 1; nope"} },
			`sql: <sql>:1: statement 2 failed (1 completed): near "nope": syntax error`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tr := newScriptRun(t).Hush()
			tr.Run.Stdout = failWriter{err: errors.New("disk full")}
			require.EqualError(t, tr.Exec(append([]string{"sql", "--xlsx"}, tc.args(t)...)...), tc.want)
			require.NotContains(t, tr.ErrOut.String(), "executed")
		})
	}
}

// TestCmdSQL_XLSX_Batch verifies that a statement with several results has a
// worksheet for each. To sq, a SQL Server batch is one statement.
func TestCmdSQL_XLSX_Batch(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil).Hush().Add(*th.Source(sakila.MS))
	require.NoError(t, tr.Exec("sql", "--xlsx", "SELECT 1 AS a; SELECT 2 AS b"))
	require.Equal(t, []xlsxSheet{
		{"data", [][]string{{"a"}, {"1"}}},
		{"data2", [][]string{{"b"}, {"2"}}},
	}, readXLSX(t, tr.Out.Bytes()))
}

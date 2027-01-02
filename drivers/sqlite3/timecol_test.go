package sqlite3_test

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// timeColTypes are the declared types for which go-sqlite3 converts a value
// to a time.Time.
var timeColTypes = []string{"DATE", "DATETIME", "TIMESTAMP", "timestamp", "TIMESTAMP WITH TIME ZONE"}

// newTimeColDB returns the path of a new SQLite DB, with a table t that has a
// column c0, c1 and so on for each of timeColTypes. Each of vals, which are SQL
// literals, is a row, with that value in every column.
func newTimeColDB(t *testing.T, vals []string) string {
	t.Helper()
	fp := filepath.Join(tu.TempDir(t), "time.db")
	db, err := sql.Open("sqlite3", fp)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()

	_, err = db.ExecContext(t.Context(), `CREATE TABLE t (id INTEGER PRIMARY KEY, c0 DATE, c1 DATETIME,
c2 TIMESTAMP, c3 timestamp, c4 TIMESTAMP WITH TIME ZONE)`)
	require.NoError(t, err)
	for _, v := range vals {
		_, err = db.ExecContext(t.Context(), "INSERT INTO t (c0, c1, c2, c3, c4) VALUES ("+
			v+","+v+","+v+","+v+","+v+")")
		require.NoError(t, err)
	}
	return fp
}

func queryTimeCols(t *testing.T, th *testh.Helper, src *source.Source) []any {
	t.Helper()
	sink := &testh.RecordSink{}
	recw := output.NewRecordWriterAdapter(th.Context, sink)
	err := libsq.QuerySQL(th.Context, th.Open(src), nil, recw, nil, "SELECT c0, c1, c2, c3, c4 FROM t ORDER BY id")
	require.NoError(t, err)
	_, err = recw.Wait()
	require.NoError(t, err)

	got := make([]any, len(sink.Recs))
	for i, rec := range sink.Recs {
		got[i] = []any(rec)
	}
	return got
}

// TestQueryTimeColumn_Unparseable verifies that text that isn't a date, in a
// column of a date or time type, is returned as it's stored. The DB driver
// would return it as 0001-01-01. See #1826.
func TestQueryTimeColumn_Unparseable(t *testing.T) {
	want := []string{
		"not-a-date", "2024-13-45", "", "Thu, 02 Jan 2020 13:14:15 CET", "0000-00-00", " 2020-01-02", "Z", "not-a-dateZ",
		"2024-07-15 12:34:56 EST", "2024-07-15 12:34:56 -0400 EDT", "2024-07-15 12:34:56-0", "2024-07-15 -0400",
		"2024-07-15 12:34:56 +0560", "2024-07-15 12:34:56+15", "2024-07-15 12:34-2024", "2024-13-15 12:34:56 -0400",
	}
	vals := make([]string, len(want))
	for i := range want {
		vals[i] = "'" + want[i] + "'"
	}

	th := testh.New(t)
	src := th.Add(&source.Source{
		Handle:   "@timecol",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+newTimeColDB(t, vals)),
	})

	got := queryTimeCols(t, th, src)
	require.Len(t, got, len(want))
	for i := range want {
		for j, v := range got[i].([]any) {
			require.Equal(t, want[i], v, "%q in a %s column", want[i], timeColTypes[j])
		}
	}
}

// TestQueryTimeColumn_SameAsDriver verifies that the values that the DB driver
// can convert are the same as those that it returns, including with its _loc
// param. A real 0001-01-01 is still a time.
func TestQueryTimeColumn_SameAsDriver(t *testing.T) {
	vals := []string{
		"NULL", "'0001-01-01'", "'0001-01-01 00:00:00'",
		"'2024-01-15'", "'2024-01-15Z'", "'2024-01-15 12:34'", "'2024-01-15T12:34'", "'2024-01-15 12:34:56'",
		"'2024-01-15T12:34:56Z'", "'2024-01-15 12:34:56.123456789'", "'2024-07-15 12:34:56.5+05:30'",
		"'2024-07-15T12:34:56-04:00'",
		"0", "1705322096", "-1705322096", "1705322096789", "-1705322096789", "1000000000000", "1000000000001",
	}
	fp := newTimeColDB(t, vals)

	for _, params := range []string{"", "?_loc=America%2FNew_York", "?_loc=UTC", "?_loc=auto", "?_loc=AUTO"} {
		t.Run(tu.Name("params", params), func(t *testing.T) {
			db, err := sql.Open("sqlite3", "file:"+fp+params)
			require.NoError(t, err)
			defer func() { require.NoError(t, db.Close()) }()
			rows, err := db.QueryContext(t.Context(), "SELECT c0, c1, c2, c3, c4 FROM t ORDER BY id")
			require.NoError(t, err)
			defer rows.Close()
			var want []any
			for rows.Next() {
				rec := make([]any, 5)
				require.NoError(t, rows.Scan(&rec[0], &rec[1], &rec[2], &rec[3], &rec[4]))
				want = append(want, rec)
			}
			require.NoError(t, rows.Err())
			require.Len(t, want, len(vals))

			th := testh.New(t)
			src := th.Add(&source.Source{
				Handle:   "@timecol",
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+fp+params),
			})
			got := queryTimeCols(t, th, src)
			require.Len(t, got, len(vals))
			for i := range vals {
				for j, g := range got[i].([]any) {
					w := want[i].([]any)[j]
					if w == nil {
						require.Nil(t, g, "%s", vals[i])
						continue
					}
					require.IsType(t, time.Time{}, g, "%s", vals[i])
					require.Equal(t, w.(time.Time).Format(time.RFC3339Nano), g.(time.Time).Format(time.RFC3339Nano),
						"%s in a %s column", vals[i], timeColTypes[j])
				}
			}
		})
	}
}

// TestQueryTimeColumn_Offset verifies that a date is read with its offset if the
// offset is in a form that the DB driver can't parse. As text, some databases
// would drop the offset on insert, and so store the wrong time.
func TestQueryTimeColumn_Offset(t *testing.T) {
	var vals, want []string
	for _, sep := range []string{" ", "T"} {
		for offset, wantOffset := range map[string]string{
			"-04:00": "-04:00", " -04:00": "-04:00", "  -04:00": "-04:00", "-0400": "-04:00", " -0400": "-04:00",
			"-04": "-04:00", " -04": "-04:00", "+0530": "+05:30", " +05:30 ": "+05:30", "+14": "+14:00",
		} {
			vals = append(vals,
				"'2024-07-15"+sep+"12:34:56"+offset+"'",
				"'2024-07-15"+sep+"12:34:56.5"+offset+"'",
				"'2024-07-15"+sep+"12:34"+offset+"'",
			)
			want = append(want,
				"2024-07-15T12:34:56"+wantOffset,
				"2024-07-15T12:34:56.5"+wantOffset,
				"2024-07-15T12:34:00"+wantOffset,
			)
		}
	}

	th := testh.New(t)
	src := th.Add(&source.Source{
		Handle:   "@timecol",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+newTimeColDB(t, vals)),
	})
	got := queryTimeCols(t, th, src)
	require.Len(t, got, len(vals))
	for i := range vals {
		for j, v := range got[i].([]any) {
			require.IsType(t, time.Time{}, v, "%s in a %s column", vals[i], timeColTypes[j])
			require.Equal(t, want[i], v.(time.Time).Format(time.RFC3339Nano), "%s in a %s column", vals[i], timeColTypes[j])
		}
	}
}

// TestQueryTimeColumn_Output verifies that each text output format can print a
// column whose kind comes from its first value, when that value is text and a
// later one is a date.
func TestQueryTimeColumn_Output(t *testing.T) {
	fp := newTimeColDB(t, []string{"''", "'not-a-date'", "NULL", "'2024-01-15 12:34:56+02:00'"})

	const date = "2024-01-15T12:34:56+02:00"
	for f, want := range map[string]string{
		"--text":  "id  c4\n1\n2   not-a-date\n3   NULL\n4   " + date + "\n",
		"--json":  `"c4": ""` + "\n  },\n  {\n    " + `"id": 2,` + "\n    " + `"c4": "not-a-date"` + "\n  },\n",
		"--jsona": `[1, ""]` + "\n" + `[2, "not-a-date"]` + "\n[3, null]\n" + `[4, "` + date + `"]` + "\n",
		"--jsonl": `{"id": 1, "c4": ""}` + "\n" + `{"id": 2, "c4": "not-a-date"}` + "\n" +
			`{"id": 3, "c4": null}` + "\n" + `{"id": 4, "c4": "` + date + `"}` + "\n",
		"--csv":      "id,c4\n1,\n2,not-a-date\n3,\n4," + date + "\n",
		"--tsv":      "id\tc4\n1\t\n2\tnot-a-date\n3\t\n4\t" + date + "\n",
		"--xml":      "<id>3</id>\n  </record>\n  <record>\n    <id>4</id>\n    <c4>" + date + "</c4>\n",
		"--html":     "<td>3</td>\n      <td></td>\n    </tr>\n    <tr>\n      <td>4</td>\n      <td>" + date + "</td>\n",
		"--markdown": "| 1 |  |\n| 2 | not-a-date |\n| 3 |  |\n| 4 | " + date + " |\n",
		"--yaml":     "- id: 1\n  c4: \"\"\n- id: 2\n  c4: not-a-date\n- id: 3\n  c4: null\n- id: 4\n  c4: " + date + "\n",
		"--raw":      "12not-a-date34" + date,
	} {
		t.Run(tu.Name(f), func(t *testing.T) {
			th := testh.New(t)
			src := th.Add(&source.Source{
				Handle:   "@timecol",
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+fp),
			})
			tr := testrun.New(th.Context, t, nil).Add(*src)
			require.NoError(t, tr.Exec("sql", "--src", src.Handle, "SELECT id, c4 FROM t ORDER BY id", f))
			require.Contains(t, tr.Out.String(), want)
			require.Contains(t, tr.Out.String(), date)
		})
	}
}

// TestQueryTimeColumn_StatementLoc verifies that the rows of a prepared
// statement use the _loc param.
func TestQueryTimeColumn_StatementLoc(t *testing.T) {
	th := testh.New(t)
	src := th.Add(&source.Source{
		Handle: "@timecol",
		Location: location.Parse(drivertype.SQLite,
			"sqlite3://"+newTimeColDB(t, []string{"'2024-01-15 12:34:56'"})+"?_loc=America%2FNew_York"),
	})
	stmt, err := th.OpenDB(src).PrepareContext(th.Context, "SELECT c1 FROM t")
	require.NoError(t, err)
	defer func() { require.NoError(t, stmt.Close()) }()

	var got time.Time
	require.NoError(t, stmt.QueryRowContext(th.Context).Scan(&got))
	require.Equal(t, "2024-01-15T07:34:56-05:00", got.Format(time.RFC3339))
}

// TestQueryTimeColumn_Statement verifies that a prepared statement, a repeated
// query and a query with args also return text that isn't a date as it's stored.
func TestQueryTimeColumn_Statement(t *testing.T) {
	th := testh.New(t)
	src := th.Add(&source.Source{
		Handle:   "@timecol",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+newTimeColDB(t, []string{"'not-a-date'", "'2024-01-15'"})),
	})
	db := th.OpenDB(src)
	const query = "SELECT c1 FROM t WHERE id = ?"

	stmt, err := db.PrepareContext(th.Context, query)
	require.NoError(t, err)
	defer func() { require.NoError(t, stmt.Close()) }()

	for range 3 {
		for _, queryRow := range []func(id int) *sql.Row{
			func(id int) *sql.Row { return stmt.QueryRowContext(th.Context, id) },
			func(id int) *sql.Row { return db.QueryRowContext(th.Context, query, id) },
		} {
			var got any
			require.NoError(t, queryRow(1).Scan(&got))
			require.Equal(t, "not-a-date", got)
			require.NoError(t, queryRow(2).Scan(&got))
			require.Equal(t, time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC), got)
		}
	}
}

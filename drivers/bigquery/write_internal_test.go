package bigquery

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"

	"github.com/neilotoole/sq/libsq/driver"
)

// newWriteFake returns a server that has the table "t", and that runs any
// statement, which affects 2 rows.
func newWriteFake(t *testing.T) *fakeBQ {
	t.Helper()
	price := col("Price ___", "BIGNUMERIC")
	price.Description = "Price ($)"
	tbl := fakeTable("t", "TABLE")
	tbl.Schema = schemaOf(col("id", "INTEGER"), price, col("on", "DATE"), col("note", "STRING"),
		repeated(col("tags", "STRING")))
	f := newFakeBQ(t)
	f.handleTables(tbl)
	handleExec(t, f, 2)
	return f
}

// requireParams checks the parameters of f's only statement. Each of want is a
// type and a value, which is nil for NULL.
func requireParams(t *testing.T, f *fakeBQ, want ...[2]any) {
	t.Helper()
	reqs := f.requests(routeInsert)
	require.Len(t, reqs, 1)
	// A bq.Job would have an empty string for a NULL.
	var job map[string]any
	reqs[0].decode(t, &job)
	query := job["configuration"].(map[string]any)["query"].(map[string]any)
	var got [][2]any
	for _, p := range query["queryParameters"].([]any) {
		param := p.(map[string]any)
		got = append(got, [2]any{
			param["parameterType"].(map[string]any)["type"],
			param["parameterValue"].(map[string]any)["value"],
		})
	}
	require.Equal(t, want, got)
}

func TestPrepareInsertStmt(t *testing.T) {
	f := newWriteFake(t)
	db, _ := openFake(t, f, testConfig())
	// A name matches as in an insert, whatever the order.
	execer, err := newTestDriver(f).PrepareInsertStmt(t.Context(), db, "t", []string{"on", "Price ($)", "ID", "note"}, 2)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, execer.Close()) })
	require.Equal(t, []string{"on", "Price ___", "id", "note"}, execer.DestMeta().Names())

	row1 := []any{time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC), "1.50", int64(1), ""}
	row2 := []any{"", nil, int64(2), nil}
	require.NoError(t, execer.Munge(row1))
	require.NoError(t, execer.Munge(row2))
	n, err := execer.Exec(t.Context(), append(row1, row2...)...)
	require.NoError(t, err)
	require.Equal(t, int64(2), n)

	require.Equal(t, []string{"INSERT INTO `t` (`on`, `Price ___`, `id`, `note`) VALUES (?, ?, ?, ?), (?, ?, ?, ?)"},
		f.statements())
	requireParams(t, f,
		[2]any{"DATE", "2024-01-02"}, [2]any{"BIGNUMERIC", "1.50"}, [2]any{"INT64", "1"}, [2]any{"STRING", ""},
		[2]any{"DATE", nil}, [2]any{"BIGNUMERIC", nil}, [2]any{"INT64", "2"}, [2]any{"STRING", nil})
}

func TestPrepareUpdateStmt(t *testing.T) {
	testCases := []struct {
		name, where, want string
		whereArgs         []any
		wantWhere         [][2]any
	}{
		{
			name: "where", where: "id = ? AND note = ?", whereArgs: []any{int64(7), "x"},
			want:      "UPDATE `t` SET `Price ___` = ?, `note` = ? WHERE id = ? AND note = ?",
			wantWhere: [][2]any{{"INT64", "7"}, {"STRING", "x"}},
		},
		// BigQuery requires a WHERE.
		{name: "all_rows", want: "UPDATE `t` SET `Price ___` = ?, `note` = ? WHERE TRUE"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newWriteFake(t)
			db, _ := openFake(t, f, testConfig())
			execer, err := newTestDriver(f).PrepareUpdateStmt(t.Context(), db, "t", []string{"Price ($)", "note"}, tc.where)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, execer.Close()) })

			vals := []any{"", nil}
			require.NoError(t, execer.Munge(vals))
			n, err := execer.Exec(t.Context(), append(vals, tc.whereArgs...)...)
			require.NoError(t, err)
			require.Equal(t, int64(2), n)
			require.Equal(t, []string{tc.want}, f.statements())
			requireParams(t, f, append([][2]any{{"BIGNUMERIC", nil}, {"STRING", nil}}, tc.wantWhere...)...)
		})
	}
}

func TestPrepareStmt_Error(t *testing.T) {
	f := newWriteFake(t)
	d := newTestDriver(f)
	db, _ := openFake(t, f, testConfig())

	_, err := d.PrepareInsertStmt(t.Context(), db, "t", []string{"nope"}, 1)
	require.EqualError(t, err, "bigquery: no column matches {nope}")
	_, err = d.PrepareInsertStmt(t.Context(), db, "t", []string{"id"}, 0)
	require.Error(t, err)
	_, err = d.PrepareInsertStmt(t.Context(), db, "t", nil, 1)
	require.EqualError(t, err, "bigquery: no columns to write to table {t}")
	_, err = d.PrepareUpdateStmt(t.Context(), db, "t", nil, "TRUE")
	require.EqualError(t, err, "bigquery: no columns to write to table {t}")

	execer, err := d.PrepareInsertStmt(t.Context(), db, "t", []string{"id", "tags"}, 1)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, execer.Close()) })
	_, err = execer.Exec(t.Context(), int64(1))
	require.EqualError(t, err, "bigquery: got 1 values for 2 placeholders")
	_, err = execer.Exec(t.Context(), int64(1), "[]")
	require.ErrorContains(t, err, "{tags}")
	require.Empty(t, f.requests(routeInsert))

	execer, err = d.PrepareInsertStmt(t.Context(), db, "t", []string{"id"}, 1)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, execer.Close()) })
	f.handle(routeGet, func(r *fakeReq) fakeResp {
		return respOK(queryJob(r.ID, "DONE", 0, &bq.ErrorProto{Reason: "invalidQuery", Message: "it broke"}))
	})
	_, err = execer.Exec(t.Context(), int64(1))
	require.EqualError(t, err, "bigquery: it broke")
	require.Equal(t, driver.ExecErrRejected, classifyExecErr(err, true))
}

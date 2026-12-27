package mysql_test

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/mysql"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/testh"
)

// TestTinyint1As checks driver.mysql.tinyint1-as through the CLI, on MySQL
// and MariaDB (#1365, D17): the kind sq inspect reports for a signed
// TINYINT(1) column, from both inspect paths (sq inspect @src.tbl and
// sq inspect @src), and the values a query reads back, for each way the
// setting can be made. A per-source option wins over the global option,
// which wins over the location's tinyInt1IsBool parameter, which wins over
// the default, bool.
//
// The column holds 0, 1, 2, -1 and NULL. As bool, they read as false, true,
// true, true and NULL; as int, as the stored integers. TINYINT(1) UNSIGNED and
// plain TINYINT columns read as int whatever the setting.
func TestTinyint1As(t *testing.T) {
	t.Parallel()

	const optKey = "driver.mysql.tinyint1-as"
	wantBool := []any{false, true, true, true, nil}
	wantInt := []any{float64(0), float64(1), float64(2), float64(-1), nil}
	wantUnsigned := []any{float64(0), float64(1), float64(2), float64(255), nil}

	testCases := []struct {
		name string

		// global and perSource are the option's global and per-source
		// values; empty means not set.
		global, perSource string

		// locParam is the location's tinyInt1IsBool parameter; empty means
		// not set.
		locParam string

		wantBool bool
	}{
		{name: "default", wantBool: true},
		{name: "global_int", global: mysql.Tinyint1AsInt},
		{name: "global_bool", global: mysql.Tinyint1AsBool, wantBool: true},
		{name: "src_int", perSource: mysql.Tinyint1AsInt},
		{name: "src_bool", perSource: mysql.Tinyint1AsBool, wantBool: true},
		{name: "src_int_over_global_bool", global: mysql.Tinyint1AsBool, perSource: mysql.Tinyint1AsInt},
		{
			name: "src_bool_over_global_int", global: mysql.Tinyint1AsInt, perSource: mysql.Tinyint1AsBool,
			wantBool: true,
		},
		{name: "loc_false", locParam: "false"},
		{name: "loc_true", locParam: "true", wantBool: true},
		{name: "global_bool_over_loc_false", global: mysql.Tinyint1AsBool, locParam: "false", wantBool: true},
		{name: "global_int_over_loc_true", global: mysql.Tinyint1AsInt, locParam: "true"},
		{name: "src_bool_over_loc_false", perSource: mysql.Tinyint1AsBool, locParam: "false", wantBool: true},
		{name: "src_int_over_loc_true", perSource: mysql.Tinyint1AsInt, locParam: "true"},
		{
			name: "src_bool_over_global_int_and_loc_false", global: mysql.Tinyint1AsInt,
			perSource: mysql.Tinyint1AsBool, locParam: "false", wantBool: true,
		},
	}

	for _, handle := range handles() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			tbl := stringz.UniqTableName("tinyint1_as")
			th.ExecSQL(src, "CREATE TABLE "+tbl+
				" (id INT NOT NULL PRIMARY KEY, flag BOOLEAN, t1u TINYINT(1) UNSIGNED, t TINYINT)")
			t.Cleanup(func() { th.DropTable(src, tablefq.From(tbl)) })
			th.ExecSQL(src, "INSERT INTO "+tbl+" VALUES (1, 0, 0, 0), (2, 1, 1, 1), (3, 2, 2, 2), "+
				"(4, -1, 255, -1), (5, NULL, NULL, NULL)")

			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					s := *src
					s.Handle = "@tinyint1"
					s.Options = src.Options.Clone()
					if tc.perSource != "" {
						s.Options = options.Merge(s.Options, options.Options{optKey: tc.perSource})
					}
					if tc.locParam != "" {
						u, err := url.Parse(s.Location.Reveal())
						require.NoError(t, err)
						q := u.Query()
						q.Set("tinyInt1IsBool", tc.locParam)
						u.RawQuery = q.Encode()
						s.Location = s.Location.WithText(u.String())
					}

					tr := testrun.New(th.Context, t, nil).Hush().Add(s)
					if tc.global != "" {
						require.NoError(t, tr.Exec("config", "set", optKey, tc.global))
					}

					wantKind, wantVals := "int", wantInt
					if tc.wantBool {
						wantKind, wantVals = "bool", wantBool
					}
					wantKinds := map[string]any{"id": "int", "flag": wantKind, "t1u": "int", "t": "int"}

					// TableMetadata.
					tr = testrun.New(th.Context, t, tr).Hush()
					require.NoError(t, tr.Exec("inspect", "--json", s.Handle+"."+tbl))
					require.Equal(t, wantKinds, columnKinds(t, tr.BindMap()), "inspect @src.tbl")

					// SourceMetadata.
					tr = testrun.New(th.Context, t, tr).Hush()
					require.NoError(t, tr.Exec("inspect", "--json", s.Handle))
					var tblMeta map[string]any
					for _, v := range tr.BindMap()["tables"].([]any) {
						if m := v.(map[string]any); m["name"] == tbl {
							tblMeta = m
						}
					}
					require.NotNil(t, tblMeta, "table %s in inspect @src", tbl)
					require.Equal(t, wantKinds, columnKinds(t, tblMeta), "inspect @src")

					// Query.
					tr = testrun.New(th.Context, t, tr).Hush()
					require.NoError(t, tr.Exec("sql", "--json", "--src", s.Handle,
						"SELECT flag, t1u, t FROM "+tbl+" ORDER BY id"))
					rows := tr.BindSliceMap()
					require.Len(t, rows, len(wantVals))
					for i, row := range rows {
						require.Equal(t, wantVals[i], row["flag"], "row %d: flag", i+1)
						require.Equal(t, wantUnsigned[i], row["t1u"], "row %d: t1u", i+1)
						require.Equal(t, wantInt[i], row["t"], "row %d: t", i+1)
					}
				})
			}
		})
	}
}

// columnKinds returns the kind of each column in tblMeta, a table from
// sq inspect --json output, by column name.
func columnKinds(t *testing.T, tblMeta map[string]any) map[string]any {
	t.Helper()
	kinds := map[string]any{}
	for _, v := range tblMeta["columns"].([]any) {
		col := v.(map[string]any)
		kinds[col["name"].(string)] = col["kind"]
	}
	return kinds
}

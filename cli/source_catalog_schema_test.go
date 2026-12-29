package cli_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// See https://github.com/neilotoole/sq/issues/2356.
func TestFlagActiveSchema_CatalogOnlyResetsSavedSchema(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := tu.TempDir(t)
	src := source.Source{
		Handle:   "@shop",
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+filepath.Join(dir, "shop.duckdb")),
	}
	tr := testrun.New(ctx, t, nil).Hush().Add(src)
	require.NoError(t, tr.Exec("sql", "--src", "@shop",
		"CREATE SCHEMA sales; "+
			"CREATE TABLE main.orders AS SELECT 'default' AS label; "+
			"CREATE TABLE sales.orders AS SELECT 'sales' AS label"))

	for _, saved := range []string{"", "sales", "missing"} {
		t.Run("saved_"+saved, func(t *testing.T) {
			t.Parallel()

			s := src
			s.Schema = saved
			tr := testrun.New(ctx, t, nil).Hush().Add(s)

			for _, flagArg := range []string{"--src.schema=shop.", "--src.schema=\"shop\"."} {
				require.NoError(t, tr.Reset().Exec("--src", "@shop", flagArg, "-H", "schema()"))
				require.Equal(t, "main", strings.TrimSpace(tr.OutString()))

				require.NoError(t, tr.Reset().Exec("--src", "@shop", flagArg, "--json", ".orders | .label"))
				require.Equal(t, "default", tr.JQ(".[0].label"))

				require.NoError(t, tr.Reset().Exec("inspect", "@shop", "--schemata", flagArg))
			}

			require.NoError(t, tr.Reset().Exec("--src", "@shop", "--src.schema=shop.sales", "--json", ".orders | .label"))
			require.Equal(t, "sales", tr.JQ(".[0].label"))

			// The override applies only to the command that specifies it.
			if saved != "missing" {
				want := saved
				if want == "" {
					want = "main"
				}
				require.NoError(t, tr.Reset().Exec("--src", "@shop", "-H", "schema()"))
				require.Equal(t, want, strings.TrimSpace(tr.OutString()))
			}
		})
	}
}

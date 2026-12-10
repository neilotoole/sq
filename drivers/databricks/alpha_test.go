package databricks_test

import (
	"net/url"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/tu"
)

// The alpha tests run sq commands end to end against the Databricks Sakila
// catalog. They need envar SQ_TEST_SRC__SAKILA_DBX.

const alphaHandle = "@sakila_dbx"

// newAlphaRun returns a testrun.TestRun with source @sakila_dbx, which points
// at the Databricks Sakila catalog and schema returned by dbxfixture.Ensure.
// The second return value is the catalog.
//
//nolint:unparam // The inspect tests use the catalog.
func newAlphaRun(t *testing.T) (*testrun.TestRun, string) {
	t.Helper()
	tu.SkipShort(t, true)
	_, skip, err := dbxfixture.LoadConfig()
	require.NoError(t, err)
	if skip != "" {
		t.Skip(skip)
	}

	ctx := testContext(t)
	catalog, schema, err := dbxfixture.Ensure(ctx)
	require.NoError(t, dbxfixture.Redact(err))

	u, err := url.Parse(os.Getenv(dbxfixture.EnvVar))
	require.NoError(t, dbxfixture.Redact(err))
	q := u.Query()
	q.Set("catalog", catalog)
	q.Set("schema", schema)
	u.RawQuery = q.Encode()

	src := source.Source{Handle: alphaHandle, Type: drivertype.Databricks, Location: u.String()}
	return testrun.New(ctx, t, nil).Add(src), catalog
}

func TestAlpha_Ping(t *testing.T) {
	tr, _ := newAlphaRun(t)
	require.NoError(t, tr.Exec("ping", alphaHandle))
}

// TestAlpha_FailingQueryNoStderrJSON checks that databricks-sql-go's zerolog
// logger doesn't print JSON to stderr when a statement fails.
func TestAlpha_FailingQueryNoStderrJSON(t *testing.T) {
	tr, _ := newAlphaRun(t)
	err := tr.Exec("sql", "--src", alphaHandle, "SELECT * FROM no_such_table")
	require.Error(t, err)
	require.NotContains(t, tr.ErrOut.String(), `"level":`)
}

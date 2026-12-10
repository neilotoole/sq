package databricks_test

import (
	"encoding/json"
	"net/url"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// The alpha tests run sq commands end to end against the Databricks Sakila
// catalog. They need envar SQ_TEST_SRC__SAKILA_DBX.

const alphaHandle = "@sakila_dbx"

// newAlphaRun returns a testrun.TestRun with source @sakila_dbx, which points
// at the Databricks Sakila catalog and schema returned by dbxfixture.Ensure.
func newAlphaRun(t *testing.T) *testrun.TestRun {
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
	return testrun.New(ctx, t, nil).Add(src)
}

func TestAlpha_Ping(t *testing.T) {
	tr := newAlphaRun(t)
	require.NoError(t, tr.Exec("ping", alphaHandle))
}

// execJSON runs the sq command args with --json, and decodes the output
// rows, with numbers as json.Number.
func execJSON(t *testing.T, tr *testrun.TestRun, args ...string) []map[string]any {
	t.Helper()
	require.NoError(t, tr.Exec(append(args, "--json")...))
	dec := json.NewDecoder(tr.Out)
	dec.UseNumber()
	var rows []map[string]any
	require.NoError(t, dec.Decode(&rows))
	return rows
}

func TestAlpha_QueryActor(t *testing.T) {
	tr := newAlphaRun(t)
	rows := execJSON(t, tr, alphaHandle+".actor")
	require.Len(t, rows, sakila.TblActorCount)
	require.Equal(t, json.Number("1"), rows[0]["actor_id"])
	require.Equal(t, "PENELOPE", rows[0]["first_name"])
	require.Equal(t, "GUINESS", rows[0]["last_name"])
	require.NotEmpty(t, rows[0]["last_update"])
}

// TestAlpha_QueryNulls checks that NULL values scan: address.address2 has
// NULLs.
func TestAlpha_QueryNulls(t *testing.T) {
	tr := newAlphaRun(t)
	rows := execJSON(t, tr, alphaHandle+".address")
	require.Len(t, rows, sakila.TblAddressCount)
	var gotNull bool
	for _, row := range rows {
		v, ok := row["address2"]
		require.True(t, ok)
		if v == nil {
			gotNull = true
			break
		}
	}
	require.True(t, gotNull, "expected a NULL address2")
}

// TestAlpha_QueryDecimal checks that DECIMAL values, which the driver returns
// as strings, come through as decimals.
func TestAlpha_QueryDecimal(t *testing.T) {
	tr := newAlphaRun(t)
	rows := execJSON(t, tr, "--format.decimal=number", alphaHandle+".film | where(.film_id == 1) | .rental_rate")
	require.Len(t, rows, 1)
	require.Equal(t, json.Number("0.99"), rows[0]["rental_rate"],
		"a decimal renders as a JSON number with --format.decimal=number")
}

package databricks_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestDriverSmoke opens @sakila_dbx through the driver, via the test
// harness, and queries it.
func TestDriverSmoke(t *testing.T) {
	th := testh.New(t)
	grip := th.Open(th.Source(sakila.DBX))
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	var count int64
	err = db.QueryRowContext(th.Context, "SELECT count(*) FROM actor").Scan(&count)
	require.NoError(t, dbxfixture.Redact(err))
	require.Equal(t, int64(sakila.TblActorCount), count)
}

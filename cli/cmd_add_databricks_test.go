package cli_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
)

func TestCmdAdd_DatabricksRejectsQueryToken(t *testing.T) {
	const loc = "databricks://h.cloud.databricks.com:443/sql/1.0/warehouses/abc?accessToken=SENTINEL"

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil)
	err := tr.Exec("add", loc, "--handle", "@x")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "SENTINEL")
	require.NotContains(t, tr.Out.String(), "SENTINEL")
	require.NotContains(t, tr.ErrOut.String(), "SENTINEL")

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("ls"))
	require.NotContains(t, tr.Out.String(), "@x")
}

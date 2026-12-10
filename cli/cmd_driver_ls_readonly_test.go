package cli_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// TestCmdDriverLs_ReadOnly verifies that "sq driver ls" reports the
// read-only flag: in the JSON output, and as a READ-ONLY column in text.
func TestCmdDriverLs_ReadOnly(t *testing.T) {
	ctx := context.Background()

	tr := testrun.New(ctx, t, nil)
	require.NoError(t, cli.ExecuteWith(ctx, tr.Run, []string{"driver", "ls", "--json"}))

	var mds []driver.Metadata
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &mds))
	var found bool
	for _, md := range mds {
		if md.Type == drivertype.Databricks {
			found = true
			require.True(t, md.ReadOnly)
		} else {
			require.False(t, md.ReadOnly, "driver %s", md.Type)
		}
	}
	require.True(t, found)
	require.Contains(t, tr.Out.String(), `"read_only": true`)

	tr = testrun.New(ctx, t, nil)
	require.NoError(t, cli.ExecuteWith(ctx, tr.Run, []string{"driver", "ls"}))
	header, _, _ := strings.Cut(tr.Out.String(), "\n")
	require.Contains(t, header, "READ-ONLY")
}

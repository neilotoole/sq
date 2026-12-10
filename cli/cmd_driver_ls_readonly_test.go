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
	"github.com/neilotoole/sq/testh"
)

// TestCmdDriverLs_ReadOnly verifies that "sq driver ls" reports the
// read-only flag: in the JSON output, and as a READ-ONLY column in text. No
// built-in driver is read-only, Databricks included, so the test also
// registers the test-only read-only driver.
func TestCmdDriverLs_ReadOnly(t *testing.T) {
	ctx := context.Background()

	tr := useReadOnlyDriver(t, testrun.New(ctx, t, nil))
	require.NoError(t, cli.ExecuteWith(ctx, tr.Run, []string{"driver", "ls", "--json"}))

	var mds []driver.Metadata
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &mds))
	var foundDBX, foundRO bool
	for _, md := range mds {
		if md.Type == testh.ReadOnlyType {
			foundRO = true
			require.True(t, md.ReadOnly)
			continue
		}
		if md.Type == drivertype.Databricks {
			foundDBX = true
		}
		require.False(t, md.ReadOnly, "driver %s", md.Type)
	}
	require.True(t, foundDBX)
	require.True(t, foundRO)
	require.Contains(t, tr.Out.String(), `"read_only": true`)
	require.Contains(t, tr.Out.String(), `"read_only": false`)

	tr = testrun.New(ctx, t, nil)
	require.NoError(t, cli.ExecuteWith(ctx, tr.Run, []string{"driver", "ls"}))
	header, _, _ := strings.Cut(tr.Out.String(), "\n")
	require.Contains(t, header, "READ-ONLY")
}

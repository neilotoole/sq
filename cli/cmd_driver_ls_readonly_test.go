package cli_test

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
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

	tr = useReadOnlyDriver(t, testrun.New(ctx, t, nil))
	require.NoError(t, cli.ExecuteWith(ctx, tr.Run, []string{"driver", "ls"}))
	lines := strings.Split(strings.TrimSpace(tr.Out.String()), "\n")
	require.NotEmpty(t, lines)

	// The text table separates columns with two or more spaces, and no cell
	// contains two spaces in a row.
	colSep := regexp.MustCompile(`\s{2,}`)
	header := colSep.Split(lines[0], -1)
	roCol := slices.Index(header, "READ-ONLY")
	require.NotEqual(t, -1, roCol, "header: %v", header)
	readOnly := map[string]string{}
	for _, line := range lines[1:] {
		cells := colSep.Split(line, -1)
		require.Len(t, cells, len(header), "row: %q", line)
		readOnly[cells[0]] = cells[roCol]
	}
	require.Equal(t, "true", readOnly[string(testh.ReadOnlyType)])
	require.Equal(t, "false", readOnly[string(drivertype.Databricks)])
}

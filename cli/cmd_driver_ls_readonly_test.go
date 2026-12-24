package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/htmlw"
	"github.com/neilotoole/sq/cli/output/markdownw"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
)

// TestCmdDriverLs_ReadOnly verifies that "sq driver ls" doesn't show the
// read-only flag in any format: the flag stays internal. The document
// drivers are read-only, and the test also registers the test-only
// read-only driver, so a leaked flag would show as true somewhere.
func TestCmdDriverLs_ReadOnly(t *testing.T) {
	ctx := context.Background()

	tr := useReadOnlyDriver(t, testrun.New(ctx, t, nil))
	require.NoError(t, cli.ExecuteWith(ctx, tr.Run, []string{"driver", "ls", "--json"}))

	var mds []map[string]any
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &mds))
	var foundDBX, foundRO bool
	for _, md := range mds {
		require.NotContains(t, md, "read_only")
		switch md["type"] {
		case string(testh.ReadOnlyType):
			foundRO = true
		case string(drivertype.Databricks):
			foundDBX = true
		}
	}
	require.True(t, foundDBX)
	require.True(t, foundRO)

	for _, args := range [][]string{
		{"driver", "ls"},
		{"driver", "ls", "--yaml"},
	} {
		tr = useReadOnlyDriver(t, testrun.New(ctx, t, nil))
		require.NoError(t, cli.ExecuteWith(ctx, tr.Run, args), "args: %v", args)
		out := tr.Out.String()
		require.Contains(t, out, string(testh.ReadOnlyType), "args: %v", args)
		lower := strings.ToLower(out)
		require.NotContains(t, lower, "read_only", "args: %v", args)
		require.NotContains(t, lower, "read-only |", "args: %v", args)
		require.NotContains(t, out, "READ-ONLY", "args: %v", args)
	}

	// "sq driver ls" offers no Markdown or HTML output, but those writers
	// implement DriverMetadata too.
	mds2 := []driver.Metadata{{Type: testh.ReadOnlyType, Description: "ro", ReadOnly: true}}
	for name, newW := range map[string]func(*bytes.Buffer) output.MetadataWriter{
		"markdown": func(buf *bytes.Buffer) output.MetadataWriter {
			return markdownw.NewMetadataWriter(buf, output.NewPrinting())
		},
		"html": func(buf *bytes.Buffer) output.MetadataWriter {
			return htmlw.NewMetadataWriter(buf, output.NewPrinting(), false)
		},
	} {
		buf := &bytes.Buffer{}
		require.NoError(t, newW(buf).DriverMetadata(mds2), name)
		require.Contains(t, buf.String(), "User-defined", name)
		require.NotContains(t, strings.ToLower(buf.String()), "read-only", name)
	}
}

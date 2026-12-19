package cli_test

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/tu"
)

func TestJSONSchema(t *testing.T) {
	tu.SkipShort(t, true)
	bin := filepath.Join(tu.TempDir(t), "jsonschemer")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".")
	cmd.Dir = filepath.Join(proj.Dir(), "tools", "jsonschemer")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)

	t.Run("driver-ls", func(t *testing.T) {
		for _, opts := range [][]string{nil, {"--verbose"}, {"--compact"}} {
			tr := testrun.New(context.Background(), t, nil).Hush()
			require.NoError(t, tr.Exec(append([]string{"driver", "ls", "--json", "-M"}, opts...)...))
			require.NotContains(t, tr.Out.String(), `"read_only"`)
			validateOutput(t, bin, "driver/ls", tr.Out.Bytes())
		}
	})
}

func validateOutput(t *testing.T, bin, name string, data []byte) {
	t.Helper()
	path := filepath.Join(proj.Dir(), "jsonschema", "cmd", name+".schema.json")
	cmd := exec.CommandContext(t.Context(), bin, "validate", path)
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s: %s", name, out)
}

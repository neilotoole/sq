package cli

import (
	"bytes"
	"testing"

	"github.com/fatih/color"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
)

func TestGetOutputConfig_MonochromeTableSpaces(t *testing.T) {
	var buf bytes.Buffer
	o := options.Options{OptMonochrome.Key(): true}
	cfg := getOutputConfig(nil, nil, nil, format.Text, o, &buf, &bytes.Buffer{})
	cfg.outPr.ShowHeader = false
	w := tablew.NewRecordWriter(cfg.out, cfg.outPr)
	meta := record.Meta{record.NewFieldMeta(&record.ColumnTypeData{Name: "a", Kind: kind.Text}, "")}
	ctx := t.Context()
	require.NoError(t, w.Open(ctx, meta))
	require.NoError(t, w.WriteRecords(ctx, []record.Record{{"\x1b[41mA  \nB\x1b[49m"}}))
	require.NoError(t, w.Close(ctx))
	require.Equal(t, "A\nB\n", buf.String())
}

// TestGetOutputConfig_ForcedColorNonFileStdout verifies that getOutputConfig
// does not panic when FORCE_COLOR forces color on but stdout or stderr is not an
// *os.File (e.g. a bytes.Buffer in tests, or a pipe). Before the fix, the
// stdout path type-asserted to *os.File for colorable.NewColorable.
func TestGetOutputConfig_ForcedColorNonFileStdout(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("TERM", "")

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}

	outCfg := getOutputConfig(nil, nil, nil, format.JSON, options.Options{}, stdout, stderr)
	require.NotNil(t, outCfg)
	// out records write errors, around the unchanged stdout.
	rec, ok := outCfg.out.(*errRecorder)
	require.True(t, ok)
	require.Same(t, stdout, rec.w)
	require.Same(t, stderr, outCfg.errOut)
	require.False(t, outCfg.outPr.IsMonochrome())
	require.False(t, outCfg.errOutPr.IsMonochrome())
}

// TestGetOutputConfig_NoGlobalColorWrite verifies that getOutputConfig leaves
// fatih/color's package-level color.NoColor untouched. getOutputConfig runs for
// every command, and tests run commands in parallel, so a write to the global
// is a data race (#1510). Color is instead set per *color.Color, via
// Printing.EnableColor and progress.Colors.EnableColor.
//
// This test writes color.NoColor, so it must not run in parallel.
func TestGetOutputConfig_NoGlobalColorWrite(t *testing.T) {
	prev := color.NoColor
	t.Cleanup(func() { color.NoColor = prev })

	for _, monochrome := range []bool{true, false} {
		for _, global := range []bool{true, false} {
			color.NoColor = global
			o := options.Options{OptMonochrome.Key(): monochrome}
			outCfg := getOutputConfig(nil, nil, nil, format.Text, o, &bytes.Buffer{}, &bytes.Buffer{})
			require.NotNil(t, outCfg)
			require.Equal(t, global, color.NoColor,
				"monochrome=%v: getOutputConfig changed color.NoColor", monochrome)
		}
	}
}

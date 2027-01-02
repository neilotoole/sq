package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/cleanup"
	"github.com/neilotoole/sq/libsq/core/debugz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/testh/tu"
)

func TestProgressEnabled(t *testing.T) {
	o := options.Options{}
	require.True(t, progressEnabled(o))
	o[OptProgressMaxBars.Key()] = 0
	require.False(t, progressEnabled(o))
	o[OptProgressMaxBars.Key()] = 1
	o[OptProgress.Key()] = false
	require.False(t, progressEnabled(o))
	o[debugz.OptProgressDebugForce.Key()] = true
	require.True(t, progressEnabled(o))
	o[OptProgressMaxBars.Key()] = 0
	require.False(t, progressEnabled(o), "a zero bar limit still applies to forced progress")
}

func TestGetOutputConfig_MonochromeTableSpaces(t *testing.T) {
	var buf bytes.Buffer
	o := options.Options{OptMonochrome.Key(): true}
	cfg := getOutputConfig(nil, nil, nil, format.Text, o, nil, &buf, &bytes.Buffer{}, nil)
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

	outCfg := getOutputConfig(nil, nil, nil, format.JSON, options.Options{}, nil, stdout, stderr, nil)
	require.NotNil(t, outCfg)
	// out records write errors, around the unchanged stdout.
	rec, ok := outCfg.out.(*errRecorder)
	require.True(t, ok)
	require.Same(t, stdout, rec.w)
	require.Same(t, stderr, outCfg.errOut)
	require.False(t, outCfg.outPr.IsMonochrome())
	require.False(t, outCfg.errOutPr.IsMonochrome())
}

// TestPrintError_Scrubbed checks that the run's scrubber reaches the error output,
// both through ru.Writers and when PrintError builds its own writer.
func TestPrintError_Scrubbed(t *testing.T) {
	const password = "hunter2pass"

	for name, withWriters := range map[string]bool{"writers": true, "no_writers": false} {
		t.Run(name, func(t *testing.T) {
			stderr := &bytes.Buffer{}
			ru := &run.Run{
				Cmd:            &cobra.Command{},
				Stdout:         &bytes.Buffer{},
				Stderr:         stderr,
				Cleanup:        cleanup.New(),
				SecretRegistry: secret.NewRegistry(),
			}
			ru.SecretRegistry.Scrubber().Add(password)
			if withWriters {
				ru.Writers, _ = newWriters(ru, options.Options{})
			}

			PrintError(t.Context(), ru, errz.New("open "+password))
			require.Contains(t, stderr.String(), "open xxxxx")
			require.NotContains(t, stderr.String(), password)
		})
	}
}

// TestPrintError_FallbackScrubbed checks that the error is scrubbed when the run
// has no Stdout or Stderr, so that PrintError writes to os.Stderr.
func TestPrintError_FallbackScrubbed(t *testing.T) {
	const password = "hunter2pass"
	stderr, err := os.Create(filepath.Join(tu.TempDir(t), "stderr"))
	require.NoError(t, err)
	origStderr := os.Stderr
	os.Stderr = stderr
	t.Cleanup(func() {
		os.Stderr = origStderr
		require.NoError(t, stderr.Close())
	})

	ru := &run.Run{SecretRegistry: secret.NewRegistry()}
	ru.SecretRegistry.Scrubber().Add(password)
	PrintError(t.Context(), ru, errz.New("open "+password))

	got, err := os.ReadFile(stderr.Name())
	require.NoError(t, err)
	require.Contains(t, string(got), "open xxxxx")
	require.NotContains(t, string(got), password)
}

// TestInitShutdownNotify verifies that the message of a wait is printed, except if a
// program may parse stderr as JSON.
func TestInitShutdownNotify(t *testing.T) {
	for _, tc := range []struct {
		errFormat format.Format
		want      string
	}{
		{format.Text, "Waiting for x\n"},
		{format.JSON, ""},
	} {
		t.Run(string(tc.errFormat), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var stderr bytes.Buffer
				ru := &run.Run{ErrOut: &stderr, Shutdown: shutdown.New()}
				initShutdownNotify(t.Context(), ru, options.Options{OptErrorFormat.Key(): tc.errFormat})

				release := ru.Shutdown.Hold("Waiting for x")
				force := make(chan os.Signal, 1)
				waited := make(chan error, 1)
				go func() { waited <- ru.Shutdown.Wait(force) }()
				time.Sleep(time.Second)
				release() // It waits for the message.
				force <- os.Interrupt
				require.Error(t, <-waited)
				require.Equal(t, tc.want, stderr.String())
			})
		})
	}
}

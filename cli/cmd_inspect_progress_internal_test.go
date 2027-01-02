package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/cleanup"
	"github.com/neilotoole/sq/libsq/core/debugz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// syncBuffer is a buffer that's safe for concurrent use.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type emptyGrip struct{ driver.Grip }

func (emptyGrip) SourceMetadata(context.Context, bool, driver.RowCounts) (*metadata.Source, error) {
	return &metadata.Source{}, nil
}

type funcMetadataWriter struct {
	output.MetadataWriter
	fn func()
}

func (w funcMetadataWriter) SourceMetadata(*metadata.Source, bool) error {
	w.fn()
	return nil
}

// TestWriteSourceMetadata_progress verifies that there's a progress bar while
// the writer draws an image.
func TestWriteSourceMetadata_progress(t *testing.T) {
	for _, fm := range []format.Format{format.PNGERD, format.SVGERD} {
		t.Run(string(fm), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				screen := &syncBuffer{}
				prog := progress.New(context.Background(), screen, progress.DefaultMaxBars, time.Millisecond, nil)
				defer prog.Stop()
				ctx := progress.NewContext(context.Background(), prog)

				w := funcMetadataWriter{fn: func() {
					require.Eventually(t, func() bool { return strings.Contains(screen.String(), "Draw diagram") },
						10*time.Second, 10*time.Millisecond)
				}}
				ru := &run.Run{Writers: &output.Writers{Metadata: w}}
				require.NoError(t, writeSourceMetadata(ctx, ru, &source.Source{Handle: "@test"}, emptyGrip{}, fm, false))
			})
		})
	}
}

// TestNewDrawBar verifies that only the image formats have a progress bar.
func TestNewDrawBar(t *testing.T) {
	prog := progress.New(context.Background(), io.Discard, progress.DefaultMaxBars, time.Hour, nil)
	defer prog.Stop()
	ctx := progress.NewContext(context.Background(), prog)
	var noProg *progress.Progress
	nopBar := noProg.NewWaiter("")

	for _, fm := range []format.Format{format.PNGERD, format.SVGERD} {
		bar := newDrawBar(ctx, fm)
		require.NotEqual(t, nopBar, bar, fm)
		bar.Stop()
	}
	for _, fm := range []format.Format{format.HTML, format.JSON, format.MermaidERD, format.Text} {
		require.Equal(t, nopBar, newDrawBar(ctx, fm), fm)
	}
}

// funcWriter calls itself for each write.
type funcWriter func()

func (w funcWriter) Write(p []byte) (int, error) {
	w()
	return len(p), nil
}

// TestDiagramWarning_progress verifies that the progress bar makes way for a
// warning. If the reader of the image is slow, the bar can be back on the screen
// by the time that the warning is written, and its next frame would erase it.
func TestDiagramWarning_progress(t *testing.T) {
	const msg = "Draw diagram"
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1") // Otherwise, the bar's escape sequences are left out.
	for _, fm := range []format.Format{format.PNGERD, format.SVGERD} {
		t.Run(string(fm), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				screen := &syncBuffer{}
				waitForBar := func() {
					n := strings.Count(screen.String(), msg)
					require.Eventually(t, func() bool { return strings.Count(screen.String(), msg) > n },
						10*time.Second, 10*time.Millisecond)
				}
				ru := &run.Run{
					Cmd: &cobra.Command{}, Stdout: funcWriter(waitForBar), Stderr: screen, Cleanup: cleanup.New(),
					SecretRegistry: secret.NewRegistry(),
				}
				ru.Cmd.SetContext(context.Background())
				ru.Writers, _ = newWriters(ru, options.Options{
					OptFormat.Key(): fm, debugz.OptProgressDebugForce.Key(): true, OptProgressDelay.Key(): time.Second,
				})

				bar := newDrawBar(ru.Cmd.Context(), fm)
				require.NoError(t, ru.Writers.Metadata.TableMetadata(&metadata.Table{
					Name:    "a\u0378", // There's no such character, so no font has it.
					Columns: []*metadata.Column{{Name: "id", ColumnType: "INTEGER"}},
				}))
				bar.Stop()
				require.NoError(t, ru.Cleanup.Run()) // Waits for the last frame.

				_, after, ok := strings.Cut(screen.String(), "sq: warning: the diagram is missing some characters")
				require.True(t, ok, screen.String())
				require.Contains(t, screen.String(), "\x1b[")
				require.NotContains(t, after, "\x1b[", "the bar erased the warning")
			})
		})
	}
}

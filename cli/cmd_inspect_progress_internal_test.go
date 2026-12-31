package cli

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/progress"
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
// the writer draws an image, and not for other formats.
func TestWriteSourceMetadata_progress(t *testing.T) {
	const msg = "Draw diagram"

	for _, fm := range []format.Format{format.PNGERD, format.SVGERD, format.HTML} {
		t.Run(string(fm), func(t *testing.T) {
			screen := &syncBuffer{}
			prog := progress.New(context.Background(), screen, progress.DefaultMaxBars, time.Millisecond, nil)
			defer prog.Stop()
			ctx := progress.NewContext(context.Background(), prog)

			hasMsg := func() bool { return strings.Contains(screen.String(), msg) }
			w := funcMetadataWriter{fn: func() {
				if fm != format.HTML {
					require.Eventually(t, hasMsg, 10*time.Second, 10*time.Millisecond)
					return
				}
				require.Never(t, hasMsg, 5*progress.RedrawInterval, 10*time.Millisecond)
			}}
			ru := &run.Run{Writers: &output.Writers{Metadata: w}}
			require.NoError(t, writeSourceMetadata(ctx, ru, &source.Source{Handle: "@test"}, emptyGrip{}, fm, false))
		})
	}
}

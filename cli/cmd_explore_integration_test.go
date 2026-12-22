package cli_test

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/explore"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// Exercise the real event loop and the read-only preview on both embedded
// drivers. Advance on rendered output so the test also checks message routing.
func TestExplore_Rows(t *testing.T) {
	for _, handle := range []string{sakila.SL3, sakila.Duck} {
		t.Run(handle, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(handle)
			tr := testrun.New(th.Context, t, nil).Add(*src)
			ctx, cancel := context.WithTimeout(tr.Context, 15*time.Second)
			defer cancel()
			cfg := explore.Config{
				Sources: tr.Run.Config.Collection.Sources(), FocusedSrc: src,
				FocusedTable: "actor", PreviewRows: 2,
			}
			in, keys := io.Pipe()
			defer in.Close()
			defer keys.Close()
			screen := &exploreScreen{frames: make(chan struct{}, 2)}
			go func() {
				defer keys.Close()
				for _, k := range []string{"r", "q"} {
					select {
					case <-ctx.Done():
						return
					case <-screen.frames:
					}
					if _, err := io.WriteString(keys, k); err != nil {
						return
					}
				}
			}()
			got, err := explore.Run(ctx, tr.Run, cfg, in, screen)
			require.NoErrorf(t, err, "%s", screen.buf.String())
			require.Equal(t, src.Handle+".actor", got)
			require.Equal(t, 2, screen.step)
		})
	}
}

type exploreScreen struct {
	frames chan struct{}
	buf    bytes.Buffer
	step   int
}

func (s *exploreScreen) Write(p []byte) (int, error) {
	n, err := s.buf.Write(p)
	want := []string{"actor_id", "PENELOPE"}
	if s.step < len(want) && bytes.Contains(s.buf.Bytes(), []byte(want[s.step])) {
		s.frames <- struct{}{}
		s.step++
	}
	return n, err
}

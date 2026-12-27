package cli_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/explore"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// Exercise the real event loop and the read-only preview on both embedded
// drivers. Advance on rendered output so the test also checks message routing.
func TestExplore_Rows(t *testing.T) {
	for _, handle := range []string{sakila.SL3, sakila.Duck} {
		t.Run(handle, func(t *testing.T) {
			src := testh.New(t).Source(handle)
			out := runExploreSteps(t, src, "actor",
				exploreStep{want: "actor_id", key: "r"},
				exploreStep{want: "PENELOPE", key: "1"},
				exploreStep{want: "1 frozen", key: "/nick\r"},
				exploreStep{want: "1/1", key: "\r"},
				exploreStep{want: "row 2", key: "\ra"},
				exploreStep{want: "u undo", key: "uc"},
				exploreStep{want: "v cell", key: "q"})
			require.Contains(t, out, "limit reached")
		})
	}
}

func TestExplore_ReloadCSV(t *testing.T) {
	path := filepath.Join(tu.TempDir(t), "towns.csv")
	require.NoError(t, os.WriteFile(path, []byte("id,city\n1,Atlanta\n2,Boulder\n"), 0o600))
	src := &source.Source{Handle: "@towns", Location: location.Parse(drivertype.CSV, path), Type: drivertype.CSV}
	runExploreSteps(t, src, source.MonotableName,
		exploreStep{want: "city", key: "R", before: func() error {
			return os.WriteFile(path, []byte("id,population,city\n1,200,Salem\n2,300,Denver\n"), 0o600)
		}},
		exploreStep{want: "population", key: "r"},
		exploreStep{want: "Salem", key: "q"})
}

type exploreStep struct {
	before    func() error
	want, key string
}

func runExploreSteps(t *testing.T, src *source.Source, table string, steps ...exploreStep) string {
	t.Helper()
	tr := testrun.New(t.Context(), t, nil).Add(*src)
	ctx, cancel := context.WithTimeout(tr.Context, 15*time.Second)
	defer cancel()
	cfg := explore.Config{
		Sources: tr.Run.Config.Collection.Sources(), FocusedSrc: src,
		FocusedTable: table, PreviewRows: 2,
	}
	in, keys := io.Pipe()
	screen := &exploreScreen{steps: steps, frames: make(chan struct{}, len(steps))}
	keyErr := make(chan error, 1)
	go func() {
		defer keys.Close()
		defer close(keyErr)
		for _, step := range steps {
			select {
			case <-ctx.Done():
				return
			case <-screen.frames:
			}
			if step.before != nil {
				if err := step.before(); err != nil {
					keyErr <- err
					cancel()
					return
				}
			}
			if _, err := io.WriteString(keys, step.key); err != nil {
				keyErr <- err
				return
			}
		}
	}()
	err := explore.Run(ctx, tr.Run, cfg, in, screen)
	cancel()
	_ = in.Close()
	require.NoError(t, <-keyErr)
	require.NoErrorf(t, err, "%s", screen.buf.String())
	require.Equal(t, len(steps), screen.step)
	return screen.buf.String()
}

type exploreScreen struct {
	frames chan struct{}
	buf    bytes.Buffer
	steps  []exploreStep
	step   int
}

func (s *exploreScreen) Write(p []byte) (int, error) {
	n, err := s.buf.Write(p)
	if s.step < len(s.steps) && bytes.Contains(s.buf.Bytes(), []byte(s.steps[s.step].want)) {
		s.frames <- struct{}{}
		s.step++
	}
	return n, err
}

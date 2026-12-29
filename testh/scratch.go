package testh

import (
	"context"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// ScratchEngine is a driver.ScratchEngine whose sources come from NewSourceFn.
// Its other methods are those of the embedded engine, which can be nil if the
// test doesn't execute a query on a scratch database.
type ScratchEngine struct {
	driver.ScratchEngine
	NewSourceFn func(ctx context.Context, fpath string) (src *source.Source, cleanFn func() error, err error)
}

// NewSource implements driver.ScratchEngine.
func (e ScratchEngine) NewSource(ctx context.Context, fpath string) (
	src *source.Source, cleanFn func() error, err error,
) {
	return e.NewSourceFn(ctx, fpath)
}

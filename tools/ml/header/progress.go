package main

import (
	"context"
	"io"
	"os"

	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/termz"
)

// showProgress returns a reader of r that shows a progress bar as it's read, as
// sq does. The bar goes to stderr, and only if that's a terminal. Arg size is
// how many bytes r has, or -1. Call stop when done, before printing anything.
func showProgress(msg string, size int64, r io.Reader) (_ io.Reader, stop func()) {
	if !termz.IsTerminal(os.Stderr) {
		return r, func() {}
	}
	colors := progress.DefaultColors()
	colors.EnableColor(termz.IsColorTerminal(os.Stderr))
	ctx := context.Background()
	p := progress.New(ctx, os.Stderr, progress.DefaultMaxBars, 0, colors)
	return progress.NewReader(progress.NewContext(ctx, p), indent+msg, size, r), p.Stop
}

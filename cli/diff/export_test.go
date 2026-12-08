package diff

import (
	"context"
	"sync"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/record"
)

// SetTableNamesFunc sets fn as the function that cfg uses to fetch a source's
// table names, in place of the run's metadata cache. Tests use it to make the
// fetch fail for one source.
func SetTableNamesFunc(cfg *Config, fn func(ctx context.Context, handle string) ([]string, error)) {
	cfg.tableNamesFn = fn
}

// ExecDataQuery executes query via execDataQuery, with fallback, and returns
// the number of records the query sent.
func ExecDataQuery(ctx context.Context, newQC func() *libsq.QueryContext, query, fallback string) (int, error) {
	rs := &dbResults{
		recCh:  make(chan record.Record, 100),
		errCh:  make(chan error),
		opened: make(chan struct{}),
	}

	var n int
	var wg sync.WaitGroup
	wg.Go(func() {
		<-rs.opened
		for range rs.recCh {
			n++
		}
	})

	err := execDataQuery(ctx, newQC, query, fallback, rs)
	if !rs.isOpened() {
		// The query engine never opened rs, so it won't close recCh.
		rs.signalNotExist()
	}
	wg.Wait()
	return n, err
}

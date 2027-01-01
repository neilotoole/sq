package diff

import (
	"context"

	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// SetTableNamesFunc sets fn as the function that cfg uses to fetch a source's
// table names, in place of the run's metadata cache. Tests use it to make the
// fetch fail for one source.
func SetTableNamesFunc(cfg *Config, fn func(ctx context.Context, handle string) ([]string, error)) {
	cfg.tableNamesFn = fn
}

// MetadataOpts returns the options with which a diff with modes reads a table's
// metadata. Tests use it to put the metadata that the diff will use in the run's
// metadata cache.
func MetadataOpts(modes *Modes) driver.MetadataOpts {
	return (&Config{Modes: modes}).metadataOpts()
}

// UsesKeyMerge reports whether a data diff of td1 and td2 aligns rows by
// primary key, rather than by position.
func UsesKeyMerge(ctx context.Context, ru *run.Run, td1, td2 source.Table) (bool, error) {
	r1, r2, err := ru.MDCache.TableMetaPair(ctx, td1, td2, MetadataOpts(&Modes{Data: true}))
	if err != nil {
		return false, err
	}
	_, ok := pkMergeKey(r1.Meta, r2.Meta)
	return ok, nil
}

// ResultColumns is exported for testing.
func ResultColumns(ctx context.Context, qc *libsq.QueryContext, td source.Table) ([]string, error) {
	return resultColumns(ctx, qc, td)
}

// SortedColumns is exported for testing.
func SortedColumns(ctx context.Context, qc *libsq.QueryContext, td source.Table) (names []string,
	unsortedErr error,
) {
	return sortedColumns(ctx, qc, td)
}

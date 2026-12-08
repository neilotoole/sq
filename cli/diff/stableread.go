package diff

import (
	"context"

	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// stableRead returns the dialect.StableRead of td's source: how its database
// reads a table's rows in an order that repeats from one read to the next. The
// positional path needs that, because it pairs the rows of the two tables in
// the order they arrive. See sq#1598.
//
// It returns the zero value, which reads the table as is, if td's source isn't
// a SQL source. A document source such as CSV is queried through sq's scratch
// database (SQLite or DuckDB), whose plain table read is already stable.
func stableRead(ctx context.Context, ru *run.Run, td source.Table) dialect.StableRead {
	src, err := ru.Config.Collection.Get(td.Handle)
	if err != nil {
		return dialect.StableRead{}
	}

	drvr, err := ru.DriverRegistry.SQLDriverFor(src.Type)
	if err != nil {
		lg.FromContext(ctx).Debug("Diff: no SQL driver for source; reading table as is",
			lga.Src, src, lga.Err, err)
		return dialect.StableRead{}
	}

	return drvr.Dialect().StableRead
}

// stableOrderCols returns the names of the columns of md to order a
// positional read by, per sr: nil if sr.OrderByColumns is false or md is nil,
// otherwise every column except those sr.Unsortable reports. A column with an
// empty name, which SQLite permits, is skipped, because the SLQ parser rejects
// the empty selector `.""`.
func stableOrderCols(md *metadata.Table, sr dialect.StableRead) []string {
	if !sr.OrderByColumns || md == nil {
		return nil
	}

	var cols []string
	for _, col := range md.Columns {
		if col == nil || col.Name == "" {
			continue
		}
		if sr.Unsortable != nil && sr.Unsortable(col.ColumnType) {
			continue
		}
		cols = append(cols, col.Name)
	}
	return cols
}

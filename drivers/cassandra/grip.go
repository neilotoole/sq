package cassandra

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

var _ driver.Grip = (*grip)(nil)

// grip implements driver.Grip.
type grip struct {
	closeErr error
	log      *slog.Logger
	db       *sql.DB
	src      *source.Source
	drvr     *driveri

	// readCols holds the columns that tableCols last loaded.
	readCols map[tablefq.T][]*columnRow

	// semver memoizes DBSemver.
	semver     driver.SemverCache
	closeOnce  sync.Once
	readColsMu sync.Mutex
}

// tableCols returns the columns of tbl. Planning a query asks for them several
// times, so it loads them only if reload is true, or if it hasn't yet. Each
// query should reload them once, because the table can change while g is open.
func (g *grip) tableCols(ctx context.Context, tbl tablefq.T, reload bool) ([]*columnRow, error) {
	g.readColsMu.Lock()
	cols, ok := g.readCols[tbl]
	g.readColsMu.Unlock()
	if ok && !reload {
		return cols, nil
	}
	keyspace, err := keyspaceOr(ctx, g.db, tbl.Schema)
	if err != nil {
		return nil, err
	}
	tbls, err := loadColumns(ctx, g.db, keyspace, tbl.Table)
	if err != nil {
		return nil, err
	}
	cols = tbls[tbl.Table]
	if len(cols) == 0 {
		return nil, driver.NewNotExistError(errz.Errorf("table {%s} does not exist", tbl.Table), tbl.Table)
	}

	g.readColsMu.Lock()
	defer g.readColsMu.Unlock()
	if g.readCols == nil {
		g.readCols = map[tablefq.T][]*columnRow{}
	}
	g.readCols[tbl] = cols
	return cols, nil
}

// tableColsOf returns the columns of tbl, a table of grp's source: see
// grip.tableCols.
func tableColsOf(ctx context.Context, grp driver.Grip, tbl tablefq.T, reload bool) ([]*columnRow, error) {
	g, ok := grp.(*grip)
	if !ok {
		return nil, errz.Errorf("cassandra: unexpected grip type {%T}", grp)
	}
	return g.tableCols(ctx, tbl, reload)
}

// DB implements driver.Grip.
func (g *grip) DB(context.Context) (*sql.DB, error) {
	return g.db, nil
}

// SQLDriver implements driver.Grip.
func (g *grip) SQLDriver() driver.SQLDriver {
	return g.drvr
}

// Source implements driver.Grip.
func (g *grip) Source() *source.Source {
	return g.src
}

// BackingSource implements driver.Grip.
func (g *grip) BackingSource() (src *source.Source, readOnly bool) {
	return g.src, false
}

// QualifyTable implements driver.Grip.
func (g *grip) QualifyTable(tblName string) tablefq.T {
	return driver.DefaultQualifyTable(g.src, g.drvr.Dialect(), tblName)
}

// SourceMetadata implements driver.Grip. Row counts are always unknown: see
// loadTables.
func (g *grip) SourceMetadata(ctx context.Context, noSchema bool, _ driver.MetadataOpts,
) (*metadata.Source, error) {
	bar := progress.FromContext(ctx).NewUnitCounter(g.Source().Handle+": read schema", "item")
	defer bar.Stop()
	return getSourceMetadata(progress.NewBarContext(ctx, bar), g.src, g.db, noSchema)
}

// TableMetadata implements driver.Grip. The row count is always unknown: see
// loadTables.
func (g *grip) TableMetadata(ctx context.Context, tblName string, _ driver.MetadataOpts,
) (*metadata.Table, error) {
	return getTableMetadata(ctx, g.db, tblName)
}

// DBSemver implements driver.Grip.
func (g *grip) DBSemver(ctx context.Context) (string, error) {
	return g.semver.Get(func() (string, error) { return g.drvr.DBSemver(ctx, g.db) })
}

// Close implements driver.Grip. Subsequent calls are no-op and return the
// same error.
func (g *grip) Close() error {
	g.closeOnce.Do(func() {
		g.closeErr = errw(g.db.Close())
		if g.closeErr != nil {
			g.log.Error(lgm.CloseDB, lga.Handle, g.src.Handle, lga.Err, g.closeErr)
		} else {
			g.log.Debug(lgm.CloseDB, lga.Handle, g.src.Handle)
		}
	})
	return g.closeErr
}

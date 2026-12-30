package oracle

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"

	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// grip implements driver.Grip for Oracle.
type grip struct {
	closeErr  error
	log       *slog.Logger
	db        *sql.DB
	src       *source.Source
	drvr      *driveri
	semver    driver.SemverCache
	closeOnce sync.Once
}

var _ driver.Grip = (*grip)(nil)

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

// TableMetadata implements driver.Grip.
func (g *grip) TableMetadata(ctx context.Context, tblName string, counts driver.RowCounts,
) (*metadata.Table, error) {
	bar := progress.FromContext(ctx).NewUnitCounter(
		g.Source().Handle+"."+tblName+": read schema", "item",
	)
	defer bar.Stop()
	ctx = progress.NewBarContext(ctx, bar)

	md, err := getObjectMetadata(ctx, g.db, g.src.Schema, tblName, counts)
	// A query can resolve a synonym that the table and view lookup omits.
	return md, driver.ConfirmNotExist(ctx, g.drvr, g.db, g.QualifyTable(tblName), err)
}

// SourceMetadata implements driver.Grip.
func (g *grip) SourceMetadata(ctx context.Context, noSchema bool, counts driver.RowCounts,
) (*metadata.Source, error) {
	bar := progress.FromContext(ctx).NewUnitCounter(
		g.Source().Handle+": read schema", "item",
	)
	defer bar.Stop()
	ctx = progress.NewBarContext(ctx, bar)

	return getSourceMetadata(ctx, g.src, g.db, noSchema, counts)
}

// DBSemver implements driver.Grip.
func (g *grip) DBSemver(ctx context.Context) (string, error) {
	return g.semver.Get(func() (string, error) { return g.drvr.DBSemver(ctx, g.db) })
}

// Close implements driver.Grip.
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

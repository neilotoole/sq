package bigquery

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"

	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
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

	closeOnce sync.Once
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

// SourceMetadata implements driver.Grip.
func (g *grip) SourceMetadata(ctx context.Context, noSchema bool, opts driver.MetadataOpts,
) (md *metadata.Source, err error) {
	err = withConnector(ctx, g.db, func(c *connector) error {
		md, err = sourceMetadata(ctx, c, g.src, noSchema)
		return err
	})
	if md != nil {
		for _, tbl := range md.Tables {
			applyMetadataOpts(tbl, opts)
		}
	}
	return md, err
}

// TableMetadata implements driver.Grip.
func (g *grip) TableMetadata(ctx context.Context, tblName string, opts driver.MetadataOpts,
) (md *metadata.Table, err error) {
	err = withConnector(ctx, g.db, func(c *connector) error {
		md, err = tableMetadata(ctx, c, tblName)
		return err
	})
	if md != nil {
		applyMetadataOpts(md, opts)
	}
	return md, err
}

// applyMetadataOpts removes what opts leaves out from md. BigQuery returns it with
// the other metadata, but the options mean the same on every driver.
func applyMetadataOpts(md *metadata.Table, opts driver.MetadataOpts) {
	if opts.SkipRowCounts {
		md.RowCount = -1
	}
	if opts.SkipForeignKeys {
		md.FK = nil
	}
}

// DBSemver implements driver.Grip. It always returns an error: see
// driveri.DBSemver.
func (g *grip) DBSemver(ctx context.Context) (string, error) {
	return g.drvr.DBSemver(ctx, g.db)
}

// Close implements driver.Grip. Subsequent calls are no-op and return the same
// error.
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

package xlsx

import (
	"context"
	"database/sql"
	"log/slog"

	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// grip implements driver.Grip. It implements a deferred ingest
// of the Excel data.
type grip struct {
	log    *slog.Logger
	src    *source.Source
	files  *files.Files
	dbGrip driver.Grip
}

// DB implements driver.Grip.
func (g *grip) DB(ctx context.Context) (*sql.DB, error) {
	return g.dbGrip.DB(ctx)
}

// SQLDriver implements driver.Grip.
func (g *grip) SQLDriver() driver.SQLDriver {
	return g.dbGrip.SQLDriver()
}

// Source implements driver.Grip.
func (g *grip) Source() *source.Source {
	return g.src
}

// BackingSource implements driver.Grip.
func (g *grip) BackingSource() (src *source.Source, readOnly bool) {
	return g.dbGrip.BackingSource()
}

// QualifyTable implements driver.Grip.
func (g *grip) QualifyTable(tblName string) tablefq.T {
	return g.dbGrip.QualifyTable(tblName)
}

// SourceMetadata implements driver.Grip.
func (g *grip) SourceMetadata(ctx context.Context, noSchema bool, counts driver.RowCounts,
) (*metadata.Source, error) {
	md, err := g.dbGrip.SourceMetadata(ctx, noSchema, counts)
	if err != nil {
		return nil, err
	}

	md.Handle = g.src.Handle
	md.Driver = drivertype.XLSX
	md.Location = g.src.Location
	if md.Name, err = g.src.Location.Filename(); err != nil {
		return nil, err
	}
	md.FQName = md.Name

	var size int64
	if size, err = g.files.Filesize(ctx, g.src); err != nil {
		return nil, err
	}
	md.Size = &size

	return md, nil
}

// DBSemver implements driver.Grip.
func (g *grip) DBSemver(ctx context.Context) (string, error) {
	return g.dbGrip.DBSemver(ctx)
}

// TableMetadata implements driver.Grip.
func (g *grip) TableMetadata(ctx context.Context, tblName string, counts driver.RowCounts,
) (*metadata.Table, error) {
	return g.dbGrip.TableMetadata(ctx, tblName, counts)
}

// Close implements driver.Grip.
func (g *grip) Close() error {
	g.log.Debug(lgm.CloseDB, lga.Handle, g.src.Handle)

	return g.dbGrip.Close()
}

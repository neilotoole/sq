package mysql

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"

	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// grip implements driver.Grip.
type grip struct {
	closeErr  error
	log       *slog.Logger
	db        *sql.DB
	src       *source.Source
	drvr      *driveri
	srv       serverVersion
	closeOnce sync.Once
	srvMu     sync.Mutex
	srvOK     bool

	// tinyInt1Bool is true if the grip's connections read a signed
	// TINYINT(1) column as bool, and so inspect reports it as kind bool. See
	// OptTinyint1As.
	tinyInt1Bool bool
}

// DB implements driver.Grip.
func (g *grip) DB(context.Context) (*sql.DB, error) {
	return g.db, nil
}

// SQLDriver implements driver.Grip.
func (g *grip) SQLDriver() driver.SQLDriver {
	// DBProperties runs outside the metadata loaders. Keep its retry
	// override local to this source, since the registry shares the driver.
	if !tuning.OptMaxRetryInterval.IsSet(g.src.Options) {
		return g.drvr
	}
	d := *g.drvr
	d.retryInterval = new(tuning.OptMaxRetryInterval.Get(g.src.Options))
	return &d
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
	bar := progress.FromContext(ctx).NewUnitCounter(g.Source().Handle+"."+tblName+": read schema", "item")
	defer bar.Stop()
	ctx = progress.NewBarContext(ctx, bar)
	ctx = sourceOptionsContext(ctx, g.src)

	return getTableMetadata(ctx, g.db, g.serverVersionForMetadata(ctx), g.tinyInt1Bool, tblName, counts)
}

// SourceMetadata implements driver.Grip.
func (g *grip) SourceMetadata(ctx context.Context, noSchema bool, counts driver.RowCounts,
) (*metadata.Source, error) {
	bar := progress.FromContext(ctx).NewUnitCounter(g.Source().Handle+": read schema", "item")
	defer bar.Stop()
	ctx = progress.NewBarContext(ctx, bar)

	return getSourceMetadata(ctx, g.src, g.db, g.serverVersionForMetadata(ctx), g.tinyInt1Bool, noSchema, counts)
}

// sourceOptionsContext returns ctx with the options in effect for src: its
// own options over ctx's, which hold the global ones. The metadata loaders
// read options such as tuning.OptMaxRetryInterval from the result.
func sourceOptionsContext(ctx context.Context, src *source.Source) context.Context {
	return options.NewContext(ctx, options.Merge(options.FromContext(ctx), src.Options))
}

// serverVersionForMetadata returns the server's version for the metadata
// loaders, which use it to tell MariaDB from MySQL. The version is normally
// cached when the grip is opened. If it can't be determined, the loaders treat
// the server as MySQL, except that they report column defaults as the catalog
// stores them, so the error is logged rather than returned.
func (g *grip) serverVersionForMetadata(ctx context.Context) serverVersion {
	srv, err := g.serverVersion(ctx)
	if err != nil {
		g.log.Warn("Cannot determine server version for metadata", lga.Handle, g.src.Handle, lga.Err, err)
		return serverVersion{}
	}
	return srv
}

// serverVersion returns the server's version. Like [driver.SemverCache], it
// caches only on success: the version is immutable for the grip's lifetime,
// and a failed (e.g. context-canceled) fetch doesn't poison later calls.
func (g *grip) serverVersion(ctx context.Context) (serverVersion, error) {
	g.srvMu.Lock()
	defer g.srvMu.Unlock()
	if g.srvOK {
		return g.srv, nil
	}
	srv, err := g.drvr.serverVersion(ctx, g.db)
	if err != nil {
		return serverVersion{}, err
	}
	g.srv, g.srvOK = srv, true
	return srv, nil
}

// primeServerVersion seeds the cache behind serverVersion with srv, the
// version read by the opening ping. A zero srv (the version select failed) is
// ignored, so that serverVersion fetches as normal.
func (g *grip) primeServerVersion(srv serverVersion) {
	if srv.semver == "" {
		return
	}
	g.srvMu.Lock()
	defer g.srvMu.Unlock()
	g.srv, g.srvOK = srv, true
}

// DBSemver implements driver.Grip.
func (g *grip) DBSemver(ctx context.Context) (string, error) {
	srv, err := g.serverVersion(ctx)
	if err != nil {
		return "", err
	}
	return srv.semver, nil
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

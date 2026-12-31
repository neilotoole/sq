package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"

	"github.com/neilotoole/sq/libsq/core/debugz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/tablefq"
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

// errTableLookupNoRows is returned inside grip.TableMetadata when its table
// lookup finds no rows; TableMetadata replaces it with a NotExistError.
var errTableLookupNoRows = errors.New("sqlserver: table lookup found no rows")

// TableMetadata implements driver.Grip.
func (g *grip) TableMetadata(ctx context.Context, tblName string, counts driver.RowCounts,
) (*metadata.Table, error) {
	bar := progress.FromContext(ctx).NewUnitCounter(g.Source().Handle+"."+tblName+": read schema", "item")
	defer bar.Stop()
	ctx = progress.NewBarContext(ctx, bar)

	query := `SELECT TABLE_CATALOG, TABLE_SCHEMA, TABLE_TYPE
FROM INFORMATION_SCHEMA.TABLES
WHERE TABLE_NAME = @p1 AND TABLE_SCHEMA = `
	args := []any{tblName}
	if g.src.Schema != "" {
		query += "@p2"
		args = append(args, g.src.Schema)
	} else {
		// Let SQL Server resolve an unqualified name in the user's default
		// schema, then dbo. QUOTENAME keeps a dot inside the table name.
		query += "OBJECT_SCHEMA_NAME(OBJECT_ID(QUOTENAME(@p1)))"
	}

	// The lookup and the per-table catalog queries can lose a lock race
	// against concurrent DDL and be chosen as a deadlock victim (error 1205);
	// retry them together. A table that isn't found isn't retried.
	md, err := loadWithRetry(ctx, func() (*metadata.Table, error) {
		var catalog, schema, tblType string
		err := g.db.QueryRowContext(ctx, query, args...).Scan(&catalog, &schema, &tblType)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, errz.Err(errTableLookupNoRows)
			}
			return nil, errw(err)
		}

		return getTableMetadata(ctx, g.db, catalog, schema, tblName, tblType, true, counts)
	})
	if errors.Is(err, errTableLookupNoRows) {
		// INFORMATION_SCHEMA.TABLES omits synonyms, which a query finds.
		err = driver.NewNotExistError(errz.Errorf("table {%s} not found", tblName), tblName)
		return nil, driver.ConfirmNotExist(ctx, g.drvr, g.db, g.QualifyTable(tblName), err)
	}
	if err != nil {
		return nil, err
	}
	progress.Incr(ctx, 1)
	debugz.DebugSleep(ctx)

	return md, nil
}

// SourceMetadata implements driver.Grip.
func (g *grip) SourceMetadata(ctx context.Context, noSchema bool, counts driver.RowCounts,
) (*metadata.Source, error) {
	bar := progress.FromContext(ctx).NewUnitCounter(g.Source().Handle+": read schema", "item")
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

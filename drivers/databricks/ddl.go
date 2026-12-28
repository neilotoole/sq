package databricks

import (
	"context"
	"strings"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
)

// copyCleanupTimeout bounds the drop of a failed CopyTable's destination.
const copyCleanupTimeout = 30 * time.Second

// dbTypeForKind returns the Databricks type that sq creates for a column of
// kind k. Kinds without a native type (UUID, null and unknown) are STRING.
func dbTypeForKind(k kind.Kind) string {
	switch k { //nolint:exhaustive // The rest are STRING.
	case kind.Int:
		return "BIGINT"
	case kind.Float:
		return "DOUBLE"
	case kind.Decimal:
		return "DECIMAL(38,9)"
	case kind.Bool:
		return "BOOLEAN"
	case kind.Datetime:
		return "TIMESTAMP_NTZ"
	case kind.Date:
		return "DATE"
	case kind.Time:
		return "TIME"
	case kind.Bytes:
		return "BINARY"
	default:
		return "STRING"
	}
}

// tblfmt returns tbl, backtick-quoted.
func tblfmt(tbl tablefq.T) string {
	return tbl.Render(stringz.BacktickQuote)
}

// createTableSQL returns the CREATE TABLE statement for tblDef. A column is
// NOT NULL if tblDef says so, and the table has a PRIMARY KEY constraint
// only if tblDef names a PK column. Column defaults are ignored, and the
// statement sets no table properties: in particular, no column mapping.
func createTableSQL(tblDef *schema.Table) string {
	defs := make([]string, 0, len(tblDef.Cols)+1)
	for _, col := range tblDef.Cols {
		def := stringz.BacktickQuote(col.Name) + " " + dbTypeForKind(col.Kind)
		if col.NotNull {
			def += " NOT NULL"
		}
		defs = append(defs, def)
	}
	if tblDef.PKColName != "" {
		defs = append(defs, "PRIMARY KEY ("+stringz.BacktickQuote(tblDef.PKColName)+")")
	}
	return "CREATE TABLE " + tblfmt(tablefq.New(tblDef.Name)) + " (" + strings.Join(defs, driver.Comma) + ")"
}

// CreateTable implements driver.SQLDriver.
func (d *driveri) CreateTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error {
	_, err := db.ExecContext(ctx, createTableSQL(tblDef))
	return errw(err)
}

// CopyTable implements driver.SQLDriver. It creates toTable with CREATE
// TABLE LIKE, which copies fromTable's columns, constraints, comments and
// table properties. If copyData is true, it then copies the rows with
// INSERT ... SELECT, and returns the count of rows copied. If the INSERT
// fails, CopyTable drops toTable, which it created. If CREATE TABLE fails
// without the server rejecting it, CopyTable drops nothing, and its error
// says that the table may have been created.
func (d *driveri) CopyTable(ctx context.Context, db sqlz.DB, fromTable, toTable tablefq.T, copyData bool,
) (int64, error) {
	stmt := "CREATE TABLE " + tblfmt(toTable) + " LIKE " + tblfmt(fromTable)
	if _, err := db.ExecContext(ctx, stmt); err != nil {
		// Unless the server rejected the statement, CopyTable can't know
		// whether it created toTable, so it drops nothing, and says so.
		if classifyExecErr(err, true) != driver.ExecErrRejected {
			return 0, errz.Wrapf(errw(err), "create table %s: the table may have been created by this command",
				toTable.Table)
		}
		return 0, errw(err)
	}
	if !copyData {
		return 0, nil
	}

	stmt = "INSERT INTO " + tblfmt(toTable) + " SELECT * FROM " + tblfmt(fromTable)
	res, err := db.ExecContext(ctx, stmt)
	if err != nil {
		return 0, dropCopyDest(ctx, db, toTable, errw(err))
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, errw(err)
	}
	return affected, nil
}

// dropCopyDest drops toTable, the destination that CopyTable created, after
// the copy's INSERT failed with err. The caller's context may be done, so
// the drop gets its own bounded context. It returns err, joined with the
// drop's error if the drop fails.
func dropCopyDest(ctx context.Context, db sqlz.DB, toTable tablefq.T, err error) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), copyCleanupTimeout)
	defer cancel()
	if _, dropErr := db.ExecContext(cleanupCtx, "DROP TABLE IF EXISTS "+tblfmt(toTable)); dropErr != nil {
		err = errz.Append(err, errz.Wrapf(errw(dropErr), "drop table %s", toTable.Table))
	}
	return err
}

// Truncate implements driver.SQLDriver. Its src must have its secrets
// resolved. Databricks doesn't report the count of rows truncated, so it
// returns dialect.RowsAffectedUnsupported.
func (d *driveri) Truncate(ctx context.Context, src *source.Source, tbl string, _ bool) (int64, error) {
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return 0, err
	}
	defer lg.WarnIfCloseError(d.log, lgm.CloseDB, db)

	if _, err = db.ExecContext(ctx, "TRUNCATE TABLE "+tblfmt(tablefq.New(tbl))); err != nil {
		return 0, errw(err)
	}
	return dialect.RowsAffectedUnsupported, nil
}

// DropTable implements driver.SQLDriver.
func (d *driveri) DropTable(ctx context.Context, db sqlz.DB, tbl tablefq.T, ifExists bool) error {
	stmt := "DROP TABLE "
	if ifExists {
		stmt += "IF EXISTS "
	}
	_, err := db.ExecContext(ctx, stmt+tblfmt(tbl))
	return errw(err)
}

// CreateSchema implements driver.SQLDriver. It creates the schema in the
// current catalog.
func (d *driveri) CreateSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	_, err := db.ExecContext(ctx, "CREATE SCHEMA "+stringz.BacktickQuote(schemaName))
	return errw(err)
}

// DropSchema implements driver.SQLDriver. It drops the schema of the current
// catalog, and the tables and views that it holds.
func (d *driveri) DropSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	_, err := db.ExecContext(ctx, "DROP SCHEMA "+stringz.BacktickQuote(schemaName)+" CASCADE")
	return errw(err)
}

// AlterTableRename implements driver.SQLDriver.
func (d *driveri) AlterTableRename(ctx context.Context, db sqlz.DB, tbl, newName string) error {
	_, err := db.ExecContext(ctx, "ALTER TABLE "+tblfmt(tablefq.New(tbl))+" RENAME TO "+tblfmt(tablefq.New(newName)))
	return errw(err)
}

// AlterTableAddColumn implements driver.SQLDriver. The column's type is
// dbTypeForKind's. Databricks adds a TIME column to a Delta table only if the
// table has the timeType feature, and a TIMESTAMP_NTZ column only if it has
// timestampNtz; sq enables neither.
func (d *driveri) AlterTableAddColumn(ctx context.Context, db sqlz.DB, tbl, col string, knd kind.Kind) error {
	stmt := "ALTER TABLE " + tblfmt(tablefq.New(tbl)) + " ADD COLUMN " + stringz.BacktickQuote(col) +
		" " + dbTypeForKind(knd)
	_, err := db.ExecContext(ctx, stmt)
	return errw(err)
}

// AlterTableRenameColumn implements driver.SQLDriver. Databricks renames a
// column only on a table with column mapping, which tables that sq creates
// don't have: on those, the error is the server's.
func (d *driveri) AlterTableRenameColumn(ctx context.Context, db sqlz.DB, tbl, col, newName string) error {
	stmt := "ALTER TABLE " + tblfmt(tablefq.New(tbl)) + " RENAME COLUMN " + stringz.BacktickQuote(col) +
		" TO " + stringz.BacktickQuote(newName)
	_, err := db.ExecContext(ctx, stmt)
	return errw(err)
}

// AlterTableColumnKinds implements driver.SQLDriver. The sq Databricks
// driver does not implement column type changes.
func (d *driveri) AlterTableColumnKinds(_ context.Context, _ sqlz.DB, _ string, _ []string, _ []kind.Kind) error {
	return errz.Err(&driver.FeatureUnavailableError{
		Driver:  Type,
		DBMS:    "Databricks",
		Feature: "alter column kinds",
		Reason:  driver.ReasonDriver,
	})
}

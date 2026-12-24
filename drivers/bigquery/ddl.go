package bigquery

import (
	"context"
	"net/http"
	"regexp"

	"cloud.google.com/go/bigquery"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
)

// typeForKind returns the type of a column that sq creates for kind k. It's
// STRING for a kind that has no type of its own.
func typeForKind(k kind.Kind) string {
	switch k { //nolint:exhaustive
	case kind.Int:
		return typeInt64
	case kind.Float:
		return typeFloat64
	case kind.Decimal:
		return typeBigNumeric
	case kind.Bool:
		return typeBool
	case kind.Date:
		return typeDate
	case kind.Time:
		return typeTime
	case kind.Datetime:
		return typeDatetime
	case kind.Bytes:
		return typeBytes
	default:
		return typeString
	}
}

// checkNewName returns an error if name, that of a table, can't be used in SQL
// as it is. Where SQL creates a table, enquote's encoded name would become the
// table's name.
func checkNewName(name string) error {
	if cleanColName(name) != name {
		return errz.Errorf("bigquery: invalid name {%s}", name)
	}
	return nil
}

// datasetNameRe matches a name that BigQuery accepts for a dataset.
var datasetNameRe = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// fqName returns tbl with the source's project and dataset, unless it has its
// own. BigQuery looks for a dataset that has no project in the billing project,
// even if the job has a default dataset.
func fqName(c *connector, tbl tablefq.T) (tablefq.T, error) {
	if tbl.Schema == "" {
		if err := requireDataset(c); err != nil {
			return tbl, err
		}
		tbl.Schema = c.cfg.Dataset
	}
	if tbl.Catalog == "" {
		tbl.Catalog = c.cfg.Project
	}
	return tbl, nil
}

// execDDL runs stmt, which is free unless it reads a table.
func execDDL(ctx context.Context, db sqlz.DB, stmt string) error {
	_, err := db.ExecContext(ctx, stmt)
	return errw(err)
}

// CreateTable implements driver.SQLDriver. A column name that BigQuery rejects
// is changed, and the column's description is then the original name: see
// destColNames. Default values and foreign keys aren't created.
func (d *driveri) CreateTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error {
	md, err := newTableMetadata(tblDef)
	if err != nil {
		return err
	}
	return withConnector(ctx, db, func(c *connector) error {
		if err := requireDataset(c); err != nil {
			return err
		}
		return createTable(ctx, c.dataset().Table(tblDef.Name), md)
	})
}

// newTableMetadata returns the metadata that creates the table tblDef.
func newTableMetadata(tblDef *schema.Table) (*bigquery.TableMetadata, error) {
	md := &bigquery.TableMetadata{Schema: make(bigquery.Schema, len(tblDef.Cols))}
	names := destColNames(tblDef.ColNames())
	for i, col := range tblDef.Cols {
		f := &bigquery.FieldSchema{
			Name:     names[i],
			Type:     bigquery.FieldType(typeForKind(col.Kind)),
			Required: col.NotNull,
		}
		if f.Name != col.Name {
			f.Description = col.Name
		}
		md.Schema[i] = f

		if tblDef.PKColName != "" && col.Name == tblDef.PKColName {
			md.TableConstraints = &bigquery.TableConstraints{PrimaryKey: &bigquery.PrimaryKey{Columns: []string{f.Name}}}
		}
	}
	if tblDef.PKColName != "" && md.TableConstraints == nil {
		return nil, errz.Errorf("bigquery: table {%s} has no column {%s} for its primary key",
			tblDef.Name, tblDef.PKColName)
	}
	return md, nil
}

// createTable creates tbl through the API, which bills nothing. Any error is an
// outcomeError, whose class is ExecErrUnconfirmed if the table may have been
// created.
func createTable(ctx context.Context, tbl *bigquery.Table, md *bigquery.TableMetadata) error {
	if err := ctx.Err(); err != nil {
		return newOutcomeError(driver.ExecErrLocal, err)
	}
	tries := &attempts{}
	err := tbl.Create(tries.trace(ctx), md)
	if err == nil {
		return nil
	}
	class := driver.ExecErrUnconfirmed
	if tries.single() && (isRefusal(err) || httpCode(err) == http.StatusConflict) {
		// A 409 means that the table exists. After an earlier attempt, that one may
		// have created it.
		class = driver.ExecErrRejected
	}
	return newOutcomeError(class, err)
}

// CopyTable implements driver.SQLDriver. The new table has fromTable's primary
// and foreign keys, which a view doesn't have. It's an error if toTable exists, even
// if it's empty.
func (d *driveri) CopyTable(ctx context.Context, db sqlz.DB, fromTable, toTable tablefq.T, copyData bool,
) (copied int64, err error) {
	if err = checkNewName(toTable.Table); err != nil {
		return 0, err
	}
	err = withConnector(ctx, db, func(c *connector) error {
		copied, err = copyTable(ctx, c, db, fromTable, toTable, copyData)
		return err
	})
	return copied, err
}

// copyTable implements CopyTable. The db is c's.
func copyTable(ctx context.Context, c *connector, db sqlz.DB, from, to tablefq.T, copyData bool) (int64, error) {
	from, err := fqName(c, from)
	if err != nil {
		return 0, err
	}
	if to, err = fqName(c, to); err != nil {
		return 0, err
	}
	src := c.client.DatasetInProject(from.Catalog, from.Schema).Table(from.Table)
	dest := c.client.DatasetInProject(to.Catalog, to.Schema).Table(to.Table)

	basic := bigquery.WithMetadataView(bigquery.BasicMetadataView)
	srcMD, err := src.Metadata(ctx, basic)
	if err != nil {
		return 0, errw(err)
	}
	// A copy job would write to a table that's empty.
	switch _, err = dest.Metadata(ctx, basic); {
	case err == nil:
		return 0, errz.Errorf("bigquery: {%s} already exists", to.Table)
	case httpCode(err) != http.StatusNotFound:
		return 0, errw(err)
	}

	// Copy jobs and CREATE TABLE LIKE don't accept a view. An external table or a
	// snapshot is copied in the same way as a view.
	isTable := srcMD.Type == bigquery.RegularTable
	switch {
	case isTable && copyData:
		err = runCopyJob(ctx, c, src, dest)
	case isTable:
		err = execDDL(ctx, db, "CREATE TABLE "+to.Render(enquote)+" LIKE "+from.Render(enquote))
	case copyData:
		err = execDDL(ctx, db, "CREATE TABLE "+to.Render(enquote)+" AS SELECT * FROM "+from.Render(enquote))
	default:
		err = createTable(ctx, dest, &bigquery.TableMetadata{Schema: srcMD.Schema})
	}
	if err != nil {
		if classifyExecErr(err, true) == driver.ExecErrUnconfirmed {
			return 0, errz.Wrapf(err, "table {%s} may have been created by this command", to.Table)
		}
		return 0, err
	}
	if !copyData {
		return 0, nil
	}

	destMD, err := dest.Metadata(ctx)
	if err != nil {
		// The copy is done, so this isn't a reason to fail.
		lg.FromContext(ctx).Warn("Can't get the row count of the new table", lga.Table, to.Table, lga.Err, errw(err))
		return dialect.RowsAffectedUnsupported, nil
	}
	return int64(destMD.NumRows), nil //nolint:gosec // No table has 2^63 rows.
}

// runCopyJob copies the table src to dest, which must not have rows, with a copy
// job. That's free, and copies either every row or none.
func runCopyJob(ctx context.Context, c *connector, src, dest *bigquery.Table) error {
	jobID := newJobID()
	copier := dest.CopierFrom(src)
	copier.JobID = jobID
	copier.WriteDisposition = bigquery.WriteEmpty
	_, err := c.waits.runJob(ctx, c.client, jobID, copier.Run)
	return err
}

// Truncate implements driver.SQLDriver. The secrets in src must be resolved.
func (d *driveri) Truncate(ctx context.Context, src *source.Source, tbl string, _ bool) (int64, error) {
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return 0, err
	}
	defer lg.WarnIfCloseError(d.log, lgm.CloseDB, db)

	affected, err := sqlz.ExecAffected(ctx, db, "TRUNCATE TABLE "+enquote(tbl))
	return affected, errw(err)
}

// DropTable implements driver.SQLDriver.
func (d *driveri) DropTable(ctx context.Context, db sqlz.DB, tbl tablefq.T, ifExists bool) error {
	return withConnector(ctx, db, func(c *connector) (err error) {
		if tbl, err = fqName(c, tbl); err != nil {
			return err
		}
		stmt := "DROP TABLE "
		if ifExists {
			stmt += "IF EXISTS "
		}
		return execDDL(ctx, db, stmt+tbl.Render(enquote))
	})
}

// CreateSchema implements driver.SQLDriver. The dataset is in the source's
// project, and in the location of the source's dataset.
func (d *driveri) CreateSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	return execSchemaDDL(ctx, db, "CREATE SCHEMA ", schemaName, "")
}

// DropSchema implements driver.SQLDriver. It drops a dataset of the source's
// project, and everything in it.
func (d *driveri) DropSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	return execSchemaDDL(ctx, db, "DROP SCHEMA ", schemaName, " CASCADE")
}

// execSchemaDDL runs a statement on a dataset of the source's project. Without
// the project, BigQuery would use the billing project.
func execSchemaDDL(ctx context.Context, db sqlz.DB, verb, dataset, suffix string) error {
	if !datasetNameRe.MatchString(dataset) {
		return errz.Errorf("bigquery: invalid dataset name {%s}", dataset)
	}
	return withConnector(ctx, db, func(c *connector) error {
		return execDDL(ctx, db, verb+enquote(c.cfg.Project)+"."+enquote(dataset)+suffix)
	})
}

// AlterTableRename implements driver.SQLDriver. BigQuery refuses to rename a table
// that has a primary key.
func (d *driveri) AlterTableRename(ctx context.Context, db sqlz.DB, tbl, newName string) error {
	if err := checkNewName(newName); err != nil {
		return err
	}
	return execDDL(ctx, db, "ALTER TABLE "+enquote(tbl)+" RENAME TO "+enquote(newName))
}

// AlterTableAddColumn implements driver.SQLDriver. If BigQuery rejects the name
// col, it's changed as in CreateTable, but without a suffix: it's an error if the
// table already has a column of the changed name.
func (d *driveri) AlterTableAddColumn(ctx context.Context, db sqlz.DB, tbl, col string, knd kind.Kind) error {
	name := cleanColName(col)
	stmt := "ALTER TABLE " + enquote(tbl) + " ADD COLUMN " + enquote(name) + " " + typeForKind(knd)
	if name != col {
		stmt += " OPTIONS (description = " + quoteString(col) + ")"
	}
	return execDDL(ctx, db, stmt)
}

// AlterTableRenameColumn implements driver.SQLDriver. If BigQuery rejects
// newName, it's changed as in AlterTableAddColumn, but the column's description
// stays as it was.
func (d *driveri) AlterTableRenameColumn(ctx context.Context, db sqlz.DB, tbl, col, newName string) error {
	cols, err := readDestCols(ctx, db, tbl, []string{col})
	if err != nil {
		return err
	}
	return execDDL(ctx, db, "ALTER TABLE "+enquote(tbl)+" RENAME COLUMN "+enquote(cols[0].Name)+
		" TO "+enquote(cleanColName(newName)))
}

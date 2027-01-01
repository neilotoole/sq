package bigquery

import (
	"context"
	"strings"

	"cloud.google.com/go/bigquery"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
)

// PrepareInsertStmt implements driver.SQLDriver. It's for a few rows: unlike
// NewBatchInsert, each execution runs a query job, and values aren't checked for
// digits that the column's type can't hold.
func (d *driveri) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	numRows int,
) (*driver.StmtExecer, error) {
	cols, err := readDestCols(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}
	query, err := driver.InsertSQL(d, tablefq.New(destTbl), colNames(cols), numRows)
	if err != nil {
		return nil, err
	}
	return prepareWrite(ctx, db, destTbl, query, cols, numRows*len(cols))
}

// PrepareUpdateStmt implements driver.SQLDriver. If where is empty, every row is
// updated. As in PrepareInsertStmt, values aren't checked for digits that the
// column's type can't hold.
func (d *driveri) PrepareUpdateStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	where string,
) (*driver.StmtExecer, error) {
	cols, err := readDestCols(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}
	sets := colNames(cols)
	for i, name := range sets {
		sets[i] = enquote(name) + " = ?"
	}
	if where == "" {
		where = "TRUE" // BigQuery requires a WHERE.
	}
	query := "UPDATE " + enquote(destTbl) + " SET " + strings.Join(sets, driver.Comma) + " WHERE " + where
	return prepareWrite(ctx, db, destTbl, query, cols, len(cols))
}

// prepareWrite returns a StmtExecer for query, whose first numVals args are
// values for cols of destTbl, repeated for each row. Any other args, such as
// those of a WHERE, have the type that suits their values.
func prepareWrite(ctx context.Context, db sqlz.DB, destTbl, query string, cols []*bigquery.FieldSchema, numVals int,
) (*driver.StmtExecer, error) {
	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}

	execFn := func(ctx context.Context, args ...any) (int64, error) {
		if len(args) < numVals {
			return 0, errz.Errorf("bigquery: got %d values for %d placeholders", len(args), numVals)
		}
		params := make([]any, len(args))
		copy(params, args)
		for i := range numVals {
			p, err := paramFor(cols[i%len(cols)], args[i])
			if err != nil {
				return 0, err
			}
			params[i] = p
		}
		res, err := stmt.ExecContext(ctx, params...)
		if err != nil {
			return 0, errw(err)
		}
		affected, err := res.RowsAffected()
		return affected, errw(err)
	}

	destMeta := recordMetaOf(ctx, cols)
	return driver.NewStmtExecer(stmt, mungeFunc(destTbl, destMeta), execFn, destMeta), nil
}

// readDestCols returns the columns of tbl that names mean: see resolveDestCols.
func readDestCols(ctx context.Context, db sqlz.DB, tbl string, names []string) ([]*bigquery.FieldSchema, error) {
	if len(names) == 0 {
		return nil, errz.Errorf("bigquery: no columns to write to table {%s}", tbl)
	}
	var md *bigquery.TableMetadata
	err := withConnector(ctx, db, func(c *connector) (err error) {
		if err = requireDataset(c); err != nil {
			return err
		}
		md, err = c.tableMD(ctx, c.dataset().Table(tbl), bigquery.WithMetadataView(bigquery.BasicMetadataView))
		return errw(err)
	})
	if err != nil {
		return nil, err
	}
	return resolveDestCols(md.Schema, names)
}

// colNames returns the names of cols.
func colNames(cols []*bigquery.FieldSchema) []string {
	names := make([]string, len(cols))
	for i, f := range cols {
		names[i] = f.Name
	}
	return names
}

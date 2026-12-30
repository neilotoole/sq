package bigquery

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"cloud.google.com/go/bigquery"
	"golang.org/x/sync/errgroup"
	bq "google.golang.org/api/bigquery/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// Everything in this file uses the metadata API, which is free. The equivalent
// INFORMATION_SCHEMA queries bill at least 10 MiB each.

// pageSize is the number of tables or datasets to ask for in each page of a
// list. BigQuery's default is 50.
const pageSize = 1000

// sourceMetadata returns the metadata of src. If noSchema is true, the tables
// aren't loaded. The version fields are empty, since BigQuery has no version.
func sourceMetadata(ctx context.Context, c *connector, src *source.Source, noSchema bool) (*metadata.Source, error) {
	md := &metadata.Source{
		Handle:    src.Handle,
		Location:  src.Location,
		Driver:    src.Type(),
		DBDriver:  Type,
		DBProduct: productName,
		Name:      c.cfg.Project,
		FQName:    c.cfg.Project,
		Catalog:   c.cfg.Project,
		Schema:    c.cfg.Dataset,
	}
	if md.Schema != "" {
		md.FQName += "." + md.Schema
	}

	if noSchema {
		if md.Schema == "" {
			return md, nil
		}
		if _, err := quick(ctx, c.waits, c.dataset().Metadata); err != nil {
			return nil, datasetErr(md.Schema, err)
		}
		return md, nil
	}

	if err := requireDataset(c); err != nil {
		return nil, err
	}
	listed, err := listTables(ctx, c, md.Schema)
	if err != nil {
		return nil, err
	}
	progress.Incr(ctx, 1)

	tbls := make([]*metadata.Table, len(listed))
	g, gCtx := errgroup.WithContext(ctx)
	// A limit of zero would block forever.
	g.SetLimit(max(tuning.OptErrgroupLimit.Get(src.Options), 1))
	for i, tbl := range listed {
		g.Go(func() error {
			tblMD, tblErr := tableMetadata(gCtx, c, tbl.name)
			if errz.Has[*driver.NotExistError](tblErr) {
				lg.FromContext(ctx).Warn("Table deleted while reading metadata", lga.Table, tbl.name)
				return nil
			}
			tbls[i] = tblMD
			progress.Incr(gCtx, 1)
			return tblErr
		})
	}
	if err = g.Wait(); err != nil {
		return nil, err
	}

	if slices.Contains(tbls, nil) {
		// If the dataset was deleted, so were its tables.
		if _, err = quick(ctx, c.waits, c.dataset().Metadata); err != nil {
			return nil, datasetErr(md.Schema, err)
		}
	}

	md.Tables = slices.DeleteFunc(tbls, func(tbl *metadata.Table) bool { return tbl == nil })
	md.RecomputeTableCounts()
	metadata.LinkForeignKeys(lg.FromContext(ctx), md)
	return md, nil
}

// tableMetadata returns the metadata of the table or view tbl in the source's
// dataset. Incoming foreign keys aren't included.
//
// If tbl doesn't exist, the NotExistError's Name is empty, because it could be
// the dataset that's missing.
func tableMetadata(ctx context.Context, c *connector, tbl string) (*metadata.Table, error) {
	if err := requireDataset(c); err != nil {
		return nil, err
	}
	bqTbl := c.dataset().Table(tbl)
	bqMD, err := c.tableMD(ctx, bqTbl)
	if err != nil {
		return nil, errw(err)
	}

	md := &metadata.Table{
		Name:           tbl,
		FQName:         bqTbl.ProjectID + "." + bqTbl.DatasetID + "." + tbl,
		TableType:      canonicalTableType(bqMD.Type),
		DBTableType:    string(bqMD.Type),
		ViewDefinition: bqMD.ViewQuery,
		RowCount:       -1,
		Comment:        bqMD.Description,
		Columns:        make([]*metadata.Column, len(bqMD.Schema)),
	}
	if bqMD.MaterializedView != nil {
		md.ViewDefinition = bqMD.MaterializedView.Query
	}
	if bqMD.Type == bigquery.RegularTable || bqMD.Type == bigquery.Snapshot {
		// For the other types, BigQuery reports zero, or what a materialized view
		// held when it was last refreshed. Neither value includes rows that were
		// streamed in very recently.
		md.RowCount = int64(bqMD.NumRows) //nolint:gosec // No table has 2^63 rows.
		md.Size = &bqMD.NumBytes
	}

	for i, f := range bqMD.Schema {
		md.Columns[i] = columnMetadata(ctx, f, i+1)
	}
	if bqMD.TableConstraints != nil {
		if pk := bqMD.TableConstraints.PrimaryKey; pk != nil {
			for _, name := range pk.Columns {
				if col := md.Column(decodeName(name)); col != nil {
					col.PrimaryKey = true
				}
			}
		}
		// BigQuery doesn't allow a foreign key to its own table, so any incoming
		// keys are in other tables, and finding them would mean reading them all.
		md.FK = metadata.NewFKGroup(foreignKeys(bqTbl, bqMD.TableConstraints.ForeignKeys), nil)
	}
	return md, nil
}

// columnMetadata returns the metadata of the column f, at the given position,
// which counts from 1.
func columnMetadata(ctx context.Context, f *bigquery.FieldSchema, position int) *metadata.Column {
	col := &metadata.Column{
		Name:         decodeName(f.Name),
		Position:     int64(position),
		ColumnType:   typeName(f),
		Kind:         kindOf(ctx, f),
		Nullable:     !f.Required && !f.Repeated, // An ARRAY column stores NULL as an empty array.
		DefaultValue: f.DefaultValueExpression,
		Comment:      f.Description,
		Collation:    f.Collation,
	}
	col.BaseType = col.ColumnType
	if i := strings.IndexAny(col.BaseType, "(<"); i >= 0 {
		col.BaseType = col.BaseType[:i]
	}

	// The parameters of an ARRAY's type belong to its elements.
	switch {
	case f.Repeated:
	case f.MaxLength > 0:
		col.TypeParams = &sqlz.TypeParams{Length: &f.MaxLength}
	case f.Precision > 0:
		col.TypeParams = &sqlz.TypeParams{Precision: &f.Precision, Scale: &f.Scale}
	}
	return col
}

// foreignKeys returns the foreign keys fks of tbl. A referenced table's project
// and dataset are set only if they aren't those of tbl.
func foreignKeys(tbl *bigquery.Table, fks []*bigquery.ForeignKey) []*metadata.ForeignKey {
	mds := make([]*metadata.ForeignKey, len(fks))
	for i, fk := range fks {
		ref := fk.ReferencedTable
		md := &metadata.ForeignKey{Name: fk.Name, Table: tbl.TableID, RefTable: ref.TableID}
		if ref.ProjectID != tbl.ProjectID {
			md.RefCatalog = ref.ProjectID
		}
		if ref.ProjectID != tbl.ProjectID || ref.DatasetID != tbl.DatasetID {
			md.RefSchema = ref.DatasetID
		}
		for _, cols := range fk.ColumnReferences {
			md.Columns = append(md.Columns, decodeName(cols.ReferencingColumn))
			md.RefColumns = append(md.RefColumns, decodeName(cols.ReferencedColumn))
		}
		mds[i] = md
	}
	return mds
}

// canonicalTableType returns the sqlz.TableType* value for typ. A snapshot or
// an external table is a table.
func canonicalTableType(typ bigquery.TableType) string {
	switch typ { //nolint:exhaustive
	case bigquery.ViewTable:
		return sqlz.TableTypeView
	case bigquery.MaterializedView:
		return sqlz.TableTypeMaterializedView
	default:
		return sqlz.TableTypeTable
	}
}

// listedTable is a table or view in a dataset's list of tables.
type listedTable struct {
	name string
	typ  bigquery.TableType
}

// listTables returns the tables and views of dataset, which is in the source's
// project, sorted by name. Google's client isn't used, since its list leaves
// out the types.
func listTables(ctx context.Context, c *connector, dataset string) ([]listedTable, error) {
	var tbls []listedTable
	call := c.rest.Tables.List(c.cfg.Project, dataset).
		MaxResults(pageSize).
		Fields("nextPageToken", "tables(tableReference/tableId,type)")
	for {
		page, err := quickRead(ctx, c.waits, func(ctx context.Context) (*bq.TableList, error) {
			return call.Context(ctx).Do()
		})
		if err != nil {
			return nil, datasetErr(dataset, err)
		}
		for _, tbl := range page.Tables {
			tbls = append(tbls, listedTable{name: tbl.TableReference.TableId, typ: bigquery.TableType(tbl.Type)})
		}
		if page.NextPageToken == "" {
			break
		}
		call.PageToken(page.NextPageToken)
	}
	slices.SortFunc(tbls, func(a, b listedTable) int { return strings.Compare(a.name, b.name) })
	return tbls, nil
}

// listDatasets returns the names of the datasets in the source's project,
// sorted. Hidden datasets, such as those that hold query results, are left out.
func listDatasets(ctx context.Context, c *connector) ([]string, error) {
	names := []string{}
	call := c.rest.Datasets.List(c.cfg.Project).
		MaxResults(pageSize).
		Fields("nextPageToken", "datasets(datasetReference/datasetId)")
	for {
		page, err := quickRead(ctx, c.waits, func(ctx context.Context) (*bq.DatasetList, error) {
			return call.Context(ctx).Do()
		})
		if err != nil {
			return nil, errw(err)
		}
		for _, ds := range page.Datasets {
			names = append(names, ds.DatasetReference.DatasetId)
		}
		if page.NextPageToken == "" {
			break
		}
		call.PageToken(page.NextPageToken)
	}
	slices.Sort(names)
	return names, nil
}

// requireDataset returns an error if the source has no dataset. That's so if its
// catalog is overridden without a schema: see configFor.
func requireDataset(c *connector) error {
	if c.cfg.Dataset == "" {
		return errz.Errorf("bigquery: no dataset is selected in project {%s}", c.cfg.Project)
	}
	return nil
}

// datasetErr returns the error for err, a failure to read dataset or to list its
// tables.
func datasetErr(dataset string, err error) error {
	if httpCode(err) == http.StatusNotFound {
		// The text is that of the check of --src.schema.
		return driver.NewNotExistError(errz.Errorf("schema {%s} doesn't exist or not referenceable", dataset), "")
	}
	return errw(err)
}

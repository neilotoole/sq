package databricks

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// getSourceMetadata returns metadata for src. If noSchema is true, the
// tables aren't loaded. Source inspect doesn't load CHECK constraints: they
// cost a statement per table (see getTableMetadata).
func getSourceMetadata(ctx context.Context, src *source.Source, db sqlz.DB, noSchema bool,
) (*metadata.Source, error) {
	sess, err := getSession(ctx, db)
	if err != nil {
		return nil, err
	}
	progress.Incr(ctx, 1)

	md := &metadata.Source{
		Handle:   src.Handle,
		Location: src.RedactedLocation(),
		Driver:   src.Type,
		DBDriver: Type,
		Catalog:  sess.catalog,
		Schema:   sess.schema,
		Name:     sess.catalog,
		FQName:   sess.catalog + "." + sess.schema,
		User:     sess.user,
	}
	md.DBProduct, md.DBVersion, md.DBSemver = versionFields(sess.version)

	// Check the schema while loading the properties, to save a round trip.
	g, gCtx := errgroup.WithContext(ctx)
	g.Go(func() error { return checkSchemaExists(gCtx, db, sess.catalog, sess.schema) })
	g.Go(func() (err error) {
		md.DBProperties, err = getDBProperties(gCtx, db)
		return err
	})
	if err = g.Wait(); err != nil {
		return nil, err
	}

	if noSchema {
		return md, nil
	}

	if md.Tables, err = loadTables(ctx, db, sess, ""); err != nil {
		return nil, err
	}

	md.RecomputeTableCounts()
	metadata.LinkForeignKeys(lg.FromContext(ctx), md)
	return md, nil
}

// getTableMetadata returns metadata for the table tblName in the current
// schema. The name is matched in lower case, the case in which Databricks
// stores table names. Unlike source inspect, it loads the table's CHECK
// constraints, and its incoming foreign keys.
//
// If the table isn't found, the NotExistError's Name is empty: the lookup
// reads Unity Catalog's information_schema, which can miss a relation that a
// query finds, such as a temporary view, so not found isn't authoritative for
// the name.
func getTableMetadata(ctx context.Context, db sqlz.DB, tblName string) (*metadata.Table, error) {
	sess, err := getSession(ctx, db)
	if err != nil {
		return nil, err
	}
	progress.Incr(ctx, 1)

	tbls, err := loadTables(ctx, db, sess, strings.ToLower(tblName))
	if err != nil {
		return nil, err
	}
	if len(tbls) == 0 {
		return nil, driver.NewNotExistError(errz.Errorf("table {%s} doesn't exist", tblName), "")
	}
	return tbls[0], nil
}

// checkSchemaExists returns a driver.NotExistError if schema schma doesn't
// exist in catalog. A session opens even if its location's schema doesn't
// exist, and information_schema then reports the schema as empty, so source
// inspect checks it.
func checkSchemaExists(ctx context.Context, db sqlz.DB, catalog, schma string) error {
	if schma == "" {
		return nil
	}
	name := stringz.BacktickQuote(schma)
	if catalog != "" {
		name = stringz.BacktickQuote(catalog) + "." + name
	}
	_, err := queryPairs(ctx, db, "DESCRIBE SCHEMA "+name)
	if hasSQLState(err, sqlStateSchemaNotFound) {
		return driver.NewNotExistError(errz.Errorf("schema {%s} doesn't exist or not referenceable", schma), "")
	}
	return err
}

// session holds facts about the current session.
type session struct {
	catalog string
	schema  string
	user    string
	version string
}

// getSession returns the current session's catalog, schema, user and warehouse
// version.
func getSession(ctx context.Context, db sqlz.DB) (*session, error) {
	const query = `SELECT current_catalog(), current_schema(), current_user(), current_version().dbsql_version`
	sess := &session{}
	var ver sql.NullString
	if err := db.QueryRowContext(ctx, query).Scan(&sess.catalog, &sess.schema, &sess.user, &ver); err != nil {
		return nil, errw(err)
	}
	sess.version = ver.String
	return sess, nil
}

// tableRow is a row of information_schema.tables: a table, and its
// data_source_format, such as "DELTA".
type tableRow struct {
	tbl    *metadata.Table
	format string
}

// tableFilter restricts the information_schema queries of loadTables to one
// table. Its zero value doesn't restrict them.
type tableFilter struct {
	// name is the table name, or empty for every table of the current
	// schema.
	name string
}

// where returns the clause that restricts a query on col to the table, with
// its args, or empty if f doesn't restrict.
func (f tableFilter) where(col string) (clause string, args []any) {
	if f.name == "" {
		return "", nil
	}
	return " AND " + col + " = ?", []any{f.name}
}

// loadTables returns the tables and views of the current schema, or just the
// table tblName if it's non-empty, with their columns, keys and row counts.
// The information_schema loaders run concurrently. Each table's row count is
// set as by setRowCounts.
//
// For source inspect (tblName empty), each table's outgoing foreign keys are
// set, and the caller links them (see metadata.LinkForeignKeys). For a single
// table, its incoming foreign keys and its CHECK constraints are set too.
func loadTables(ctx context.Context, db sqlz.DB, sess *session, tblName string) ([]*metadata.Table, error) {
	filter := tableFilter{name: tblName}

	var (
		rows   []tableRow
		cols   map[string][]*metadata.Column
		pks    map[string][]string
		ucs    []*metadata.UniqueConstraint
		fks    []*metadata.ForeignKey
		checks []*metadata.CheckConstraint
	)

	g, gCtx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var err error
		if rows, err = getTableRows(gCtx, db, sess, filter); err != nil {
			return err
		}
		progress.Incr(gCtx, 1)

		countable := countableTables(rows)
		if tblName != "" && len(countable) == 1 {
			if checks, err = getCheckConstraints(gCtx, db, countable[0].Name); err != nil {
				return err
			}
		}
		return setRowCounts(gCtx, db, countable)
	})
	g.Go(func() error {
		var err error
		cols, err = getColumns(gCtx, db, filter)
		progress.Incr(gCtx, 1)
		return err
	})
	g.Go(func() error {
		var err error
		pks, ucs, err = getKeys(gCtx, db, filter)
		progress.Incr(gCtx, 1)
		return err
	})
	g.Go(func() error {
		var err error
		fks, err = getForeignKeys(gCtx, db, sess, filter)
		progress.Incr(gCtx, 1)
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}

	log := lg.FromContext(ctx)
	tbls := make([]*metadata.Table, len(rows))
	for i, row := range rows {
		tbl := row.tbl
		tbls[i] = tbl
		if got := cols[tbl.Name]; got != nil {
			tbl.Columns = got
		}
		for _, colName := range pks[tbl.Name] {
			if col := tbl.Column(colName); col != nil {
				col.PrimaryKey = true
			}
		}
	}
	metadata.AssignUniqueConstraints(log, tbls, ucs)

	if tblName == "" {
		metadata.AssignForeignKeys(log, tbls, fks)
		return tbls, nil
	}

	if len(tbls) == 1 {
		tbl := tbls[0]
		var outgoing, incoming []*metadata.ForeignKey
		for _, fk := range fks {
			if fk.Table == tbl.Name {
				outgoing = append(outgoing, fk)
			}
			if fk.RefTable == tbl.Name && fk.RefCatalog == "" && fk.RefSchema == "" {
				incoming = append(incoming, fk)
			}
		}
		tbl.FK = metadata.NewFKGroup(outgoing, incoming)
		tbl.CheckConstraints = checks
	}
	return tbls, nil
}

// getTableRows returns the rows of information_schema.tables for the current
// schema, restricted by filter, with each view's definition from
// information_schema.views. Each table's row count is -1, unknown.
func getTableRows(ctx context.Context, db sqlz.DB, sess *session, filter tableFilter) ([]tableRow, error) {
	where, args := filter.where("t.table_name")
	query := `SELECT t.table_name, t.table_type, t.data_source_format, t.comment, v.view_definition
FROM information_schema.tables t LEFT JOIN information_schema.views v
ON v.table_catalog = t.table_catalog AND v.table_schema = t.table_schema AND v.table_name = t.table_name
WHERE t.table_schema = current_schema()` + where + ` ORDER BY t.table_name`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	var tblRows []tableRow
	for rows.Next() {
		var name, dbType string
		var format, comment, viewDef sql.NullString
		if err = rows.Scan(&name, &dbType, &format, &comment, &viewDef); err != nil {
			return nil, errw(err)
		}
		tblRows = append(tblRows, tableRow{
			tbl: &metadata.Table{
				Name:           name,
				FQName:         sess.catalog + "." + sess.schema + "." + name,
				TableType:      canonicalTableType(dbType),
				DBTableType:    dbType,
				RowCount:       -1,
				Comment:        comment.String,
				ViewDefinition: viewDef.String,
				Columns:        []*metadata.Column{},
			},
			format: format.String,
		})
	}
	return tblRows, errw(rows.Err())
}

// canonicalTableType returns the sqlz.TableType* value for the
// information_schema table_type dbType.
func canonicalTableType(dbType string) string {
	switch strings.ToUpper(dbType) {
	case "VIEW":
		return sqlz.TableTypeView
	case "MATERIALIZED_VIEW":
		return sqlz.TableTypeMaterializedView
	default:
		// MANAGED, EXTERNAL, FOREIGN, STREAMING_TABLE and so on.
		return sqlz.TableTypeTable
	}
}

// getColumns returns the columns of the tables of the current schema,
// restricted by filter, by table name.
func getColumns(ctx context.Context, db sqlz.DB, filter tableFilter) (map[string][]*metadata.Column, error) {
	where, args := filter.where("table_name")
	query := `SELECT table_name, column_name, ordinal_position, full_data_type, is_nullable,
column_default, comment FROM information_schema.columns
WHERE table_schema = current_schema()` + where + ` ORDER BY table_name, ordinal_position`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	cols := map[string][]*metadata.Column{}
	for rows.Next() {
		var (
			tblName, colName, fullType, nullable string
			pos                                  int64
			dflt, comment                        sql.NullString
		)
		if err = rows.Scan(&tblName, &colName, &pos, &fullType, &nullable, &dflt, &comment); err != nil {
			return nil, errw(err)
		}

		baseType := columnBaseType(fullType)

		cols[tblName] = append(cols[tblName], &metadata.Column{
			Name: colName,
			// information_schema.columns.ordinal_position is 0-based.
			Position:     pos + 1,
			BaseType:     baseType,
			ColumnType:   fullType,
			TypeParams:   columnTypeParams(fullType),
			Kind:         kindFromDBTypeName(ctx, colName, fullType),
			Nullable:     strings.EqualFold(nullable, "YES"),
			DefaultValue: dflt.String,
			Comment:      comment.String,
		})
	}
	return cols, errw(rows.Err())
}

// getKeys returns the primary key columns, by table name, and the unique
// constraints of the tables of the current schema, restricted by filter.
func getKeys(ctx context.Context, db sqlz.DB, filter tableFilter,
) (pks map[string][]string, ucs []*metadata.UniqueConstraint, err error) {
	where, args := filter.where("tc.table_name")
	query := `SELECT tc.table_name, tc.constraint_name, tc.constraint_type, kcu.column_name
FROM information_schema.table_constraints tc
JOIN information_schema.key_column_usage kcu
  ON tc.constraint_catalog = kcu.constraint_catalog
  AND tc.constraint_schema = kcu.constraint_schema
  AND tc.constraint_name = kcu.constraint_name
WHERE tc.constraint_type IN ('PRIMARY KEY', 'UNIQUE') AND tc.table_schema = current_schema()` + where + `
ORDER BY tc.table_name, tc.constraint_name, kcu.ordinal_position`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	pks = map[string][]string{}
	var uc *metadata.UniqueConstraint
	for rows.Next() {
		var tblName, name, typ, colName string
		if err = rows.Scan(&tblName, &name, &typ, &colName); err != nil {
			return nil, nil, errw(err)
		}
		if typ == "PRIMARY KEY" {
			pks[tblName] = append(pks[tblName], colName)
			continue
		}
		if uc == nil || uc.Table != tblName || uc.Name != name {
			uc = &metadata.UniqueConstraint{Name: name, Table: tblName}
			ucs = append(ucs, uc)
		}
		uc.Columns = append(uc.Columns, colName)
	}
	return pks, ucs, errw(rows.Err())
}

// getForeignKeys returns the foreign keys declared on the tables of the
// current schema, restricted by filter. If filter names a table, the foreign
// keys that reference it, from tables of the current schema, are returned
// too. Each referencing column is joined to its referenced column on
// key_column_usage.position_in_unique_constraint. A referenced table's
// catalog and schema are set only if they differ from the session's.
func getForeignKeys(ctx context.Context, db sqlz.DB, sess *session, filter tableFilter,
) ([]*metadata.ForeignKey, error) {
	query := `SELECT fk.table_name, fk.constraint_name, fk.column_name,
  pk.table_catalog, pk.table_schema, pk.table_name, pk.column_name, rc.update_rule, rc.delete_rule
FROM information_schema.referential_constraints rc
JOIN information_schema.key_column_usage fk
  ON fk.constraint_catalog = rc.constraint_catalog
  AND fk.constraint_schema = rc.constraint_schema
  AND fk.constraint_name = rc.constraint_name
JOIN information_schema.key_column_usage pk
  ON pk.constraint_catalog = rc.unique_constraint_catalog
  AND pk.constraint_schema = rc.unique_constraint_schema
  AND pk.constraint_name = rc.unique_constraint_name
  AND pk.ordinal_position = fk.position_in_unique_constraint
WHERE fk.table_schema = current_schema()`
	var args []any
	if filter.name != "" {
		query += ` AND (fk.table_name = ? OR (pk.table_schema = current_schema() AND pk.table_name = ?))`
		args = []any{filter.name, filter.name}
	}
	query += ` ORDER BY fk.table_name, fk.constraint_name, fk.ordinal_position`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	var (
		fks []*metadata.ForeignKey
		fk  *metadata.ForeignKey
	)
	for rows.Next() {
		var tblName, name, colName, refCatalog, refSchema, refTbl, refCol string
		var onUpdate, onDelete sql.NullString
		if err = rows.Scan(&tblName, &name, &colName, &refCatalog, &refSchema, &refTbl, &refCol,
			&onUpdate, &onDelete); err != nil {
			return nil, errw(err)
		}
		if fk == nil || fk.Table != tblName || fk.Name != name {
			fk = &metadata.ForeignKey{
				Name:     name,
				Table:    tblName,
				RefTable: refTbl,
				OnUpdate: onUpdate.String,
				OnDelete: onDelete.String,
			}
			if refCatalog != sess.catalog {
				fk.RefCatalog = refCatalog
			}
			if refCatalog != sess.catalog || refSchema != sess.schema {
				fk.RefSchema = refSchema
			}
			fks = append(fks, fk)
		}
		fk.Columns = append(fk.Columns, colName)
		fk.RefColumns = append(fk.RefColumns, refCol)
	}
	return fks, errw(rows.Err())
}

// checkConstraintPrefix is the prefix of the table property that holds a
// Delta table's CHECK constraint: the property "delta.constraints.c" holds
// the expression of constraint c.
const checkConstraintPrefix = "delta.constraints."

// getCheckConstraints returns the CHECK constraints of the Delta table
// tblName, from its table properties, since information_schema doesn't
// list them.
func getCheckConstraints(ctx context.Context, db sqlz.DB, tblName string) ([]*metadata.CheckConstraint, error) {
	props, err := queryPairs(ctx, db, "SHOW TBLPROPERTIES "+stringz.BacktickQuote(tblName))
	if err != nil {
		return nil, err
	}
	return checksFromTblProperties(tblName, props), nil
}

// checksFromTblProperties returns the CHECK constraints of the table tblName
// held in its table properties props, sorted by name, or nil if there are
// none.
func checksFromTblProperties(tblName string, props [][2]string) []*metadata.CheckConstraint {
	var checks []*metadata.CheckConstraint
	for _, prop := range props {
		name, ok := strings.CutPrefix(prop[0], checkConstraintPrefix)
		if !ok || name == "" {
			continue
		}
		checks = append(checks, &metadata.CheckConstraint{Name: name, Table: tblName, Clause: prop[1]})
	}
	slices.SortFunc(checks, func(a, b *metadata.CheckConstraint) int { return strings.Compare(a.Name, b.Name) })
	return checks
}

// countableTables returns the tables of rows whose rows are counted: Delta
// tables. Views, materialized views included, and tables in other formats
// aren't counted, since counting them could be costly. Their row count
// stays -1, unknown.
func countableTables(rows []tableRow) []*metadata.Table {
	var tbls []*metadata.Table
	for _, row := range rows {
		if row.tbl.TableType == sqlz.TableTypeTable && strings.EqualFold(row.format, "DELTA") {
			tbls = append(tbls, row.tbl)
		}
	}
	return tbls
}

// maxFallbackCounts is the most tables that setRowCounts counts one at a
// time, if counting them in one statement fails.
const maxFallbackCounts = 20

// setRowCounts sets the row count of each of tbls, as by countRows, in one
// statement, or table by table if that fails.
func setRowCounts(ctx context.Context, db sqlz.DB, tbls []*metadata.Table) error {
	return countRows(ctx, tbls,
		func(ctx context.Context, tbls []*metadata.Table) (map[int]int64, error) {
			return countBatch(ctx, db, tbls)
		},
		func(ctx context.Context, tbl *metadata.Table) (int64, error) {
			var n int64
			query := "SELECT count(*) FROM " + stringz.BacktickQuote(tbl.Name)
			if err := db.QueryRowContext(ctx, query).Scan(&n); err != nil {
				return 0, errw(err)
			}
			return n, nil
		})
}

// countRows sets the row count of each of tbls. It counts them with batch,
// which returns each count by its table's index in tbls. If batch fails, it
// counts the first maxFallbackCounts tables one at a time with one, stopping
// if ctx is done. A table whose count fails, or that isn't counted, keeps its
// row count, which is -1, unknown. An error is returned only if ctx is done.
func countRows(ctx context.Context, tbls []*metadata.Table,
	batch func(context.Context, []*metadata.Table) (map[int]int64, error),
	one func(context.Context, *metadata.Table) (int64, error),
) error {
	if len(tbls) == 0 {
		return nil
	}

	counts, err := batch(ctx, tbls)
	if err == nil {
		for i, n := range counts {
			if i >= 0 && i < len(tbls) {
				tbls[i].RowCount = n
			}
		}
		return nil
	}
	if ctx.Err() != nil {
		return errz.Err(context.Cause(ctx))
	}

	log := lg.FromContext(ctx)
	if len(tbls) == 1 {
		// The batch was the table's own count.
		log.Warn("Databricks: count rows failed; row count is unknown", lga.Table, tbls[0].Name, lga.Err, err)
		return nil
	}

	log.Warn("Databricks: count rows of tables in one statement failed; counting them one at a time",
		lga.Count, min(len(tbls), maxFallbackCounts), lga.Err, err)
	for _, tbl := range tbls[:min(len(tbls), maxFallbackCounts)] {
		select {
		case <-ctx.Done():
			return errz.Err(context.Cause(ctx))
		default:
		}

		n, oneErr := one(ctx, tbl)
		if oneErr != nil {
			if ctx.Err() != nil {
				return errz.Err(context.Cause(ctx))
			}
			log.Warn("Databricks: count rows failed; row count is unknown", lga.Table, tbl.Name, lga.Err, oneErr)
			continue
		}
		tbl.RowCount = n
	}
	return nil
}

// countBatch counts the rows of each of tbls in one statement, a UNION ALL
// of one count per table, and returns each count by the table's index in
// tbls.
func countBatch(ctx context.Context, db sqlz.DB, tbls []*metadata.Table) (map[int]int64, error) {
	parts := make([]string, len(tbls))
	for i, tbl := range tbls {
		parts[i] = "SELECT " + strconv.Itoa(i) + " AS i, count(*) AS n FROM " + stringz.BacktickQuote(tbl.Name)
	}

	rows, err := db.QueryContext(ctx, strings.Join(parts, " UNION ALL "))
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	counts := make(map[int]int64, len(tbls))
	for rows.Next() {
		var i, n int64
		if err = rows.Scan(&i, &n); err != nil {
			return nil, errw(err)
		}
		counts[int(i)] = n
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return counts, nil
}

// dbPropertyKeys are the session settings that DBProperties reports: the
// documented settings that a location can set. Other settings aren't
// reported, since a location's unknown parameters become session settings.
var dbPropertyKeys = []string{
	"ansi_mode", "enable_photon", "statement_timeout", "use_cached_result", "timezone", "query_tags",
}

// getDBProperties returns the session settings named by dbPropertyKeys, and
// the Spark version as "version". The settings come from the output of
// "SET", which lists the settings that have values but not the time zone,
// and of "SET -v", which lists the time zone.
func getDBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	var settings [][2]string
	for _, query := range []string{"SET", "SET -v"} {
		pairs, err := queryPairs(ctx, db, query)
		if err != nil {
			return nil, err
		}
		settings = append(settings, pairs...)
	}

	props := filterDBProperties(settings)
	ver, err := queryString(ctx, db, `SELECT version()`)
	if err != nil {
		return nil, err
	}
	props["version"] = ver
	return props, nil
}

// filterDBProperties returns the settings whose keys, in lower case, are in
// dbPropertyKeys, keyed in lower case. If a key appears more than once, the
// first value is used.
func filterDBProperties(settings [][2]string) map[string]any {
	props := map[string]any{}
	for _, kv := range settings {
		key := strings.ToLower(kv[0])
		if _, ok := props[key]; ok || !slices.Contains(dbPropertyKeys, key) {
			continue
		}
		props[key] = kv[1]
	}
	return props
}

// queryPairs runs query, whose result's first two columns are strings, such
// as "SET" or "SHOW TBLPROPERTIES", and returns those columns of each row.
func queryPairs(ctx context.Context, db sqlz.DB, query string) ([][2]string, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	cols, err := rows.Columns()
	if err != nil {
		return nil, errw(err)
	}
	if len(cols) < 2 {
		return nil, errz.Errorf("databricks: %s: expected at least 2 result columns, got %d", statementKind(query), len(cols))
	}

	vals := make([]sql.NullString, len(cols))
	dests := make([]any, len(cols))
	for i := range vals {
		dests[i] = &vals[i]
	}

	var pairs [][2]string
	for rows.Next() {
		if err = rows.Scan(dests...); err != nil {
			return nil, errw(err)
		}
		pairs = append(pairs, [2]string{vals[0].String, vals[1].String})
	}
	return pairs, errw(rows.Err())
}

// queryShowNames runs the SHOW statement query, and returns the values of its
// result's column nameCol, sorted. Temporary objects, whose isTemporary
// column is true, are skipped.
func queryShowNames(ctx context.Context, db sqlz.DB, query, nameCol string) ([]string, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	cols, err := rows.Columns()
	if err != nil {
		return nil, errw(err)
	}
	nameIdx, tempIdx := slices.Index(cols, nameCol), slices.Index(cols, "isTemporary")
	if nameIdx < 0 {
		return nil, errz.Errorf("databricks: %s: no result column {%s}", statementKind(query), nameCol)
	}

	vals := make([]sql.NullString, len(cols))
	dests := make([]any, len(cols))
	for i := range vals {
		dests[i] = &vals[i]
	}

	names := []string{}
	for rows.Next() {
		if err = rows.Scan(dests...); err != nil {
			return nil, errw(err)
		}
		if tempIdx >= 0 && vals[tempIdx].String == "true" {
			continue
		}
		names = append(names, vals[nameIdx].String)
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	slices.Sort(names)
	return names, nil
}

// getDBSemver returns the warehouse version as a semver, such as
// "v2026.48.0" for dbsql_version "2026.48".
func getDBSemver(ctx context.Context, db sqlz.DB) (string, error) {
	ver, err := queryString(ctx, db, `SELECT current_version().dbsql_version`)
	if err != nil {
		return "", err
	}
	return semverFromVersion(ver)
}

// versionFields returns the DBProduct, DBVersion and DBSemver fields of source
// metadata for the dbsql_version ver. An all-purpose cluster has no
// dbsql_version, so ver is empty there: the product is then "Databricks", and
// the version and semver are left empty, as unknown.
func versionFields(ver string) (product, dbVersion, semver string) {
	if ver == "" {
		return productName, "", ""
	}
	semver, _ = semverFromVersion(ver)
	return productName + " " + ver, ver, semver
}

// semverFromVersion returns the semver for the dbsql_version ver, such as
// "v2026.48.0" for "2026.48".
func semverFromVersion(ver string) (string, error) {
	if ver == "" {
		return "", errz.New("databricks: empty dbsql_version")
	}
	if strings.Count(ver, ".") < 2 {
		ver += ".0"
	}
	return "v" + ver, nil
}

// kindFromDBTypeName returns the kind for the Databricks type dbTypeName,
// such as "varchar(45)", "array<string>" or "string collate UTF8_LCASE".
// Matching is case-insensitive, and type parameters, type arguments and
// collation are ignored. Any type that starts with "INTERVAL" is an
// interval: information_schema reports, for example, "interval day to
// second", and the driver "INTERVAL_DAY_TIME" or "INTERVAL_YEAR_MONTH". An
// unknown type logs a warning and returns kind.Unknown.
func kindFromDBTypeName(ctx context.Context, colName, dbTypeName string) kind.Kind {
	base := baseTypeName(dbTypeName)
	if strings.HasPrefix(base, "INTERVAL") {
		base = "INTERVAL"
	}

	switch base {
	case "TINYINT", "BYTE", "SMALLINT", "SHORT", "INT", "INTEGER", "BIGINT", "LONG":
		return kind.Int
	case "FLOAT", "REAL", "DOUBLE":
		return kind.Float
	case "DECIMAL", "DEC", "NUMERIC":
		return kind.Decimal
	case "STRING", "VARCHAR", "CHAR":
		return kind.Text
	case "BOOLEAN":
		return kind.Bool
	case "DATE":
		return kind.Date
	case "TIME":
		// The driver returns a TIME value as a time.Time on 0001-01-01, in
		// UTC.
		return kind.Time
	case "TIMESTAMP", "TIMESTAMP_LTZ", "TIMESTAMP_NTZ":
		return kind.Datetime
	case "BINARY":
		return kind.Bytes
	case "ARRAY", "MAP", "STRUCT", "VARIANT", "INTERVAL", "VOID", "NULL":
		// The driver returns complex types as JSON text, and intervals as
		// text.
		return kind.Text
	case "GEOMETRY", "GEOGRAPHY":
		// The driver returns a geospatial value as WKT or EWKT text, and
		// reports the type with its SRID, such as "GEOMETRY(4326)".
		return kind.Text
	default:
		lg.FromContext(ctx).Warn("Unknown Databricks column type: using kind.Unknown",
			lga.Col, colName, lga.DBType, dbTypeName)
		return kind.Unknown
	}
}

// setScanType sets ctd's scan type for knd. Every scan type is nullable,
// because the driver doesn't report column nullability.
func setScanType(ctd *record.ColumnTypeData, knd kind.Kind) {
	switch knd {
	case kind.Int:
		ctd.ScanType = sqlz.RTypeNullInt64
	case kind.Float:
		ctd.ScanType = sqlz.RTypeNullFloat64
	case kind.Decimal:
		// The driver returns DECIMAL as an exact string.
		ctd.ScanType = sqlz.RTypeNullDecimal
	case kind.Bool:
		ctd.ScanType = sqlz.RTypeNullBool
	case kind.Date, kind.Datetime, kind.Time:
		ctd.ScanType = sqlz.RTypeNullTime
	case kind.Bytes:
		ctd.ScanType = sqlz.RTypeBytes
	case kind.Text, kind.UUID, kind.Unknown, kind.Null:
		ctd.ScanType = sqlz.RTypeNullString
	default:
		ctd.ScanType = sqlz.RTypeNullString
	}
}

// recordMetaFromColumnTypes returns record.Meta for colTypes.
func recordMetaFromColumnTypes(ctx context.Context, colTypes []*sql.ColumnType) (record.Meta, error) {
	ctds := make([]*record.ColumnTypeData, len(colTypes))
	ogColNames := make([]string, len(colTypes))
	for i, colType := range colTypes {
		knd := kindFromDBTypeName(ctx, colType.Name(), colType.DatabaseTypeName())
		ctd := record.NewColumnTypeData(colType, knd)
		ctd.Nullable, ctd.HasNullable = true, true
		setScanType(ctd, knd)
		ctds[i] = ctd
		ogColNames[i] = ctd.Name
	}

	mungedColNames, err := driver.MungeResultColNames(ctx, ogColNames)
	if err != nil {
		return nil, err
	}

	recMeta := make(record.Meta, len(colTypes))
	for i := range ctds {
		recMeta[i] = record.NewFieldMeta(ctds[i], mungedColNames[i])
	}
	return recMeta, nil
}

// getNewRecordFunc returns a NewRecordFunc that, after
// driver.NewRecordFromScanRow, sets each kind.Date value to UTC midnight of
// its date (see mungeDate). Any value that NewRecordFromScanRow skips is an
// error.
func getNewRecordFunc(recMeta record.Meta) driver.NewRecordFunc {
	return func(row []any) (record.Record, error) {
		rec, skipped := driver.NewRecordFromScanRow(recMeta, row, nil)
		if len(skipped) > 0 {
			i := skipped[0]
			return nil, errz.Errorf("databricks: column %d {%s}: unhandled value type {%T} with kind {%s}",
				i, recMeta[i].Name(), rec[i], recMeta[i].Kind())
		}

		for i := range rec {
			if recMeta[i].Kind() != kind.Date {
				continue
			}
			if t, ok := rec[i].(time.Time); ok {
				rec[i] = mungeDate(t)
			}
		}
		return rec, nil
	}
}

// mungeDate returns UTC midnight of the date of the DATE value t. The driver
// returns a DATE in the location's time zone: on its Arrow path, the default,
// as the instant of UTC midnight of the date; on its legacy path, as local
// midnight of the date. So if t is exactly UTC midnight, its UTC date is
// used; otherwise its own date is.
//
// Where local midnight doesn't exist, Go resolves the missing time either
// forward, to a time on the date, such as 01:00 in Asia/Tehran on
// 2022-03-22, or back, to a time the day before, such as 23:00 in
// America/Sao_Paulo on 2018-11-04, or 00:00 for 2011-12-30 in Pacific/Apia,
// a day that the zone skipped. Forward, mungeDate returns the date. Back, it
// returns the day before, unless the resolved time happens to be UTC
// midnight, as in Atlantic/Azores, where its UTC date is the date. sq
// doesn't disable Arrow results, so it reaches the legacy path only if the
// server returns non-Arrow results.
func mungeDate(t time.Time) time.Time {
	if u := t.UTC(); u.Hour() == 0 && u.Minute() == 0 && u.Second() == 0 && u.Nanosecond() == 0 {
		return u
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// statementKind returns the kind of the statement query, for an error
// message that mustn't echo the whole statement: the first two words of a
// SHOW statement, such as "SHOW TABLES", or else the first word, in upper
// case.
func statementKind(query string) string {
	words := strings.Fields(strings.ToUpper(query))
	switch {
	case len(words) == 0:
		return ""
	case words[0] == "SHOW" && len(words) > 1:
		return words[0] + " " + words[1]
	default:
		return words[0]
	}
}

// columnBaseType returns the base type of the information_schema
// full_data_type fullType, in its own case, without type parameters, type
// arguments or collation. For example, it returns "varchar" for
// "varchar(45)", and "string" for "string collate UTF8_LCASE".
func columnBaseType(fullType string) string {
	if i := strings.IndexAny(fullType, "(<"); i >= 0 {
		fullType = fullType[:i]
	}
	return stripCollation(fullType)
}

// columnTypeParams returns the type parameters of the information_schema
// full_data_type fullType: the length of a varchar or char, the precision and
// scale of a decimal, and the fractional-second digits of a time. It returns
// nil for a type without parameters, and for a complex type such as
// "array<decimal(5,2)>", whose parameters belong to an element and not to the
// array. A geospatial type's SRID, as in "geometry(4326)", isn't a type
// parameter, so it stays in column_type only.
//
// Unity Catalog reserves information_schema.columns.character_maximum_length
// and returns no length in it, so the parameters are read from
// full_data_type, as the catalog spells it.
func columnTypeParams(fullType string) *sqlz.TypeParams {
	if strings.ContainsRune(fullType, '<') {
		// A complex type. Its element types, struct field names and nested
		// collation clauses aren't parsed.
		return nil
	}
	typ := stripCollation(fullType)
	open := strings.IndexByte(typ, '(')
	if open < 0 || !strings.HasSuffix(typ, ")") {
		return nil
	}

	args := strings.Split(typ[open+1:len(typ)-1], ",")
	nums := make([]int64, len(args))
	for i, arg := range args {
		n, err := strconv.ParseInt(strings.TrimSpace(arg), 10, 64)
		if err != nil {
			return nil
		}
		nums[i] = n
	}

	switch strings.ToUpper(strings.TrimSpace(typ[:open])) {
	case "VARCHAR", "CHAR":
		if len(nums) == 1 {
			return &sqlz.TypeParams{Length: &nums[0]}
		}
	case "DECIMAL", "DEC", "NUMERIC":
		switch len(nums) {
		case 1:
			return &sqlz.TypeParams{Precision: &nums[0]}
		case 2:
			return &sqlz.TypeParams{Precision: &nums[0], Scale: &nums[1]}
		}
	case "TIME":
		if len(nums) == 1 {
			return &sqlz.TypeParams{DatetimePrecision: &nums[0]}
		}
	}
	return nil
}

// collateClause starts the collation clause of a STRING type, such as
// "string collate UTF8_LCASE", which DESCRIBE TABLE and
// information_schema report for a non-default collation.
const collateClause = " COLLATE "

// stripCollation returns the Databricks type typ without its collation
// clause, if any, matched case-insensitively. The clause is matched in typ
// itself, not in an upper-cased copy, since upper-casing can change the byte
// length of non-ASCII text, and so the clause's offset.
func stripCollation(typ string) string {
	for i := 0; i+len(collateClause) <= len(typ); i++ {
		if strings.EqualFold(typ[i:i+len(collateClause)], collateClause) {
			return strings.TrimSpace(typ[:i])
		}
	}
	return typ
}

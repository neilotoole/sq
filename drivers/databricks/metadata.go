package databricks

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// getSourceMetadata returns metadata for src. If noSchema is true, the
// tables aren't loaded.
func getSourceMetadata(ctx context.Context, src *source.Source, db *sql.DB, noSchema bool,
) (*metadata.Source, error) {
	sess, err := getSession(ctx, db)
	if err != nil {
		return nil, err
	}

	md := &metadata.Source{
		Handle:    src.Handle,
		Location:  src.RedactedLocation(),
		Driver:    src.Type,
		DBDriver:  Type,
		DBProduct: dbProduct,
		DBVersion: sess.version,
		Catalog:   sess.catalog,
		Schema:    sess.schema,
		Name:      sess.catalog,
		FQName:    sess.catalog + "." + sess.schema,
		User:      sess.user,
	}
	if md.DBSemver, err = semverFromVersion(sess.version); err != nil {
		return nil, err
	}

	if noSchema {
		return md, nil
	}

	if md.Tables, err = getTables(ctx, db, sess, ""); err != nil {
		return nil, err
	}

	var countTbls []*metadata.Table
	for _, tbl := range md.Tables {
		if tbl.TableType == sqlz.TableTypeView {
			md.ViewCount++
			continue
		}
		md.TableCount++
		countTbls = append(countTbls, tbl)
	}

	if err = setRowCounts(ctx, db, countTbls); err != nil {
		return nil, err
	}
	return md, nil
}

// getTableMetadata returns metadata for the table tblName in the current
// schema.
func getTableMetadata(ctx context.Context, db *sql.DB, tblName string) (*metadata.Table, error) {
	sess, err := getSession(ctx, db)
	if err != nil {
		return nil, err
	}

	tbls, err := getTables(ctx, db, sess, tblName)
	if err != nil {
		return nil, err
	}
	if len(tbls) == 0 {
		return nil, driver.NewNotExistError(errz.Errorf("table {%s} doesn't exist", tblName))
	}

	tbl := tbls[0]
	if tbl.TableType != sqlz.TableTypeView {
		if err = setRowCounts(ctx, db, tbls); err != nil {
			return nil, err
		}
	}
	return tbl, nil
}

// dbProduct is the value of metadata.Source.DBProduct.
const dbProduct = "Databricks SQL"

// session holds facts about the current session.
type session struct {
	catalog string
	schema  string
	user    string
	version string
}

// getSession returns the current session's catalog, schema, user and
// Databricks SQL version.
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

// getTables returns the tables and views of the current schema, with their
// columns, or just the table tblName if it's non-empty. Row counts aren't
// set.
func getTables(ctx context.Context, db sqlz.DB, sess *session, tblName string) ([]*metadata.Table, error) {
	var (
		filter string
		args   []any
	)
	if tblName != "" {
		filter = ` AND table_name = ?`
		args = []any{tblName}
	}

	query := `SELECT table_name, table_type, comment FROM information_schema.tables
WHERE table_schema = current_schema()` + filter + ` ORDER BY table_name`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	var (
		tbls   []*metadata.Table
		byName = map[string]*metadata.Table{}
	)
	for rows.Next() {
		var name, dbType string
		var comment sql.NullString
		if err = rows.Scan(&name, &dbType, &comment); err != nil {
			return nil, errw(err)
		}
		tbl := &metadata.Table{
			Name:        name,
			FQName:      sess.catalog + "." + sess.schema + "." + name,
			TableType:   canonicalTableType(dbType),
			DBTableType: dbType,
			Comment:     comment.String,
			Columns:     []*metadata.Column{},
		}
		tbls = append(tbls, tbl)
		byName[name] = tbl
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	if len(tbls) == 0 {
		return tbls, nil
	}

	if err = setColumns(ctx, db, byName, filter, args); err != nil {
		return nil, err
	}
	if err = setPrimaryKeys(ctx, db, byName, filter, args); err != nil {
		return nil, err
	}
	return tbls, nil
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

// setColumns loads the columns of the tables in byName. The filter and args
// restrict the query, as in getTables.
func setColumns(ctx context.Context, db sqlz.DB, byName map[string]*metadata.Table, filter string,
	args []any,
) error {
	query := `SELECT table_name, column_name, ordinal_position, full_data_type, is_nullable,
column_default, comment FROM information_schema.columns
WHERE table_schema = current_schema()` + filter + ` ORDER BY table_name, ordinal_position`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	for rows.Next() {
		var (
			tblName, colName, fullType, nullable string
			pos                                  int64
			dflt, comment                        sql.NullString
		)
		if err = rows.Scan(&tblName, &colName, &pos, &fullType, &nullable, &dflt, &comment); err != nil {
			return errw(err)
		}
		tbl, ok := byName[tblName]
		if !ok {
			continue
		}

		baseType := fullType
		if i := strings.IndexAny(baseType, "(<"); i >= 0 {
			baseType = baseType[:i]
		}

		tbl.Columns = append(tbl.Columns, &metadata.Column{
			Name: colName,
			// information_schema.columns.ordinal_position is 0-based.
			Position:     pos + 1,
			BaseType:     baseType,
			ColumnType:   fullType,
			Kind:         kindFromDBTypeName(ctx, colName, fullType),
			Nullable:     strings.EqualFold(nullable, "YES"),
			DefaultValue: dflt.String,
			Comment:      comment.String,
		})
	}
	return errw(rows.Err())
}

// setPrimaryKeys marks the primary key columns of the tables in byName. The
// filter and args restrict the query, as in getTables.
func setPrimaryKeys(ctx context.Context, db sqlz.DB, byName map[string]*metadata.Table, filter string,
	args []any,
) error {
	query := `SELECT kcu.table_name, kcu.column_name
FROM information_schema.table_constraints tc
JOIN information_schema.key_column_usage kcu
  ON tc.constraint_catalog = kcu.constraint_catalog
  AND tc.constraint_schema = kcu.constraint_schema
  AND tc.constraint_name = kcu.constraint_name
WHERE tc.constraint_type = 'PRIMARY KEY' AND tc.table_schema = current_schema()`
	query += strings.Replace(filter, "table_name", "tc.table_name", 1)

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	for rows.Next() {
		var tblName, colName string
		if err = rows.Scan(&tblName, &colName); err != nil {
			return errw(err)
		}
		tbl, ok := byName[tblName]
		if !ok {
			continue
		}
		if col := tbl.Column(colName); col != nil {
			col.PrimaryKey = true
		}
	}
	return errw(rows.Err())
}

// setRowCounts sets the row count of each of tbls, in one statement.
func setRowCounts(ctx context.Context, db sqlz.DB, tbls []*metadata.Table) error {
	if len(tbls) == 0 {
		return nil
	}

	parts := make([]string, len(tbls))
	for i, tbl := range tbls {
		parts[i] = "SELECT " + strconv.Itoa(i) + " AS i, count(*) AS n FROM " + stringz.BacktickQuote(tbl.Name)
	}

	rows, err := db.QueryContext(ctx, strings.Join(parts, " UNION ALL "))
	if err != nil {
		return errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	for rows.Next() {
		var i, n int64
		if err = rows.Scan(&i, &n); err != nil {
			return errw(err)
		}
		if i >= 0 && int(i) < len(tbls) {
			tbls[i].RowCount = n
		}
	}
	return errw(rows.Err())
}

// getDBSemver returns the Databricks SQL version as a semver, such as
// "v2026.48.0" for dbsql_version "2026.48".
func getDBSemver(ctx context.Context, db sqlz.DB) (string, error) {
	ver, err := queryString(ctx, db, `SELECT current_version().dbsql_version`)
	if err != nil {
		return "", err
	}
	return semverFromVersion(ver)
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
// such as "varchar(45)" or "array<string>". Matching is case-insensitive,
// and type parameters and type arguments are ignored. An unknown type logs a
// warning and returns kind.Unknown.
func kindFromDBTypeName(ctx context.Context, colName, dbTypeName string) kind.Kind {
	base := strings.ToUpper(strings.TrimSpace(dbTypeName))
	if i := strings.IndexAny(base, "(<"); i >= 0 {
		base = strings.TrimSpace(base[:i])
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
	case "TIMESTAMP", "TIMESTAMP_LTZ", "TIMESTAMP_NTZ":
		return kind.Datetime
	case "BINARY":
		return kind.Bytes
	case "ARRAY", "MAP", "STRUCT", "VARIANT", "INTERVAL", "VOID", "NULL":
		// The driver returns complex types as JSON text, and intervals as
		// text.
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
// driver.NewRecordFromScanRow, unboxes the fields it skipped.
func getNewRecordFunc(recMeta record.Meta) driver.NewRecordFunc {
	return func(row []any) (record.Record, error) {
		rec, skipped := driver.NewRecordFromScanRow(recMeta, row, nil)
		for _, i := range skipped {
			if nt, ok := rec[i].(*sql.NullTime); ok {
				if nt.Valid {
					t := nt.Time
					rec[i] = &t
				} else {
					rec[i] = nil
				}
				continue
			}

			return nil, errz.Errorf("databricks: column %d {%s}: unhandled value type {%T} with kind {%s}",
				i, recMeta[i].Name(), rec[i], recMeta[i].Kind())
		}
		return rec, nil
	}
}

package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/samber/lo"
	"golang.org/x/mod/semver"
	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq/core/debugz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// kindFromDBTypeName determines the Kind from the database
// type name. For example, "VARCHAR(64)" -> kind.Text.
func kindFromDBTypeName(ctx context.Context, colName, dbTypeName string) kind.Kind {
	var knd kind.Kind
	dbTypeName = strings.ToUpper(dbTypeName)

	// Given variations such as VARCHAR(255), we first trim the parens
	// parts. Thus VARCHAR(255) becomes VARCHAR.
	i := strings.IndexRune(dbTypeName, '(')
	if i > 0 {
		dbTypeName = dbTypeName[0:i]
	}

	switch dbTypeName {
	default:
		lg.FromContext(ctx).Warn(
			"Unknown MySQL column type: using alt type",
			lga.DBType, dbTypeName,
			lga.Col, colName,
			lga.Alt, kind.Unknown,
		)

		knd = kind.Unknown
	case "":
		knd = kind.Unknown
	case "INTEGER", "INT", "TINYINT", "SMALLINT", "MEDIUMINT", "BIGINT", "YEAR", "BIT",
		"UNSIGNED INTEGER", "UNSIGNED INT", "UNSIGNED TINYINT",
		"UNSIGNED SMALLINT", "UNSIGNED MEDIUMINT", "UNSIGNED BIGINT":
		knd = kind.Int
	case "DECIMAL", "NUMERIC":
		knd = kind.Decimal
	case "CHAR", "VARCHAR", "TEXT", "TINYTEXT", "MEDIUMTEXT", "LONGTEXT":
		knd = kind.Text
	case "UUID":
		// MariaDB 10.7 and later only. MySQL has no UUID column type.
		knd = kind.UUID
	case "ENUM", "SET":
		knd = kind.Text
	case "JSON":
		knd = kind.Text
	case "VARBINARY", "BINARY", "BLOB", "MEDIUMBLOB", "LONGBLOB", "TINYBLOB":
		knd = kind.Bytes
	case "DATETIME", "TIMESTAMP":
		knd = kind.Datetime
	case "DATE":
		knd = kind.Date
	case "TIME":
		knd = kind.Time
	case "FLOAT", "DOUBLE", "DOUBLE PRECISION", "REAL":
		knd = kind.Float
	case "BOOL", "BOOLEAN":
		// go-sql-driver names a signed TINYINT(1) result column BOOLEAN when
		// the connection has tinyInt1IsBool set (see OptTinyint1As).
		knd = kind.Bool
	}

	return knd
}

// setScanType ensures that ctd's scan type field is set appropriately.
func setScanType(ctd *record.ColumnTypeData, knd kind.Kind) {
	if knd == kind.Decimal {
		// Special handling for kind.Decimal, because MySQL doesn't natively
		// know how to handle it.
		ctd.ScanType = sqlz.RTypeNullDecimal
		return
	}
}

func recordMetaFromColumnTypes(ctx context.Context, colTypes []*sql.ColumnType) (record.Meta, error) {
	sColTypeData := make([]*record.ColumnTypeData, len(colTypes))
	ogColNames := make([]string, len(colTypes))
	for i, colType := range colTypes {
		knd := kindFromDBTypeName(ctx, colType.Name(), colType.DatabaseTypeName())
		colTypeData := record.NewColumnTypeData(colType, knd)
		setScanType(colTypeData, knd)
		sColTypeData[i] = colTypeData
		ogColNames[i] = colTypeData.Name
	}

	mungedColNames, err := driver.MungeResultColNames(ctx, ogColNames)
	if err != nil {
		return nil, err
	}

	recMeta := make(record.Meta, len(colTypes))
	for i := range sColTypeData {
		recMeta[i] = record.NewFieldMeta(sColTypeData[i], mungedColNames[i])
	}

	return recMeta, nil
}

// getNewRecordFunc returns a NewRecordFunc that, after interacting
// with the standard driver.NewRecordFromScanRow, munges any skipped fields.
// In particular sql.NullTime is unboxed to *time.Time, and TIME fields
// are munged from RawBytes to string.
func getNewRecordFunc(rowMeta record.Meta) driver.NewRecordFunc {
	return func(row []any) (record.Record, error) {
		rec, skipped := driver.NewRecordFromScanRow(rowMeta, row, nil)
		// We iterate over each element of val, checking for certain
		// conditions. A more efficient approach might be to (in
		// the outside func) iterate over the column metadata, and
		// build a list of val elements to visit.
		for _, i := range skipped {
			if nullTime, ok := rec[i].(*sql.NullTime); ok {
				if nullTime.Valid {
					// Make a copy of the value
					t := nullTime.Time
					rec[i] = &t
					continue
				}

				// Else
				rec[i] = nil
				continue
			}

			if rowMeta[i].DatabaseTypeName() == "TIME" && rec[i] != nil {
				// MySQL may return TIME as RawBytes... convert to a string.
				// https://github.com/go-sql-driver/mysql#timetime-support
				if rb, ok := rec[i].(*sql.RawBytes); ok {
					if len(*rb) == 0 {
						// shouldn't happen
						zero := "00:00"
						rec[i] = &zero
						continue
					}

					// Else
					text := string(*rb)
					rec[i] = &text
				}

				continue
			}

			// else, we don't know what to do with this col
			return nil, errz.Errorf("column %d %s: unknown type db(%T) with kind(%s), val(%v)", i, rowMeta[i].Name(),
				rec[i], rowMeta[i].Kind(), rec[i])
		}
		return rec, nil
	}
}

// prepareCount has the server prepare a query that counts the rows of tblName,
// but doesn't run it. That fails in the same way as the count if the table
// doesn't exist, or if it's a view of a table that doesn't.
//
// Putting the count in a query that never needs it, such as in a CASE, or with
// LIMIT 0, isn't enough. While the server plans a query, it can run a subquery
// of a view, or the whole of a view that reads no table. That can be slow, or
// fail.
func prepareCount(ctx context.Context, db sqlz.DB, tblName string) error {
	stmt, err := db.PrepareContext(ctx, "SELECT COUNT(*) FROM "+stringz.BacktickQuote(tblName))
	if err != nil {
		return errw(err)
	}
	return errw(stmt.Close())
}

// getTableMetadata gets the metadata for a single table. It is the
// implementation of Grip.TableMetadata. srv is the server's version, or the
// zero value if unknown. If tinyInt1Bool is true, a signed TINYINT(1) column
// is kind bool (see OptTinyint1As).
func getTableMetadata(ctx context.Context, db sqlz.DB, srv serverVersion, tinyInt1Bool bool, tblName string,
	counts driver.RowCounts,
) (*metadata.Table, error) {
	countExpr := "(SELECT COUNT(*) FROM " + stringz.BacktickQuote(tblName) + ")"
	if counts == driver.NoRowCounts {
		if err := prepareCount(ctx, db, tblName); err != nil {
			return nil, err
		}
		countExpr = "NULL"
	}
	query := `SELECT TABLE_SCHEMA, TABLE_NAME, TABLE_TYPE, TABLE_COMMENT, (DATA_LENGTH + INDEX_LENGTH) AS table_size,
` + countExpr + ` AS row_count
FROM information_schema.TABLES
WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?`

	var schema string
	var tblSize sql.NullInt64
	tblMeta := &metadata.Table{}

	err := db.QueryRowContext(ctx, query, tblName).
		Scan(&schema, &tblMeta.Name, &tblMeta.DBTableType, &tblMeta.Comment, &tblSize, &tblMeta.RowCount)
	if err != nil {
		return nil, errw(err)
	}
	progress.Incr(ctx, 1)
	debugz.DebugSleep(ctx)

	tblMeta.TableType = canonicalTableType(tblMeta.DBTableType)
	tblMeta.FQName = schema + "." + tblMeta.Name
	if tblSize.Valid {
		// For a view (as opposed to table), tblSize is typically nil
		tblMeta.Size = &tblSize.Int64
	}

	var exactCols []exactDefault
	tblMeta.Columns, exactCols, err = getColumnMetadata(ctx, db, srv, tinyInt1Bool, tblMeta.Name)
	if err != nil {
		return nil, err
	}
	if tblMeta.TableType == sqlz.TableTypeTable {
		err = setTablesExactDefaults(ctx, map[string][]exactDefault{tblMeta.Name: exactCols},
			func(tblName string) func(context.Context) (string, error) { return showCreateTable(db, tblName) })
		if err != nil {
			return nil, err
		}
	}

	// For views, load only the view definition.
	if tblMeta.TableType == sqlz.TableTypeView {
		var viewDefs map[string]string
		viewDefs, err = getMySQLViewDefinitions(ctx, db, tblMeta.Name)
		if err != nil {
			return nil, err
		}
		tblMeta.ViewDefinition = viewDefs[tblMeta.Name]
		return tblMeta, nil
	}

	// FK / unique-constraint / check / trigger / index introspection is
	// only meaningful for real tables. All other relation types are skipped.
	if tblMeta.TableType != sqlz.TableTypeTable {
		return tblMeta, nil
	}

	outgoing, err := getMySQLForeignKeys(ctx, db, tblName)
	if err != nil {
		return nil, err
	}
	incoming, err := getMySQLIncomingFKs(ctx, db, tblName)
	if err != nil {
		return nil, err
	}
	tblMeta.FK = metadata.NewFKGroup(outgoing, incoming)

	tblMeta.UniqueConstraints, err = getMySQLUniqueConstraints(ctx, db, tblName)
	if err != nil {
		return nil, err
	}
	removeHiddenKeyColumn(tblMeta)

	tblMeta.CheckConstraints, err = getMySQLCheckConstraints(ctx, db, srv, tblName)
	if err != nil {
		return nil, err
	}

	tblMeta.Triggers, err = getMySQLTriggers(ctx, db, tblName)
	if err != nil {
		return nil, err
	}

	tblMeta.Indexes, err = getMySQLIndexes(ctx, db, tblName)
	if err != nil {
		return nil, err
	}

	return tblMeta, nil
}

// removeHiddenKeyColumn removes, from the UNIQUE constraints of a MariaDB
// system-versioned table, the hidden row_end column that MariaDB adds to each
// one. It's in KEY_COLUMN_USAGE, but not in the table's columns or indexes, or
// in SHOW CREATE TABLE. If the table declares its own row-end column, that's a
// real part of each constraint, and is kept.
func removeHiddenKeyColumn(tbl *metadata.Table) {
	if tbl.DBTableType != tableTypeSystemVersioned {
		return
	}
	for _, uc := range tbl.UniqueConstraints {
		uc.Columns = slices.DeleteFunc(uc.Columns, func(name string) bool { return tbl.Column(name) == nil })
	}
}

// getMySQLUniqueConstraints returns the UNIQUE constraints declared on
// tables in the current database. If tblName is empty, constraints for
// every table are returned; otherwise only constraints on tblName are
// returned. Composite constraints are collapsed into a single
// UniqueConstraint with Columns ordered by ORDINAL_POSITION.
//
// The join excludes KEY_COLUMN_USAGE rows that reference a table: a FK can
// have the same name as the UNIQUE key on the same table, and its rows would
// otherwise repeat the UNIQUE key's columns.
func getMySQLUniqueConstraints(ctx context.Context, db sqlz.DB, tblName string,
) ([]*metadata.UniqueConstraint, error) {
	log := lg.FromContext(ctx)

	query := `SELECT
  tc.CONSTRAINT_NAME,
  tc.TABLE_NAME,
  kcu.COLUMN_NAME,
  kcu.ORDINAL_POSITION
FROM information_schema.TABLE_CONSTRAINTS AS tc
JOIN information_schema.KEY_COLUMN_USAGE  AS kcu
  ON  kcu.CONSTRAINT_SCHEMA = tc.CONSTRAINT_SCHEMA
  AND kcu.CONSTRAINT_NAME   = tc.CONSTRAINT_NAME
  AND kcu.TABLE_NAME        = tc.TABLE_NAME
  AND CAST(kcu.TABLE_NAME AS BINARY) = CAST(tc.TABLE_NAME AS BINARY)
  AND kcu.REFERENCED_TABLE_NAME IS NULL
WHERE tc.CONSTRAINT_TYPE = 'UNIQUE'
  AND tc.CONSTRAINT_SCHEMA = DATABASE()
`
	var args []any
	if tblName != "" {
		query += ` AND tc.TABLE_NAME = ?`
		args = append(args, tblName)
	}
	query += ` ORDER BY tc.TABLE_NAME, tc.CONSTRAINT_NAME, kcu.ORDINAL_POSITION`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	type ucKey struct {
		table, name string
	}
	byKey := map[ucKey]*metadata.UniqueConstraint{}
	var ucs []*metadata.UniqueConstraint
	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		var (
			constraintName, ownerTable, columnName string
			ordinalPosition                        int64
		)
		if err = rows.Scan(&constraintName, &ownerTable, &columnName, &ordinalPosition); err != nil {
			return nil, errw(err)
		}
		k := ucKey{table: ownerTable, name: constraintName}
		uc, ok := byKey[k]
		if !ok {
			uc = &metadata.UniqueConstraint{
				Name:  constraintName,
				Table: ownerTable,
			}
			byKey[k] = uc
			ucs = append(ucs, uc)
		}
		uc.Columns = append(uc.Columns, columnName)
	}
	return ucs, errw(rows.Err())
}

// getMySQLIndexes returns the physical indexes declared on tables in
// the current database. If tblName is empty, indexes for every table
// are returned. INDEX_NAME='PRIMARY' is the MySQL convention for the
// PK-backing index.
func getMySQLIndexes(ctx context.Context, db sqlz.DB, tblName string) ([]*metadata.Index, error) {
	log := lg.FromContext(ctx)

	query := `SELECT
  TABLE_NAME,
  INDEX_NAME,
  NON_UNIQUE,
  COLUMN_NAME,
  SEQ_IN_INDEX,
  INDEX_TYPE
FROM information_schema.STATISTICS
WHERE TABLE_SCHEMA = DATABASE()
`
	var args []any
	if tblName != "" {
		query += ` AND TABLE_NAME = ?`
		args = append(args, tblName)
	}
	query += ` ORDER BY TABLE_NAME, INDEX_NAME, SEQ_IN_INDEX`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	type idxKey struct {
		table, name string
	}
	byKey := map[idxKey]*metadata.Index{}
	var indexes []*metadata.Index
	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		var (
			tableName, indexName, indexType string
			columnName                      sql.NullString
			nonUnique                       int64
			seq                             int64
		)
		if err = rows.Scan(&tableName, &indexName, &nonUnique, &columnName, &seq, &indexType); err != nil {
			return nil, errw(err)
		}
		k := idxKey{table: tableName, name: indexName}
		idx, ok := byKey[k]
		if !ok {
			idx = &metadata.Index{
				Name:    indexName,
				Table:   tableName,
				Unique:  nonUnique == 0,
				Primary: indexName == "PRIMARY",
				Type:    strings.ToUpper(indexType),
			}
			byKey[k] = idx
			indexes = append(indexes, idx)
		}
		// COLUMN_NAME is NULL for functional/expression key positions
		// (MySQL 8 functional indexes). Record the empty-string sentinel
		// so Columns preserves the index's key arity and the position of
		// the expression key. See metadata.Index.Columns.
		idx.Columns = append(idx.Columns, columnName.String)
	}
	if err := rows.Err(); err != nil {
		return nil, errw(err)
	}
	// Omit indexes whose key positions are all expressions.
	kept := indexes[:0]
	for _, idx := range indexes {
		if metadata.AllExpressionKeys(idx.Columns) {
			log.Debug("mysql: dropping index with only expression keys",
				"table", idx.Table, "index", idx.Name)
			continue
		}
		kept = append(kept, idx)
	}
	return kept, nil
}

// getMySQLForeignKeys returns the outgoing foreign keys declared in the
// current database. If tblName is empty, foreign keys for every table
// in the current database are returned; otherwise only FKs declared on
// tblName are returned. Composite foreign keys are collapsed into a
// single ForeignKey ordered by ORDINAL_POSITION.
//
// Cross-table linking (Table.FK.Incoming) is not performed here;
// callers must invoke metadata.LinkForeignKeys at the source level.
func getMySQLForeignKeys(ctx context.Context, db sqlz.DB, tblName string) ([]*metadata.ForeignKey, error) {
	log := lg.FromContext(ctx)

	// KEY_COLUMN_USAGE conveniently carries the referenced side already
	// (REFERENCED_TABLE_*), so we only need one join to pick up DELETE/UPDATE
	// rules from REFERENTIAL_CONSTRAINTS. The join includes TABLE_NAME because
	// constraint names are not unique within a schema on every engine:
	// MariaDB 12 names unnamed FKs "1", "2", ... per table (gh #1422). It also
	// requires REFERENCED_TABLE_NAME, because a table's UNIQUE key can have
	// the same name as one of its FKs (UNIQUE KEY fk_a ..., CONSTRAINT fk_a
	// FOREIGN KEY ...), and KEY_COLUMN_USAGE then has a row for each, the
	// UNIQUE key's with no referenced table. NULLIF clears RefSchema when the
	// reference is in the current database: the same normalization that
	// metadata.LinkForeignKeys applies at the source level, so the per-table
	// inspect path produces matching output.
	query := `SELECT
  rc.CONSTRAINT_NAME,
  kcu.TABLE_NAME                                       AS fk_table,
  kcu.COLUMN_NAME                                      AS fk_column,
  kcu.ORDINAL_POSITION,
  NULLIF(kcu.REFERENCED_TABLE_SCHEMA, DATABASE())      AS ref_schema,
  kcu.REFERENCED_TABLE_NAME                            AS ref_table,
  kcu.REFERENCED_COLUMN_NAME                           AS ref_column,
  rc.DELETE_RULE,
  rc.UPDATE_RULE
FROM information_schema.REFERENTIAL_CONSTRAINTS AS rc
JOIN information_schema.KEY_COLUMN_USAGE         AS kcu
  ON  kcu.CONSTRAINT_SCHEMA = rc.CONSTRAINT_SCHEMA
  AND kcu.CONSTRAINT_NAME   = rc.CONSTRAINT_NAME
  AND kcu.TABLE_NAME        = rc.TABLE_NAME
  AND CAST(kcu.TABLE_NAME AS BINARY) = CAST(rc.TABLE_NAME AS BINARY)
  AND kcu.REFERENCED_TABLE_NAME IS NOT NULL
WHERE rc.CONSTRAINT_SCHEMA = DATABASE()
`
	var args []any
	if tblName != "" {
		query += ` AND kcu.TABLE_NAME = ?`
		args = append(args, tblName)
	}
	query += ` ORDER BY kcu.TABLE_NAME, rc.CONSTRAINT_NAME, kcu.ORDINAL_POSITION`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	type fkKey struct {
		table, name string
	}
	byKey := map[fkKey]*metadata.ForeignKey{}
	var fks []*metadata.ForeignKey
	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		var (
			constraintName, fkTable, fkColumn string
			refTable, refCol                  string
			refSchema, deleteRule, updateRule sql.NullString
			ordinalPosition                   int64
		)
		if err = rows.Scan(&constraintName, &fkTable, &fkColumn, &ordinalPosition,
			&refSchema, &refTable, &refCol, &deleteRule, &updateRule); err != nil {
			return nil, errw(err)
		}

		k := fkKey{table: fkTable, name: constraintName}
		fk, ok := byKey[k]
		if !ok {
			fk = &metadata.ForeignKey{
				Name:      constraintName,
				Table:     fkTable,
				RefSchema: refSchema.String,
				RefTable:  refTable,
				OnDelete:  deleteRule.String,
				OnUpdate:  updateRule.String,
			}
			byKey[k] = fk
			fks = append(fks, fk)
		}
		fk.Columns = append(fk.Columns, fkColumn)
		fk.RefColumns = append(fk.RefColumns, refCol)
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return fks, nil
}

// getMySQLIncomingFKs returns the foreign-key constraints declared on
// other tables in the current database whose referenced side is
// tblName. Same query shape as getMySQLForeignKeys, filtered on the
// REFERENCED_TABLE_NAME column rather than TABLE_NAME. Used by the
// single-table inspect path to populate [Table.FK].Incoming without
// walking every other table in Go.
func getMySQLIncomingFKs(ctx context.Context, db sqlz.DB, tblName string) ([]*metadata.ForeignKey, error) {
	log := lg.FromContext(ctx)

	const query = `SELECT
  rc.CONSTRAINT_NAME,
  kcu.TABLE_NAME            AS fk_table,
  kcu.COLUMN_NAME           AS fk_column,
  kcu.ORDINAL_POSITION,
  kcu.REFERENCED_TABLE_NAME AS ref_table,
  kcu.REFERENCED_COLUMN_NAME AS ref_column,
  rc.DELETE_RULE,
  rc.UPDATE_RULE
FROM information_schema.REFERENTIAL_CONSTRAINTS AS rc
JOIN information_schema.KEY_COLUMN_USAGE         AS kcu
  ON  kcu.CONSTRAINT_SCHEMA = rc.CONSTRAINT_SCHEMA
  AND kcu.CONSTRAINT_NAME   = rc.CONSTRAINT_NAME
  AND kcu.TABLE_NAME        = rc.TABLE_NAME
  AND CAST(kcu.TABLE_NAME AS BINARY) = CAST(rc.TABLE_NAME AS BINARY)
WHERE rc.CONSTRAINT_SCHEMA           = DATABASE()
  AND kcu.REFERENCED_TABLE_SCHEMA    = DATABASE()
  AND kcu.REFERENCED_TABLE_NAME      = ?
ORDER BY kcu.TABLE_NAME, rc.CONSTRAINT_NAME, kcu.ORDINAL_POSITION`

	rows, err := db.QueryContext(ctx, query, tblName)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	type fkKey struct {
		table, name string
	}
	byKey := map[fkKey]*metadata.ForeignKey{}
	var fks []*metadata.ForeignKey
	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		var (
			constraintName, fkTable, fkColumn string
			refTable, refCol                  string
			deleteRule, updateRule            sql.NullString
			ordinalPosition                   int64
		)
		if err = rows.Scan(&constraintName, &fkTable, &fkColumn, &ordinalPosition,
			&refTable, &refCol, &deleteRule, &updateRule); err != nil {
			return nil, errw(err)
		}

		k := fkKey{table: fkTable, name: constraintName}
		fk, ok := byKey[k]
		if !ok {
			fk = &metadata.ForeignKey{
				Name:     constraintName,
				Table:    fkTable,
				RefTable: refTable,
				OnDelete: deleteRule.String,
				OnUpdate: updateRule.String,
			}
			// RefSchema intentionally left empty: the referenced table
			// is the current one we're inspecting, which lives in
			// DATABASE() by construction.
			byKey[k] = fk
			fks = append(fks, fk)
		}
		fk.Columns = append(fk.Columns, fkColumn)
		fk.RefColumns = append(fk.RefColumns, refCol)
	}
	return fks, errw(rows.Err())
}

// getColumnMetadata returns column metadata for tblName. srv is the server's
// version, or the zero value if unknown. If tinyInt1Bool is true, a signed
// TINYINT(1) column is kind bool (see OptTinyint1As). exactCols holds the
// columns whose default_value, if tblName is a base table, is to be set by
// setExactDefaults.
func getColumnMetadata(ctx context.Context, db sqlz.DB, srv serverVersion, tinyInt1Bool bool, tblName string,
) (cols []*metadata.Column, exactCols []exactDefault, err error) {
	log := lg.FromContext(ctx)

	// generation_expression was added to information_schema.columns in MySQL 5.7.6.
	// On MySQL < 5.7.6, querying it produces ER_BAD_FIELD_ERROR (1054). In that
	// case we fall back to queryLegacy which omits the column; generated columns
	// did not exist before 5.7.6, so leaving Column.Generated/GeneratedExpr empty
	// is correct. collation_name has been present since MySQL 4.x, and
	// datetime_precision since 5.6.4; no guard needed.
	const query = `SELECT column_name, data_type, column_type, ordinal_position, column_default,
       is_nullable, column_key, column_comment, extra,
       character_maximum_length, numeric_precision, numeric_scale, datetime_precision, character_set_name,
       COALESCE(generation_expression, '') AS generation_expression,
       COALESCE(collation_name, '') AS collation_name
FROM information_schema.columns cols
WHERE cols.TABLE_SCHEMA = DATABASE() AND cols.TABLE_NAME = ?
ORDER BY cols.ordinal_position ASC`

	const queryLegacy = `SELECT column_name, data_type, column_type, ordinal_position, column_default,
       is_nullable, column_key, column_comment, extra,
       character_maximum_length, numeric_precision, numeric_scale, datetime_precision, character_set_name,
       COALESCE(collation_name, '') AS collation_name
FROM information_schema.columns cols
WHERE cols.TABLE_SCHEMA = DATABASE() AND cols.TABLE_NAME = ?
ORDER BY cols.ordinal_position ASC`

	rows, err := db.QueryContext(ctx, query, tblName)
	hasGenExpr := true
	if err != nil {
		if !hasErrCode(err, errNumUnknownColumn) {
			return nil, nil, errw(err)
		}
		// MySQL < 5.7.6: generation_expression column is absent. Use legacy query.
		hasGenExpr = false
		rows, err = db.QueryContext(ctx, queryLegacy, tblName)
		if err != nil {
			return nil, nil, errw(err)
		}
	}
	defer sqlz.CloseRows(log, rows)

	for rows.Next() {
		col := &metadata.Column{}
		var isNullable, colKey, collationName string
		var generationExpr string
		var charset sql.NullString
		var m colTypeMeta

		dest := []any{
			&col.Name, &m.dataType, &m.columnType, &col.Position, &m.colDefault, &isNullable, &colKey,
			&col.Comment, &m.extra, &m.charMaxLength, &m.numericPrecision, &m.numericScale, &m.datetimePrecision,
			&charset,
		}
		if hasGenExpr {
			dest = append(dest, &generationExpr)
		}
		dest = append(dest, &collationName)
		if err = rows.Scan(dest...); err != nil {
			return nil, nil, errw(err)
		}
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		if strings.EqualFold("YES", isNullable) {
			col.Nullable = true
		}

		if strings.Contains(colKey, "PRI") {
			col.PrimaryKey = true
		}

		m.charset = charset.String
		setTypeFields(ctx, col, &m, srv, tinyInt1Bool)
		if needsShowCreateDefault(&m, srv) {
			exactCols = append(exactCols, m.exactDefault(col))
		}

		if strings.Contains(strings.ToLower(m.extra), "auto_increment") {
			col.AutoIncrement = true
		}
		col.Generated = generationExpr != ""
		col.GeneratedExpr = generationExpr
		col.Collation = collationName

		cols = append(cols, col)
	}

	return cols, exactCols, errw(rows.Err())
}

// getSourceMetadata is the implementation of driver.Grip.SourceMetadata.
//
// Multiple queries are required to build the SourceMetadata, and this
// impl makes use of errgroup to make concurrent queries. For accuracy, each
// table or view is counted with "SELECT COUNT(*) FROM tbl". Those SELECTs are
// joined with UNION ALL into batches (see getTableRowCountsBatch).
//
// srv is the server's version, or the zero value if unknown. If tinyInt1Bool
// is true, a signed TINYINT(1) column is kind bool (see OptTinyint1As).
func getSourceMetadata(ctx context.Context, src *source.Source, db sqlz.DB, srv serverVersion,
	tinyInt1Bool, noSchema bool, counts driver.RowCounts,
) (*metadata.Source, error) {
	ctx = sourceOptionsContext(ctx, src)

	md := &metadata.Source{
		Driver:   drivertype.MySQL,
		DBDriver: drivertype.MySQL,
		Handle:   src.Handle,
		Location: src.Location,
	}

	g, gCtx := errgroup.WithContext(ctx)
	g.SetLimit(tuning.OptErrgroupLimit.Get(src.Options))

	g.Go(func() error {
		return doRetry(gCtx, func() error {
			return setSourceSummaryMeta(gCtx, db, md)
		})
	})

	if !noSchema {
		g.Go(func() error {
			return scanThenSetExactDefaults(gCtx,
				func() (map[string][]exactDefault, error) {
					var err error
					var exactCols map[string][]exactDefault
					md.Tables, exactCols, err = getAllTblMetas(gCtx, db, srv, tinyInt1Bool)
					return exactCols, err
				},
				func() error { return setTableRowCounts(gCtx, db, md.Tables, counts) },
				func(tblName string) func(context.Context) (string, error) { return showCreateTable(db, tblName) })
		})
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}

	md.RecomputeTableCounts()

	if !noSchema {
		log := lg.FromContext(ctx)

		allFKs, err := getMySQLForeignKeys(ctx, db, "")
		if err != nil {
			return nil, err
		}
		metadata.AssignForeignKeys(log, md.Tables, allFKs)

		allUCs, err := getMySQLUniqueConstraints(ctx, db, "")
		if err != nil {
			return nil, err
		}
		metadata.AssignUniqueConstraints(log, md.Tables, allUCs)
		for _, tbl := range md.Tables {
			removeHiddenKeyColumn(tbl)
		}

		allChecks, err := getMySQLCheckConstraints(ctx, db, srv, "")
		if err != nil {
			return nil, err
		}
		metadata.AssignCheckConstraints(log, md.Tables, allChecks)

		allTriggers, err := getMySQLTriggers(ctx, db, "")
		if err != nil {
			return nil, err
		}
		metadata.AssignTriggers(log, md.Tables, allTriggers)

		allIdxs, err := getMySQLIndexes(ctx, db, "")
		if err != nil {
			return nil, err
		}
		metadata.AssignIndexes(log, md.Tables, allIdxs)

		allViewDefs, err := getMySQLViewDefinitions(ctx, db, "")
		if err != nil {
			return nil, err
		}
		for _, tbl := range md.Tables {
			if tbl.TableType == sqlz.TableTypeView {
				tbl.ViewDefinition = allViewDefs[tbl.Name]
			}
		}

		metadata.LinkForeignKeys(log, md)
	}

	return md, nil
}

// setSourceSummaryMeta sets md's summary fields: version, user, catalog,
// schema and size. When no database is selected, as for a location that
// names none, DATABASE() is NULL, and so is the catalog looked up by it: the
// schema is then empty, the catalog is "def", the only catalog name MySQL
// and MariaDB use, and md.FQName is just the catalog.
func setSourceSummaryMeta(ctx context.Context, db sqlz.DB, md *metadata.Source) error {
	const summaryQuery = `SELECT @@GLOBAL.version, @@GLOBAL.version_comment, @@GLOBAL.version_compile_os,
       @@GLOBAL.version_compile_machine, DATABASE(), CURRENT_USER(),
       (SELECT CATALOG_NAME FROM INFORMATION_SCHEMA.SCHEMATA WHERE SCHEMA_NAME = DATABASE() LIMIT 1),
       (SELECT SUM( data_length + index_length )
        FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE()) AS size`

	var version, versionComment, versionOS, versionArch string
	var schema, catalog sql.NullString
	var size sql.NullInt64
	err := db.QueryRowContext(ctx, summaryQuery).Scan(
		&version,
		&versionComment,
		&versionOS,
		&versionArch,
		&schema,
		&md.User,
		&catalog,
		&size,
	)
	if err != nil {
		return errw(err)
	}
	progress.Incr(ctx, 1)
	debugz.DebugSleep(ctx)

	md.Catalog = catalog.String
	if !catalog.Valid {
		md.Catalog = catalogDef
	}
	md.Name = schema.String
	md.Schema = schema.String
	md.FQName = md.Catalog
	if schema.String != "" {
		md.FQName += "." + schema.String
	}
	if size.Valid {
		md.Size = &size.Int64
	}
	md.DBVersion = version
	if srv, semverErr := parseServerVersion(md.DBVersion); semverErr != nil {
		lg.FromContext(ctx).Warn("Cannot derive db_semver from db_version",
			lga.Err, semverErr, lga.Version, md.DBVersion)
	} else {
		md.DBSemver = srv.semver
	}
	md.DBProduct = fmt.Sprintf("%s %s / %s (%s)", versionComment, version, versionOS, versionArch)
	return nil
}

// getDBProperties returns the db settings as observed via "SHOW VARIABLES".
func getDBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	log := lg.FromContext(ctx)

	rows, err := db.QueryContext(ctx, "SHOW VARIABLES")
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	m := map[string]any{}
	for rows.Next() {
		var name string
		var val string

		err = rows.Scan(&name, &val)
		if err != nil {
			return nil, errw(err)
		}

		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		// Narrow setting to bool or int if possible.
		var (
			v any = val
			i int
			b bool
		)
		if i, err = strconv.Atoi(val); err == nil {
			v = i
		} else if b, err = stringz.ParseBool(val); err == nil {
			v = b
		}

		m[name] = v
	}

	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	return m, nil
}

// getAllTblMetas returns Table for each table/view in db, without its row
// count (see setTableRowCounts). srv is the server's version, or the zero
// value if unknown. If tinyInt1Bool is true, a signed TINYINT(1) column is
// kind bool (see OptTinyint1As).
//
// It also returns, by table name, the columns whose default_value is to be
// set by setTablesExactDefaults. That's left to the caller, after the scan
// and the row counts have succeeded: see scanThenSetExactDefaults.
func getAllTblMetas(ctx context.Context, db sqlz.DB, srv serverVersion, tinyInt1Bool bool,
) ([]*metadata.Table, map[string][]exactDefault, error) {
	log := lg.FromContext(ctx)

	// GENERATION_EXPRESSION was added to information_schema.COLUMNS in MySQL 5.7.6.
	// On MySQL < 5.7.6, querying it produces ER_BAD_FIELD_ERROR (1054). In that
	// case we fall back to queryLegacy which omits the column; generated columns
	// did not exist before 5.7.6, so leaving Column.Generated/GeneratedExpr empty
	// is correct. COLLATION_NAME has been present since MySQL 4.x; no guard needed.
	//
	// The names are also compared, and sorted, as binary, because MariaDB and old
	// versions of MySQL ignore case when they compare names in information_schema,
	// although tables named Sales and sales can both exist. Without that, each table
	// gets the columns of both. The joins in getMySQLUniqueConstraints,
	// getMySQLForeignKeys and getMySQLIncomingFKs do the same.
	const query = `SELECT t.TABLE_SCHEMA, t.TABLE_NAME, t.TABLE_TYPE, t.TABLE_COMMENT,
       (DATA_LENGTH + INDEX_LENGTH) AS table_size,
       c.COLUMN_NAME, c.ORDINAL_POSITION, c.COLUMN_KEY, c.DATA_TYPE, c.COLUMN_TYPE,
       c.IS_NULLABLE, c.COLUMN_DEFAULT, c.COLUMN_COMMENT, c.EXTRA,
       c.CHARACTER_MAXIMUM_LENGTH, c.NUMERIC_PRECISION, c.NUMERIC_SCALE, c.DATETIME_PRECISION,
       c.CHARACTER_SET_NAME,
       COALESCE(c.GENERATION_EXPRESSION, '') AS generation_expression,
       COALESCE(c.COLLATION_NAME, '') AS collation_name
FROM information_schema.TABLES t
         LEFT JOIN information_schema.COLUMNS c
                   ON c.TABLE_CATALOG = t.TABLE_CATALOG
                       AND c.TABLE_SCHEMA = t.TABLE_SCHEMA
                       AND c.TABLE_NAME = t.TABLE_NAME
                       AND CAST(c.TABLE_NAME AS BINARY) = CAST(t.TABLE_NAME AS BINARY)
WHERE t.TABLE_SCHEMA = DATABASE()
ORDER BY c.TABLE_NAME ASC, CAST(c.TABLE_NAME AS BINARY) ASC, c.ORDINAL_POSITION ASC`

	const queryLegacy = `SELECT t.TABLE_SCHEMA, t.TABLE_NAME, t.TABLE_TYPE, t.TABLE_COMMENT,
       (DATA_LENGTH + INDEX_LENGTH) AS table_size,
       c.COLUMN_NAME, c.ORDINAL_POSITION, c.COLUMN_KEY, c.DATA_TYPE, c.COLUMN_TYPE,
       c.IS_NULLABLE, c.COLUMN_DEFAULT, c.COLUMN_COMMENT, c.EXTRA,
       c.CHARACTER_MAXIMUM_LENGTH, c.NUMERIC_PRECISION, c.NUMERIC_SCALE, c.DATETIME_PRECISION,
       c.CHARACTER_SET_NAME,
       COALESCE(c.COLLATION_NAME, '') AS collation_name
FROM information_schema.TABLES t
         LEFT JOIN information_schema.COLUMNS c
                   ON c.TABLE_CATALOG = t.TABLE_CATALOG
                       AND c.TABLE_SCHEMA = t.TABLE_SCHEMA
                       AND c.TABLE_NAME = t.TABLE_NAME
                       AND CAST(c.TABLE_NAME AS BINARY) = CAST(t.TABLE_NAME AS BINARY)
WHERE t.TABLE_SCHEMA = DATABASE()
ORDER BY c.TABLE_NAME ASC, CAST(c.TABLE_NAME AS BINARY) ASC, c.ORDINAL_POSITION ASC`

	//nolint:lll
	// Query results look like:
	// +------------+----------+----------+-------------+----------+-----------+----------------+----------+---------+--------------------+-----------+-----------------+--------------+---------------------------+
	// |TABLE_SCHEMA|TABLE_NAME|TABLE_TYPE|TABLE_COMMENT|table_size|COLUMN_NAME|ORDINAL_POSITION|COLUMN_KEY|DATA_TYPE|COLUMN_TYPE         |IS_NULLABLE|COLUMN_DEFAULT   |COLUMN_COMMENT|EXTRA                      |
	// +------------+----------+----------+-------------+----------+-----------+----------------+----------+---------+--------------------+-----------+-----------------+--------------+---------------------------+
	// |sakila      |actor     |BASE TABLE|             |32768     |actor_id   |1               |PRI       |smallint |smallint(5) unsigned|NO         |NULL             |              |auto_increment             |
	// |sakila      |actor     |BASE TABLE|             |32768     |first_name |2               |          |varchar  |varchar(45)         |NO         |NULL             |              |                           |
	// |sakila      |actor     |BASE TABLE|             |32768     |last_name  |3               |MUL       |varchar  |varchar(45)         |NO         |NULL             |              |                           |
	// |sakila      |actor     |BASE TABLE|             |32768     |last_update|4               |          |timestamp|timestamp           |NO         |CURRENT_TIMESTAMP|              |on update CURRENT_TIMESTAMP|
	// |sakila      |actor_info|VIEW      |VIEW         |NULL      |actor_id   |1               |          |smallint |smallint(5) unsigned|NO         |0                |              |                           |

	var (
		tblMetas                              []*metadata.Table
		schema                                string
		curTblName, curTblType, curTblComment sql.NullString
		curTblSize                            sql.NullInt64
		curTblMeta                            *metadata.Table

		// exactCols holds, by table name, the columns whose default_value is
		// set by setTablesExactDefaults.
		exactCols = map[string][]exactDefault{}
	)

	rows, err := db.QueryContext(ctx, query)
	hasGenExpr := true
	if err != nil {
		if !hasErrCode(err, errNumUnknownColumn) {
			return nil, nil, errw(err)
		}
		// MySQL < 5.7.6: GENERATION_EXPRESSION column is absent. Use legacy query.
		hasGenExpr = false
		rows, err = db.QueryContext(ctx, queryLegacy)
		if err != nil {
			return nil, nil, errw(err)
		}
	}
	defer sqlz.CloseRows(log, rows)

	for rows.Next() {
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		default:
		}

		var (
			colName, colNullable, colKey                     sql.NullString
			colBaseType, colColumnType, colComment, colExtra sql.NullString
			colGenExpr, colCollation, colCharset             sql.NullString
			m                                                colTypeMeta
		)
		var colPosition sql.NullInt64

		dest := []any{
			&schema, &curTblName, &curTblType, &curTblComment, &curTblSize, &colName, &colPosition,
			&colKey, &colBaseType, &colColumnType, &colNullable, &m.colDefault, &colComment, &colExtra,
			&m.charMaxLength, &m.numericPrecision, &m.numericScale, &m.datetimePrecision, &colCharset,
		}
		if hasGenExpr {
			dest = append(dest, &colGenExpr)
		}
		dest = append(dest, &colCollation)
		if err = rows.Scan(dest...); err != nil {
			return nil, nil, errw(err)
		}

		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		if !curTblName.Valid || !colName.Valid {
			// table may have been dropped during metadata collection
			log.Debug("Table not found during metadata collection")
			continue
		}

		if curTblMeta == nil || curTblMeta.Name != curTblName.String {
			// On our first time encountering a new table name, we create a new Table
			curTblMeta = &metadata.Table{
				Name:        curTblName.String,
				FQName:      schema + "." + curTblName.String,
				DBTableType: curTblType.String,
				TableType:   canonicalTableType(curTblType.String),
				Comment:     curTblComment.String,
			}

			if curTblSize.Valid {
				size := curTblSize.Int64
				curTblMeta.Size = &size
			}

			tblMetas = append(tblMetas, curTblMeta)
		}

		col := &metadata.Column{
			Name:     colName.String,
			Position: colPosition.Int64,
			Comment:  colComment.String,
		}

		col.Nullable, err = stringz.ParseBool(colNullable.String)
		if err != nil {
			return nil, nil, err
		}

		m.dataType, m.columnType, m.extra = colBaseType.String, colColumnType.String, colExtra.String
		m.charset = colCharset.String
		setTypeFields(ctx, col, &m, srv, tinyInt1Bool)
		if needsShowCreateDefault(&m, srv) && curTblMeta.TableType == sqlz.TableTypeTable {
			exactCols[curTblMeta.Name] = append(exactCols[curTblMeta.Name], m.exactDefault(col))
		}
		if strings.Contains(colKey.String, "PRI") {
			col.PrimaryKey = true
		}

		if strings.Contains(strings.ToLower(colExtra.String), "auto_increment") {
			col.AutoIncrement = true
		}
		col.Generated = colGenExpr.String != ""
		col.GeneratedExpr = colGenExpr.String
		col.Collation = colCollation.String

		curTblMeta.Columns = append(curTblMeta.Columns, col)
	}

	err = rows.Err()
	if err != nil {
		return nil, nil, errw(err)
	}

	// tblMetas may contain nil elements if we failed to get the row
	// count for the table (which can happen if the table is dropped
	// during the metadata collection process). So we filter out any
	// nil elements.
	tblMetas = lo.Reject(tblMetas, func(item *metadata.Table, _ int) bool {
		return item == nil
	})

	return tblMetas, exactCols, nil
}

// setTableRowCounts sets the RowCount of each table in tblMetas. If counts is
// driver.NoRowCounts, it leaves them nil, and makes no query.
func setTableRowCounts(ctx context.Context, db sqlz.DB, tblMetas []*metadata.Table, counts driver.RowCounts,
) error {
	if counts == driver.NoRowCounts {
		return nil
	}

	tblNames := make([]string, 0, len(tblMetas))
	for i := range tblMetas {
		tblNames = append(tblNames, tblMetas[i].Name)
	}

	mTblRowCounts, err := getTableRowCountsBatch(ctx, db, tblNames)
	if err != nil {
		return err
	}

	for i := range tblMetas {
		// The count is missing, and stays unknown, if the table was dropped
		// after it was listed.
		if count, ok := mTblRowCounts[tblMetas[i].Name]; ok {
			tblMetas[i].RowCount = &count
		}
	}
	return nil
}

// getTableRowCountsBatch invokes getTableRowCounts, but batches tblNames
// into chunks, because MySQL will error if the query becomes too large.
func getTableRowCountsBatch(ctx context.Context, db sqlz.DB, tblNames []string) (map[string]int64, error) {
	// TODO: What value should batchSize be?
	const batchSize = 100
	var (
		all     = map[string]int64{}
		batches = lo.Chunk(tblNames, batchSize)
	)

	for i := range batches {
		got, err := getTableRowCounts(ctx, db, batches[i])
		if err != nil {
			return nil, err
		}

		maps.Copy(all, got)
	}

	return all, nil
}

// getTableRowCounts returns a map of table name to count of rows
// in that table, as returned by "SELECT COUNT(*) FROM tblName".
// If a table does not exist, the error is logged, but then
// disregarded, as it's possible that a table can be deleted during
// the operation. Thus the length of the returned map may be less
// than len(tblNames).
func getTableRowCounts(ctx context.Context, db sqlz.DB, tblNames []string) (map[string]int64, error) {
	log := lg.FromContext(ctx)

	var rows *sql.Rows
	var err error

	for {
		if len(tblNames) == 0 {
			return map[string]int64{}, nil
		}

		var qb strings.Builder
		for i := 0; i < len(tblNames); i++ {
			if i > 0 {
				qb.WriteString("\nUNION ALL\n")
			}
			// Use the index, because MySQL could return the name changed: a backslash in a
			// string is an escape.
			fmt.Fprintf(&qb, "SELECT %d AS i, COUNT(*) AS rc FROM %s", i, stringz.BacktickQuote(tblNames[i]))
		}

		query := qb.String()
		rows, err = db.QueryContext(ctx, query)
		if err == nil {
			// The query is good, continue below.
			break
		}

		err = errw(err)
		if errz.Has[*driver.NotExistError](err) {
			// Sometimes a table can get deleted during the operation. If so,
			// we just remove that table from the list, and try again.
			// We could also do this entire thing in a transaction, but where's
			// the fun in that...
			schema, tblName, ok := extractTblNameFromNotExistErr(err)
			if ok && tblName != "" {
				remaining := lo.Without(tblNames, tblName)
				if len(remaining) < len(tblNames) {
					log.Warn("Table doesn't exist, will try again without that table",
						lga.Schema, schema, lga.Table, tblName)
					tblNames = remaining
					continue
				}
				// The name isn't in the list. It's wrong if the message isn't in
				// English, or if the schema's name has a dot. The same query would
				// only fail again.
			}
		}
		return nil, err
	}

	defer sqlz.CloseRows(log, rows)

	var (
		m     = make(map[string]int64, len(tblNames))
		i     int
		count int64
	)
	for rows.Next() {
		if err = rows.Scan(&i, &count); err != nil {
			return nil, errw(err)
		}
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		m[tblNames[i]] = count
	}

	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	return m, nil
}

// extractTblNameFromNotExistErr is a filthy hack to extract schema
// and table from err 1146 (table doesn't exist).
func extractTblNameFromNotExistErr(err error) (schema, table string, ok bool) {
	if err == nil {
		return "", "", false
	}

	var e *mysql.MySQLError
	if !errors.As(err, &e) {
		return "", "", false
	}

	if e.Number != errNumTableNotExist {
		return "", "", false
	}

	s := strings.TrimSuffix(strings.TrimPrefix(e.Message, "Table '"), "' doesn't exist")

	if s == "" {
		return "", "", false
	}

	if schema, table, ok = strings.Cut(s, "."); ok {
		return schema, table, ok
	}

	return "", "", false
}

// newInsertMungeFunc is lifted from driver.DefaultInsertMungeFunc.
func newInsertMungeFunc(destTbl string, destMeta record.Meta) driver.InsertMungeFunc {
	return func(rec record.Record) error {
		if len(rec) != len(destMeta) {
			return errz.Errorf("insert record has %d vals but dest table %s has %d cols (%s)",
				len(rec), destTbl, len(destMeta), strings.Join(destMeta.Names(), ","))
		}

		for i := range rec {
			nullable, _ := destMeta[i].Nullable()
			if rec[i] == nil && !nullable {
				mungeSetZeroValue(i, rec, destMeta)
				continue
			}

			if destMeta[i].Kind() == kind.Text {
				// text doesn't need our help
				continue
			}

			// The dest col kind is something other than text, let's inspect
			// the actual value and check its type.
			switch val := rec[i].(type) {
			default:
				continue
			case string:
				if val == "" {
					if nullable {
						rec[i] = nil
					} else {
						mungeSetZeroValue(i, rec, destMeta)
					}
				}
				// else we let the DB figure it out

			case *string:
				if *val == "" {
					if nullable {
						rec[i] = nil
					} else {
						mungeSetZeroValue(i, rec, destMeta)
					}
				}

				// string is non-empty
				if destMeta[i].Kind() == kind.Datetime {
					// special handling for datetime
					mungeSetDatetimeFromString(*val, i, rec)
				}

				// else we let the DB figure it out
			}
		}
		return nil
	}
}

// datetimeLayouts are layouts attempted with time.Parse to
// try to give mysql a time.Time instead of string.
var datetimeLayouts = []string{time.RFC3339Nano, time.RFC3339}

// mungeSetDatetimeFromString attempts to parse s into time.Time and
// sets rec[i] to that value. If unable to parse, rec is unchanged,
// and it's up to mysql to deal with the text.
func mungeSetDatetimeFromString(s string, i int, rec []any) {
	var t time.Time
	var err error

	for _, layout := range datetimeLayouts {
		t, err = time.Parse(layout, s)
		if err == nil {
			rec[i] = t
			return
		}
	}
}

// mungeSetZeroValue is invoked when rec[i] is nil, but
// destMeta[i] is not nullable.
func mungeSetZeroValue(i int, rec []any, destMeta record.Meta) {
	// REVISIT: do we need to do special handling for kind.Datetime
	//  and kind.Time (e.g. "00:00" for time)?
	z := reflect.Zero(destMeta[i].ScanType()).Interface()
	rec[i] = z
}

// getMySQLCheckConstraints returns the CHECK constraints declared on tables in
// the current database. If tblName is empty, constraints for every table are
// returned; otherwise only constraints on tblName are returned. srv is the
// server's version, or the zero value if unknown.
//
// Graceful degradation: information_schema.CHECK_CONSTRAINTS was added in
// MySQL 8.0.16. On older MySQL or some MariaDB variants the table is absent
// and the query returns error 1146. In that case an empty slice is returned
// (no error) so that inspect degrades silently rather than failing.
//
// MySQL requires a CHECK constraint's name to be unique within its schema,
// and its CHECK_CONSTRAINTS has no TABLE_NAME column, so the table comes from
// a join to TABLE_CONSTRAINTS on the name. MariaDB requires the name to be
// unique only within its table: two tables can each have a constraint c1,
// and a JSON column's implicit json_valid constraint is named after the
// column. Some MariaDB releases, 11.8.8 among them, also let a column
// constraint and a table constraint on one table share a name. No join on the
// name is right for those, but MariaDB's CHECK_CONSTRAINTS has TABLE_NAME
// itself, so on MariaDB it's read on its own. If that query finds no
// TABLE_NAME column, the server is taken to be MySQL after all, and the join
// is used.
func getMySQLCheckConstraints(ctx context.Context, db sqlz.DB, srv serverVersion, tblName string,
) ([]*metadata.CheckConstraint, error) {
	log := lg.FromContext(ctx)

	const queryMariaDB = `SELECT cc.TABLE_NAME, cc.CONSTRAINT_NAME, cc.CHECK_CLAUSE
FROM information_schema.CHECK_CONSTRAINTS cc
WHERE cc.CONSTRAINT_SCHEMA = DATABASE()`
	const queryMySQL = `SELECT tc.TABLE_NAME, cc.CONSTRAINT_NAME, cc.CHECK_CLAUSE
FROM information_schema.CHECK_CONSTRAINTS cc
JOIN information_schema.TABLE_CONSTRAINTS tc
  ON  tc.CONSTRAINT_SCHEMA = cc.CONSTRAINT_SCHEMA
  AND tc.CONSTRAINT_NAME   = cc.CONSTRAINT_NAME
WHERE tc.CONSTRAINT_TYPE = 'CHECK'
  AND cc.CONSTRAINT_SCHEMA = DATABASE()`

	query := func(base, tblCol string) (string, []any) {
		var args []any
		if tblName != "" {
			base += ` AND ` + tblCol + ` = ?`
			args = append(args, tblName)
		}
		// CHECK_CLAUSE breaks a tie between two constraints of one name.
		return base + ` ORDER BY ` + tblCol + `, cc.CONSTRAINT_NAME, cc.CHECK_CLAUSE`, args
	}

	var rows *sql.Rows
	var err error
	if srv.mariaDB {
		q, args := query(queryMariaDB, "cc.TABLE_NAME")
		rows, err = db.QueryContext(ctx, q, args...)
	}
	if !srv.mariaDB || hasErrCode(err, errNumUnknownColumn) {
		q, args := query(queryMySQL, "tc.TABLE_NAME")
		rows, err = db.QueryContext(ctx, q, args...)
	}
	if err != nil {
		// CHECK_CONSTRAINTS is absent in MySQL < 8.0.16 and some MariaDB
		// variants. Return empty slice rather than failing the inspect.
		// (MySQL 8.0 reports 1146; MySQL 5.6 reports 1109.)
		if isMissingInfoSchemaTable(err) {
			return nil, nil
		}
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	var checks []*metadata.CheckConstraint
	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		cc := &metadata.CheckConstraint{}
		if err = rows.Scan(&cc.Table, &cc.Name, &cc.Clause); err != nil {
			return nil, errw(err)
		}
		checks = append(checks, cc)
	}
	return checks, errw(rows.Err())
}

// getMySQLTriggers returns the triggers declared on tables in the current
// database. If tblName is empty, triggers for every table are returned;
// otherwise only triggers on tblName are returned.
//
// MySQL has no enabled/disabled state for individual triggers, so the
// Enabled field is always left nil.
func getMySQLTriggers(ctx context.Context, db sqlz.DB, tblName string) ([]*metadata.Trigger, error) {
	log := lg.FromContext(ctx)

	query := `SELECT EVENT_OBJECT_TABLE, TRIGGER_NAME, ACTION_TIMING,
       EVENT_MANIPULATION, ACTION_STATEMENT
FROM information_schema.TRIGGERS
WHERE TRIGGER_SCHEMA = DATABASE()`
	var args []any
	if tblName != "" {
		query += ` AND EVENT_OBJECT_TABLE = ?`
		args = append(args, tblName)
	}
	query += ` ORDER BY EVENT_OBJECT_TABLE, TRIGGER_NAME`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	var triggers []*metadata.Trigger
	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		var tbl, name, timing, event, definition string
		if err = rows.Scan(&tbl, &name, &timing, &event, &definition); err != nil {
			return nil, errw(err)
		}
		// MySQL has no per-trigger enabled/disabled state; Enabled stays nil.
		triggers = append(triggers, &metadata.Trigger{
			Name:       name,
			Table:      tbl,
			Timing:     timing,
			Events:     []string{event},
			Definition: definition,
		})
	}
	return triggers, errw(rows.Err())
}

// getMySQLViewDefinitions returns a map of view name → defining SQL for
// views in the current database. If tblName is non-empty, only that view
// is returned; passing an empty tblName returns all views.
func getMySQLViewDefinitions(ctx context.Context, db sqlz.DB, tblName string) (map[string]string, error) {
	log := lg.FromContext(ctx)

	query := `SELECT TABLE_NAME, VIEW_DEFINITION
FROM information_schema.VIEWS
WHERE TABLE_SCHEMA = DATABASE()`
	var args []any
	if tblName != "" {
		query += ` AND TABLE_NAME = ?`
		args = append(args, tblName)
	}

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	defs := map[string]string{}
	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		var (
			name string
			def  sql.NullString
		)
		if err = rows.Scan(&name, &def); err != nil {
			return nil, errw(err)
		}
		defs[name] = strings.TrimSpace(def.String)
	}
	return defs, errw(rows.Err())
}

// Values of information_schema.TABLES.TABLE_TYPE.
const (
	tableTypeBase = "BASE TABLE"
	tableTypeView = "VIEW"

	// tableTypeSystemVersioned is a MariaDB table that keeps the history of its
	// rows.
	tableTypeSystemVersioned = "SYSTEM VERSIONED"
)

// canonicalTableType returns the canonical name for a TABLE_TYPE that is a
// table or view, or the empty string for any other, such as SEQUENCE.
func canonicalTableType(dbType string) string {
	switch dbType {
	default:
		return ""
	case tableTypeBase, tableTypeSystemVersioned:
		return sqlz.TableTypeTable
	case tableTypeView:
		return sqlz.TableTypeView
	}
}

// semverRx matches a leading dotted-numeric version token (up to three parts),
// e.g. the "8.0.36" in MySQL's "8.0.36-0ubuntu0.22.04.1".
var semverRx = regexp.MustCompile(`^v?(\d+(?:\.\d+){0,2})`)

// serverVersion is a MySQL or MariaDB server's version, parsed from its
// @@version string by parseServerVersion.
type serverVersion struct {
	// semver is the canonical semver, such as "v8.0.36".
	semver string

	// mariaDB is true if the server is MariaDB. See IsMariaDB.
	mariaDB bool
}

// IsMariaDB reports whether version, a server's @@version string, is a
// MariaDB server's. MariaDB's version string names it, as in
// "12.3.4-MariaDB-ubu2404"; MySQL's doesn't.
//
// The version string, not the version number, tells the engines apart.
// MariaDB's version numbers start at 10, a range MySQL hasn't used yet, but
// MySQL could reach 10 too.
func IsMariaDB(version string) bool {
	return strings.Contains(version, "MariaDB")
}

// parseServerVersion parses a MySQL or MariaDB @@version string. The semver
// is canonical (e.g. "v8.0.36"), comparable via golang.org/x/mod/semver.
//
// Vanilla MySQL: "8.0.36-0ubuntu0.22.04.1" -> "v8.0.36".
// MariaDB:       "5.5.5-10.6.4-MariaDB"    -> "v10.6.4". The leading "5.5.5-" is
// a replication-protocol sentinel, not the real version, so it is stripped only
// for MariaDB. Modern MariaDB ("10.11.2-MariaDB-...") has no sentinel and parses
// directly. Vanilla MySQL can genuinely be version 5.5.5 (e.g. "5.5.5-log"), so
// the sentinel must not be stripped for non-MariaDB versions.
func parseServerVersion(raw string) (serverVersion, error) {
	s := strings.TrimSpace(raw)
	mariaDB := IsMariaDB(s)
	// MariaDB prepends a "5.5.5-" replication-protocol sentinel to @@version
	// (e.g. "5.5.5-10.6.4-MariaDB"); strip it only for MariaDB, since "5.5.5"
	// is itself a valid MySQL version that must not be trimmed.
	if mariaDB {
		s = strings.TrimPrefix(s, "5.5.5-")
	}
	m := semverRx.FindStringSubmatch(s)
	if m == nil {
		return serverVersion{}, errz.Errorf("no semver in mysql version string: %q", raw)
	}
	v := semver.Canonical("v" + m[1])
	if !semver.IsValid(v) {
		return serverVersion{}, errz.Errorf("invalid mysql semver %q from %q", v, raw)
	}
	return serverVersion{semver: v, mariaDB: mariaDB}, nil
}

// serverVersion returns the server's version.
func (d *driveri) serverVersion(ctx context.Context, db sqlz.DB) (serverVersion, error) {
	var raw string
	if err := db.QueryRowContext(ctx, "SELECT @@GLOBAL.version").Scan(&raw); err != nil {
		return serverVersion{}, errw(err)
	}
	return parseServerVersion(raw)
}

// DBSemver implements driver.SQLDriver.
func (d *driveri) DBSemver(ctx context.Context, db sqlz.DB) (string, error) {
	srv, err := d.serverVersion(ctx, db)
	if err != nil {
		return "", err
	}
	return srv.semver, nil
}

// This driver serves both MySQL and MariaDB, which gained several features
// at different versions. The supportsXxx helpers below encapsulate that split
// so callers gate on capability rather than a raw MySQL-numbered compare
// (which would misjudge MariaDB). An empty or otherwise invalid version
// (undeterminable) compares below every threshold via semver.Compare, so each
// helper returns false and callers fall back to the form valid on all versions.
// See issue #973.

// supportsCastAsDouble reports whether the server at v, a canonical semver,
// supports CAST(... AS DOUBLE), added to CAST()/CONVERT() in MySQL 8.0.17 and
// MariaDB 10.4.0. Below that, a query must promote to DOUBLE another way (e.g.
// "expr + 0e0").
//
// v comes from the render context, which holds only the semver, so a version
// of 10.x or later is taken to be MariaDB's. On a MySQL 10.0 to 10.3 server,
// that would only pick the fallback, which works on every version.
func supportsCastAsDouble(v string) bool {
	if semver.Compare(v, "v10.0.0") >= 0 { // MariaDB
		return semver.Compare(v, "v10.4.0") >= 0
	}
	return semver.Compare(v, "v8.0.17") >= 0 // MySQL
}

// supportsRenameColumn reports whether server srv supports
// ALTER TABLE ... RENAME COLUMN, added in MySQL 8.0.0 and MariaDB 10.5.2. Below
// that, a rename must go through CHANGE COLUMN (restating the column definition).
func supportsRenameColumn(srv serverVersion) bool {
	if srv.mariaDB {
		return semver.Compare(srv.semver, "v10.5.2") >= 0
	}
	return semver.Compare(srv.semver, "v8.0.0") >= 0 // MySQL
}

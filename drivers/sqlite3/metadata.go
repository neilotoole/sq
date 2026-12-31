package sqlite3

import "C"
import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/core/debugz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// recordMetaFromColumnTypes returns record.Meta for colTypes.
func recordMetaFromColumnTypes(ctx context.Context, colTypes []*sql.ColumnType, kindHints map[int]kind.Kind,
) (record.Meta, error) {
	// kindHints carries forced result-column kinds recorded during rendering
	// (e.g. sum() pinned to kind.Decimal). SQLite reports no usable type for
	// such expressions, so without a hint they would be surfaced as int/float
	// from the scanned value. See issue #839.
	sColTypeData := make([]*record.ColumnTypeData, len(colTypes))
	ogColNames := make([]string, len(colTypes))
	for i, colType := range colTypes {
		// sqlite is very forgiving at times, e.g. execute
		// a query with a non-existent column name.
		// This can manifest as an empty db type name. This also
		// happens for functions such as COUNT(*).
		dbTypeName := colType.DatabaseTypeName()

		knd := kindFromDBTypeName(ctx, colType.Name(), dbTypeName, colType.ScanType())
		if hint, ok := kindHints[i]; ok {
			// Force the renderer-pinned kind. setScanType derives the scan
			// target from the kind, so kind.Decimal yields a decimal scan.
			knd = hint
		}
		colTypeData := record.NewColumnTypeData(colType, knd)

		// It's necessary to explicitly set the scan type because
		// the backing driver doesn't set it for whatever reason.
		setScanType(ctx, colTypeData) // REVISIT: Legacy? Do we still need this?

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

// setScanType ensures colTypeData.ScanType is set appropriately.
// If the scan type is nil, a scan type will be set based upon
// the col kind. The scan type can be nil in the case where rows.ColumnTypes
// was invoked before rows.Next (this is necessary for an empty table).
//
// If the scan type is NOT a sql.NullTYPE, the corresponding sql.NullTYPE will
// be set.
func setScanType(ctx context.Context, colType *record.ColumnTypeData) {
	scanType, knd := colType.ScanType, colType.Kind

	if scanType != nil {
		// If the scan type is already set, ensure it's sql.NullTYPE.
		switch scanType {
		default:
			// If it's not one of these types, we use "any".
			colType.ScanType = sqlz.RTypeAny
		case sqlz.RTypeInt64:
			colType.ScanType = sqlz.RTypeNullInt64
		case sqlz.RTypeFloat64:
			colType.ScanType = sqlz.RTypeNullFloat64
		case sqlz.RTypeString:
			colType.ScanType = sqlz.RTypeNullString
		case sqlz.RTypeBool:
			colType.ScanType = sqlz.RTypeNullBool
		case sqlz.RTypeTime:
			colType.ScanType = sqlz.RTypeNullTime
		case sqlz.RTypeBytes:
			// no need to change if it's []byte
		}
	}

	switch knd { //nolint:exhaustive
	default:
		// Shouldn't happen?
		lg.FromContext(ctx).Warn(
			"Unknown kind for col",
			lga.Col, colType.Name,
			lga.DBType, colType.DatabaseTypeName,
		)
		scanType = sqlz.RTypeAny

	case kind.Text:
		scanType = sqlz.RTypeNullString

	case kind.Decimal:
		scanType = sqlz.RTypeNullDecimal
	case kind.Int:
		scanType = sqlz.RTypeNullInt64

	case kind.Bool:
		scanType = sqlz.RTypeNullBool

	case kind.Float:
		scanType = sqlz.RTypeNullFloat64

	case kind.Bytes:
		scanType = sqlz.RTypeBytes

	case kind.Datetime:
		scanType = rtypeNullTime

	case kind.Date:
		scanType = rtypeNullTime

	case kind.Time:
		scanType = sqlz.RTypeNullString

	case kind.UUID:
		// go-sqlite3 scans both TEXT and BLOB into sql.NullString, so
		// leave the scan type open and let the driver distinguish them.
		scanType = sqlz.RTypeAny
	}

	colType.ScanType = scanType
}

// kindFromDBTypeName determines the kind.Kind from the database
// type name. For example, "VARCHAR(64)" -> kind.Text.
//
// See: https://www.sqlite.org/datatype3.html#determination_of_column_affinity
//
// The scanType arg may be nil (it may not be available to the caller). When
// non-nil it may be used to determine ambiguous cases. For example, dbTypeName
// is empty string for "COUNT(*)".
func kindFromDBTypeName(ctx context.Context, colName, dbTypeName string, scanType reflect.Type) kind.Kind {
	log := lg.FromContext(ctx)
	if dbTypeName == "" {
		// dbTypeName can be empty for functions such as COUNT() etc.
		// But we can infer the type from scanType (if non-nil).
		if scanType == nil {
			// According to the SQLite3 docs:
			//
			//   3. If the declared type for a column contains the
			//      string "BLOB" or **if no type is specified** then the
			//      column has affinity BLOB.
			//
			// However, I'm not certain how significant that claim is. It
			// might be more appropriate to return kind.Unknown here.
			return kind.Bytes
		}

		switch scanType {
		default:
			return kind.Unknown
		case sqlz.RTypeInt64:
			return kind.Int
		case sqlz.RTypeFloat64:
			return kind.Float
		case sqlz.RTypeString:
			return kind.Text
		case sqlz.RTypeBytes:
			return kind.Bytes
		}
	}

	var knd kind.Kind
	dbTypeName = strings.ToUpper(dbTypeName)

	// See the examples of type names in the sqlite docs linked above.
	// Given variations such as VARCHAR(255), we first trim the parens
	// parts. Thus VARCHAR(255) becomes VARCHAR.
	i := strings.IndexRune(dbTypeName, '(')
	if i > 0 {
		dbTypeName = dbTypeName[0:i]
	}

	// SQLite reports a multi-word declared type as written, so collapse
	// its whitespace. Thus "UUID  TEXT " becomes "UUID TEXT".
	dbTypeName = strings.Join(strings.Fields(dbTypeName), " ")

	// Try direct matches against common type names
	switch dbTypeName {
	case "INT", "INTEGER", "TINYINT", "SMALLINT", "MEDIUMINT", "BIGINT", "UNSIGNED BIG INT", "INT2", "INT8":
		knd = kind.Int
	case "REAL", "DOUBLE", "DOUBLE PRECISION", "FLOAT":
		knd = kind.Float
	case "DECIMAL":
		knd = kind.Decimal
	case "TEXT", "CHARACTER", "VARCHAR", "VARYING CHARACTER", "NCHAR", "NATIVE CHARACTER", "NVARCHAR", "CLOB":
		knd = kind.Text
	case "BLOB":
		knd = kind.Bytes
	case "UUID", "UUID TEXT":
		// sq creates a kind.UUID column as UUID TEXT, which has TEXT
		// affinity. A column declared plain UUID has NUMERIC affinity.
		knd = kind.UUID
	case "DATETIME", "TIMESTAMP":
		knd = kind.Datetime
	case "DATE":
		knd = kind.Date
	case "TIME":
		knd = kind.Time
	case "BOOLEAN":
		knd = kind.Bool
	case "NUMERIC":
		// NUMERIC is problematic. It could be an int, float, big decimal, etc.
		// kind.Decimal is safest as it can accept any numeric value.
		knd = kind.Decimal
	}

	// If we have a match, return now.
	if knd != kind.Unknown {
		return knd
	}

	// We didn't find an exact match, we'll use the Affinity rules
	// per the SQLite link provided earlier, noting that we default
	// to kind.Text (the docs specify default affinity NUMERIC, which
	// sq handles as kind.Text).
	switch {
	default:
		knd = kind.Unknown
		log.Warn(
			"Unknown SQLite database column type: using alt",
			lga.DBType, dbTypeName,
			lga.Col, colName,
			lga.Kind, knd,
		)
	case strings.Contains(dbTypeName, "INT"):
		knd = kind.Int
	case strings.Contains(dbTypeName, "TEXT"),
		strings.Contains(dbTypeName, "CHAR"),
		strings.Contains(dbTypeName, "CLOB"):
		knd = kind.Text
	case strings.Contains(dbTypeName, "BLOB"):
		knd = kind.Bytes
	case strings.Contains(dbTypeName, "REAL"),
		strings.Contains(dbTypeName, "FLOA"),
		strings.Contains(dbTypeName, "DOUB"):
		knd = kind.Float
	}

	return knd
}

// DBTypeForKind returns the database type for kind.
// For example: Int --> INTEGER.
func DBTypeForKind(knd kind.Kind) string {
	switch knd {
	default:
		panic(fmt.Sprintf("unknown kind {%s}", knd))
	case kind.Text, kind.Null, kind.Unknown:
		return "TEXT"
	case kind.Int:
		return "INTEGER"
	case kind.Float:
		return "REAL"
	case kind.Bytes:
		return "BLOB"
	case kind.Decimal:
		return "NUMERIC"
	case kind.Bool:
		return "BOOLEAN"
	case kind.Datetime:
		return "DATETIME"
	case kind.Date:
		return "DATE"
	case kind.Time:
		return "TIME"
	case kind.UUID:
		// The declared type contains TEXT, so that the column has TEXT
		// affinity, and SQLite stores a non-UUID value such as 00123
		// unchanged, rather than as the integer 123. A declared type of
		// plain UUID would have NUMERIC affinity.
		return "UUID TEXT"
	}
}

// noPKIndexExpr returns a SQL expression that is true when the table named by
// tblExpr (a bound parameter or a column reference) has no primary key index.
//
// SQLite allows NULL in a primary key column unless the column is declared NOT
// NULL, with one exception: a rowid alias (an INTEGER PRIMARY KEY column of a
// rowid table) can never be NULL, yet pragma_table_xinfo still reports
// notnull=0 for it. SQLite builds a primary key index (origin "pk" in
// pragma_index_list) for every primary key except a rowid alias, so a primary
// key column of a table with no such index is the rowid alias. This defers to
// SQLite's own rules rather than re-deriving them from the declared type,
// which has edge cases: "INT PRIMARY KEY" and the column-constraint form
// "INTEGER PRIMARY KEY DESC" are not rowid aliases, while the table-constraint
// form "PRIMARY KEY (id DESC)" is.
func noPKIndexExpr(tblExpr string) string {
	return "NOT EXISTS (SELECT 1 FROM pragma_index_list(" + tblExpr + ") WHERE origin = 'pk')"
}

// getTableMetadata returns metadata for tblName in db. If tblName is a virtual
// table or view that can't be read, [metadata.Table.Error] is set.
func getTableMetadata(ctx context.Context, db sqlz.DB, tblName string, counts driver.RowCounts,
) (*metadata.Table, error) {
	tblMeta, err := getReadableTableMetadata(ctx, db, tblName, counts)
	if err == nil {
		return tblMeta, nil
	}
	unreadable, unreadableErr := getUnreadableTable(ctx, db, tblName, err)
	if unreadableErr != nil || unreadable != nil {
		return unreadable, unreadableErr
	}
	return nil, err
}

// getReadableTableMetadata implements [getTableMetadata] for a table that can be
// read. If a query of the table fails, it returns the error.
func getReadableTableMetadata(ctx context.Context, db sqlz.DB, tblName string, counts driver.RowCounts,
) (*metadata.Table, error) {
	log := lg.FromContext(ctx)
	tblMeta := &metadata.Table{Name: tblName}
	// Note that there's no easy way of getting the physical size of
	// a table, so tblMeta.Size remains nil.

	// But we can get the row count and table type ("table" or "view").
	// The table name is bound as a query parameter where it appears in
	// string-literal position: interpolating it with Go's %q resolved a
	// double-quoted token as an identifier first, so a table named after
	// a sqlite_master column (name, type, sql) produced a tautology, and
	// a name containing a double quote got Go backslash escaping, which
	// SQLite rejects (gh777). In identifier position (FROM),
	// stringz.DoubleQuote applies proper SQLite quoting, doubling any
	// embedded double quote.
	// The type filter matters: a trigger (or index) may share a table's
	// name in sqlite_master, and without the filter the first matching
	// row could misreport the table's type.
	// Resolve the catalog name case-insensitively, like SQLite identifiers,
	// and use its stored spelling for subsequent metadata lookups.
	const tpl = `SELECT
%s,
(SELECT name FROM sqlite_master WHERE name = ? COLLATE NOCASE AND type IN ('table','view') LIMIT 1),
(SELECT type FROM sqlite_master WHERE name = ? COLLATE NOCASE AND type IN ('table','view') LIMIT 1),
(SELECT 1 FROM sqlite_master WHERE name = ? COLLATE NOCASE
 AND type = 'table' AND substr("sql",0,21) == 'CREATE VIRTUAL TABLE') AS is_virtual,
(SELECT name FROM pragma_database_list ORDER BY seq LIMIT 1)`

	countExpr := "(SELECT COUNT(*) FROM " + stringz.DoubleQuote(tblMeta.Name) + ")"
	if counts == driver.NoRowCounts {
		// The count is never run, but SQLite still looks up the table, so the
		// query fails in the same way if the table doesn't exist, if it's a view
		// of a table that doesn't, or if it's a virtual table that can't be
		// opened.
		countExpr = "CASE WHEN 0 THEN " + countExpr + " ELSE -1 END"
	}

	var schema string
	var catalogName, dbTableType sql.NullString
	var isVirtualTbl sql.NullBool
	query := fmt.Sprintf(tpl, countExpr)
	err := db.QueryRowContext(ctx, query, tblMeta.Name, tblMeta.Name, tblMeta.Name).
		Scan(&tblMeta.RowCount, &catalogName, &dbTableType, &isVirtualTbl, &schema)
	if err != nil {
		return nil, errw(err)
	}
	if !catalogName.Valid || !dbTableType.Valid {
		return nil, driver.NewNotExistError(errz.Errorf("sqlite3: table {%s} not found", tblName), "")
	}
	tblMeta.Name = catalogName.String
	tblMeta.DBTableType = dbTableType.String
	progress.Incr(ctx, 1)

	switch {
	case isVirtualTbl.Valid && isVirtualTbl.Bool:
		tblMeta.TableType = sqlz.TableTypeVirtual
	case tblMeta.DBTableType == sqlz.TableTypeView:
		tblMeta.TableType = sqlz.TableTypeView
	case tblMeta.DBTableType == sqlz.TableTypeTable:
		tblMeta.TableType = sqlz.TableTypeTable
	default:
	}

	tblMeta.FQName = schema + "." + tblMeta.Name

	// cid	name		type		notnull	dflt_value	pk	hidden
	// 0	actor_id	INT			1		<null>		1	0
	// 1	film_id		INT			1		<null>		2	0
	// 2	last_update	TIMESTAMP	1		<null>		0	0
	// pragma_table_xinfo is used (rather than table_info) because it also
	// reports generated columns, which table_info omits entirely; its
	// hidden field is 0 for an ordinary column, 1 for a virtual-table
	// hidden column (skipped, to match table_info's user-visible set),
	// 2 for a VIRTUAL generated column, and 3 for a STORED one.
	// The table-valued pragma function takes the table name as a bound
	// parameter, eliminating an interpolated quoting site (gh777).
	// The trailing column reports whether the table has no primary key
	// index; see noPKIndexExpr.
	query = `SELECT cid, name, type, "notnull", dflt_value, pk, hidden, ` +
		noPKIndexExpr("?") + ` FROM pragma_table_xinfo(?)`
	rows, err := db.QueryContext(ctx, query, tblMeta.Name, tblMeta.Name)
	if err != nil {
		return nil, errw(err)
	}

	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		col := &metadata.Column{}
		var notnull, hidden int64
		var noPKIndex bool
		defaultValue := &sql.NullString{}
		pkValue := &sql.NullInt64{}
		err = rows.Scan(&col.Position, &col.Name, &col.ColumnType, &notnull, defaultValue, pkValue, &hidden, &noPKIndex)
		if err != nil {
			sqlz.CloseRows(log, rows)
			return nil, errw(err)
		}
		// cid counts from 0, but Position counts from 1, as on the other
		// drivers (gh1570).
		col.Position++

		if hidden == 1 {
			// Virtual-table hidden column: excluded from inspect to match
			// the user-visible column set that pragma_table_info reports.
			continue
		}
		col.Generated = hidden == 2 || hidden == 3

		col.PrimaryKey = pkValue.Int64 > 0 // pkVal can be 0,1,2 etc.
		col.BaseType, col.TypeParams = sqlparser.ColumnTypeFields(col.ColumnType)
		isRowidAlias := col.PrimaryKey && noPKIndex
		col.Nullable = notnull == 0 && !isRowidAlias
		col.DefaultValue = defaultValue.String
		if col.ColumnType != "" {
			col.Kind = kindFromDBTypeName(ctx, col.Name, col.ColumnType, nil)
		}

		tblMeta.Columns = append(tblMeta.Columns, col)
	}

	err = rows.Err()
	sqlz.CloseRows(log, rows)
	if err != nil {
		return nil, errw(err)
	}

	if err = populateUntypedColumns(ctx, db, tblMeta); err != nil {
		return nil, err
	}

	// The CREATE DDL in sqlite_master drives the metadata that SQLite
	// exposes nowhere else: view definitions, CHECK constraints,
	// AUTOINCREMENT, and generated-column expressions.
	ddl, err := getTableDDL(ctx, db, tblMeta.Name)
	if err != nil {
		return nil, err
	}
	if tblMeta.TableType == sqlz.TableTypeView {
		tblMeta.ViewDefinition = ddl
	}

	// Triggers attach to both tables and views (INSTEAD OF triggers).
	tblMeta.Triggers, err = getTableTriggers(ctx, db, tblMeta.Name)
	if err != nil {
		return nil, err
	}

	// Any kind of table can be the target of a foreign key declaration: SQLite
	// doesn't check the target until a row is written.
	incoming, err := getTableIncomingFKs(ctx, db, tblMeta.Name)
	if err != nil {
		return nil, err
	}

	// pragma_foreign_key_list / pragma_index_list are only meaningful
	// for real tables: views have no FKs or indexes, and SQLite
	// virtual tables (FTS5, r-tree, etc.) can error on these pragmas
	// depending on the module. Mirror the same guard the source-level
	// path uses in getAllTableMetadata.
	if tblMeta.TableType != sqlz.TableTypeTable {
		tblMeta.FK = metadata.NewFKGroup(nil, incoming)
		return tblMeta, nil
	}

	applyTableDDLMetadata(ctx, ddl, tblMeta)

	outgoing, err := getTableForeignKeys(ctx, db, tblMeta.Name)
	if err != nil {
		return nil, err
	}
	tblMeta.FK = metadata.NewFKGroup(outgoing, incoming)

	tblMeta.UniqueConstraints, tblMeta.Indexes, err = getTableIndexes(ctx, db, tblMeta.Name)
	if err != nil {
		return nil, err
	}

	return tblMeta, nil
}

// getTableIndexes returns the unique constraints and the physical
// indexes declared on tblName, using SQLite's pragma_index_list and
// pragma_index_info. Unique constraints are derived from index_list
// rows whose origin is 'u' (CREATE TABLE ... UNIQUE / ALTER TABLE ADD
// CONSTRAINT ... UNIQUE); PK-backing indexes have origin 'pk'; manual
// CREATE INDEX statements have origin 'c'.
//
// Returns (uniqueConstraints, indexes, error). Both slices may be nil
// for tables without any constraints/indexes.
func getTableIndexes(ctx context.Context, db sqlz.DB, tblName string) (
	[]*metadata.UniqueConstraint, []*metadata.Index, error,
) {
	log := lg.FromContext(ctx)

	// pragma_index_list returns: seq, name, unique, origin, partial.
	const qList = `SELECT name, "unique", origin
FROM pragma_index_list(?)
ORDER BY seq`

	rows, err := db.QueryContext(ctx, qList, tblName)
	if err != nil {
		return nil, nil, errw(err)
	}

	type indexInfo struct {
		name, origin string
		unique       bool
	}
	var infos []indexInfo
	for rows.Next() {
		var (
			name, origin string
			uniqueFlag   int64
		)
		if err = rows.Scan(&name, &uniqueFlag, &origin); err != nil {
			sqlz.CloseRows(log, rows)
			return nil, nil, errw(err)
		}
		infos = append(infos, indexInfo{name: name, origin: origin, unique: uniqueFlag != 0})
	}
	if err = rows.Err(); err != nil {
		sqlz.CloseRows(log, rows)
		return nil, nil, errw(err)
	}
	sqlz.CloseRows(log, rows)

	var (
		uniques []*metadata.UniqueConstraint
		indexes []*metadata.Index
	)
	for _, info := range infos {
		cols, err := getIndexColumns(ctx, db, info.name)
		if err != nil {
			return nil, nil, err
		}
		// A concurrent DROP INDEX between the two pragmas leaves no rows
		// in pragma_index_info. Skip the vanished index.
		if len(cols) == 0 {
			continue
		}
		if metadata.AllExpressionKeys(cols) {
			log.Debug("sqlite3: dropping index with only expression keys",
				"table", tblName, "index", info.name)
			continue
		}

		idx := &metadata.Index{
			Name:    info.name,
			Table:   tblName,
			Columns: cols,
			Unique:  info.unique,
			Primary: info.origin == "pk",
		}
		indexes = append(indexes, idx)

		// origin='u' marks an index that backs a UNIQUE constraint
		// declared in CREATE TABLE / ALTER TABLE. The PK is reported
		// separately on Column.PrimaryKey, so we don't repeat it here.
		// SQLite prohibits expressions in UNIQUE constraints, so an
		// origin='u' index is always plain-column: cols never carries
		// the "" expression sentinel on this branch.
		if info.origin == "u" {
			uniques = append(uniques, &metadata.UniqueConstraint{
				Name:    info.name,
				Table:   tblName,
				Columns: cols,
			})
		}
	}
	return uniques, indexes, nil
}

// getIndexColumns returns the columns of an index in key order, using
// SQLite's pragma_index_info. Expression-based index entries (with a NULL
// column name) are recorded as the empty-string sentinel; see
// metadata.Index.Columns.
func getIndexColumns(ctx context.Context, db sqlz.DB, idxName string) ([]string, error) {
	log := lg.FromContext(ctx)
	const q = `SELECT name FROM pragma_index_info(?) ORDER BY seqno`
	rows, err := db.QueryContext(ctx, q, idxName)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	var cols []string
	for rows.Next() {
		var name sql.NullString
		if err = rows.Scan(&name); err != nil {
			return nil, errw(err)
		}
		// A NULL name marks an expression key position; record the
		// empty-string sentinel so Columns preserves the index's key
		// arity and the position of the expression. See
		// metadata.Index.Columns.
		cols = append(cols, name.String)
	}
	return cols, errw(rows.Err())
}

// fkTargetColExpr is the target column of a pragma_foreign_key_list row aliased
// as fkl. A foreign key declared without target columns, such as "REFERENCES
// parent", targets the parent's primary key, and SQLite reports "to" as NULL.
// The expression then looks up the primary key column at the same key position:
// fkl.seq counts from 0, and pk from 1. It yields an empty string if there's no
// such column, for example because the parent table doesn't exist.
//
// A virtual parent is skipped, and so also yields an empty string:
// pragma_table_info opens the table, and if SQLite can't open it, the whole
// query fails (gh1693).
const fkTargetColExpr = `COALESCE(fkl."to",
  (SELECT ti.name FROM pragma_table_info((
    SELECT name FROM sqlite_master
    WHERE name = fkl."table" COLLATE NOCASE AND type = 'table' AND NOT (` + isVTabClause + `)
  )) AS ti WHERE ti.pk = fkl.seq + 1),
  '')`

// getTableForeignKeys returns the outgoing foreign-key constraints
// declared on tblName, using SQLite's pragma_foreign_key_list. Returns
// nil if the table has no foreign keys. Composite foreign keys are
// returned as a single ForeignKey whose Columns/RefColumns slices are
// ordered by the pragma's seq field.
func getTableForeignKeys(ctx context.Context, db sqlz.DB, tblName string) ([]*metadata.ForeignKey, error) {
	log := lg.FromContext(ctx)
	// pragma_foreign_key_list returns columns:
	//   id, seq, table, from, to, on_update, on_delete, match
	// One row per (constraint, column-pair). id groups composite FKs.
	// Its "table" column holds the parent table as spelled in the
	// REFERENCES clause, which may differ in case from the parent's own
	// name (gh1311). The join back to sqlite_master resolves it to the
	// stored spelling, so RefTable matches the parent's table metadata.
	const q = `SELECT fkl.id, fkl.seq, COALESCE(m.name, fkl."table"), fkl."from", ` + fkTargetColExpr + `,
  fkl.on_update, fkl.on_delete
FROM pragma_foreign_key_list(?) AS fkl
LEFT JOIN sqlite_master AS m ON m.name = fkl."table" COLLATE NOCASE AND m.type IN ('table', 'view')
ORDER BY fkl.id, fkl.seq`

	rows, err := db.QueryContext(ctx, q, tblName)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	var (
		fks   []*metadata.ForeignKey
		curID int64 = -1
		curFK *metadata.ForeignKey
	)
	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		var (
			id, seq                  int64
			refTable, fromCol, toCol string
			onUpdate, onDelete       sql.NullString
		)
		if err = rows.Scan(&id, &seq, &refTable, &fromCol, &toCol, &onUpdate, &onDelete); err != nil {
			return nil, errw(err)
		}

		if curFK == nil || id != curID {
			curID = id
			curFK = &metadata.ForeignKey{
				Table:    tblName,
				RefTable: refTable,
				OnDelete: onDelete.String,
				OnUpdate: onUpdate.String,
			}
			fks = append(fks, curFK)
		}
		curFK.Columns = append(curFK.Columns, fromCol)
		curFK.RefColumns = append(curFK.RefColumns, toCol)
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return fks, nil
}

// getTableIncomingFKs returns the foreign-key constraints declared on
// other tables in this database whose referenced side is tblName. The
// query joins sqlite_master to pragma_foreign_key_list so the entire
// schema is swept in a single round-trip rather than via Go-side
// iteration. SQLite's pragma_foreign_key_list is per-referencing-table,
// so unlike the other drivers there's no native "what points at me?"
// view to filter on directly. The match on the referenced table is
// case-insensitive because pragma_foreign_key_list reports it as spelled
// in the REFERENCES clause (gh1311).
func getTableIncomingFKs(ctx context.Context, db sqlz.DB, tblName string) ([]*metadata.ForeignKey, error) {
	log := lg.FromContext(ctx)

	// Filter virtual tables out of the m.type='table' set: their
	// pragma_foreign_key_list may error on some VTAB modules and they
	// can't carry FK constraints anyway. Internal "sqlite_" tables are
	// filtered too; "_" is escaped, because in LIKE it matches any
	// character, which would also drop user tables such as "sqlite1data".
	const q = `SELECT m.name AS fk_table, fkl.id, fkl.seq, fkl."from", ` + fkTargetColExpr + `,
  fkl.on_update, fkl.on_delete
FROM sqlite_master AS m
JOIN pragma_foreign_key_list(m.name) AS fkl
WHERE m.type = 'table'
  AND m.name NOT LIKE 'sqlite\_%' ESCAPE '\'
  AND substr(COALESCE(m.sql, ''), 1, 20) != 'CREATE VIRTUAL TABLE'
  AND fkl."table" = ? COLLATE NOCASE
ORDER BY m.name, fkl.id, fkl.seq`

	rows, err := db.QueryContext(ctx, q, tblName)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	type fkKey struct {
		table string
		id    int64
	}
	byKey := map[fkKey]*metadata.ForeignKey{}
	var fks []*metadata.ForeignKey
	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		var (
			fkTable            string
			id, seq            int64
			fromCol, toCol     string
			onUpdate, onDelete sql.NullString
		)
		if err = rows.Scan(&fkTable, &id, &seq, &fromCol, &toCol, &onUpdate, &onDelete); err != nil {
			return nil, errw(err)
		}

		k := fkKey{table: fkTable, id: id}
		fk, ok := byKey[k]
		if !ok {
			fk = &metadata.ForeignKey{
				Table:    fkTable,
				RefTable: tblName,
				OnDelete: onDelete.String,
				OnUpdate: onUpdate.String,
			}
			byKey[k] = fk
			fks = append(fks, fk)
		}
		fk.Columns = append(fk.Columns, fromCol)
		fk.RefColumns = append(fk.RefColumns, toCol)
	}
	return fks, errw(rows.Err())
}

// getAllTableMetadata gets metadata for each of the
// non-system tables in db's schema. Arg schemaName is used to
// set Table.FQName; it is not used to select which schema
// to introspect.
// The supplied incr func should be invoked for each row read from the DB.
//
// A virtual table or view that can't be read is included, with
// [metadata.Table.Error] set.
func getAllTableMetadata(ctx context.Context, db sqlz.DB, schemaName string, counts driver.RowCounts,
) ([]*metadata.Table, error) {
	unopenable, tblMetas, tblDDLs, err := scanTables(ctx, db, schemaName)
	if err != nil && isUnreadableErr(err) {
		// One table that can't be opened fails the scan of the others. Concurrent
		// DDL may have caused that after each table was checked, for example by
		// dropping a table that a view reads. If so, the next check finds it.
		unopenable, tblMetas, tblDDLs, err = scanTables(ctx, db, schemaName)
	}
	if err != nil {
		return nil, err
	}

	if tblMetas, err = completeTableMetadata(ctx, db, tblMetas, tblDDLs, counts); err != nil {
		return nil, err
	}

	if len(unopenable) > 0 {
		tblMetas = append(tblMetas, unopenable...)
		slices.SortFunc(tblMetas, func(a, b *metadata.Table) int { return cmp.Compare(a.Name, b.Name) })
	}
	if tblMetas, err = omitDroppedUnreadable(ctx, db, tblMetas); err != nil {
		return nil, err
	}

	// Batch-fetch all triggers in a single round-trip (replaces N per-table
	// getTableTriggers calls). Triggers attach to both tables and views (INSTEAD
	// OF triggers), and are known even for a view that can't be read.
	allTriggers, err := getAllTableTriggers(ctx, db)
	if err != nil {
		return nil, err
	}
	for _, tblMeta := range tblMetas {
		tblMeta.Triggers = allTriggers[tblMeta.Name]
	}
	return tblMetas, nil
}

// scanTables returns the tables of db in two groups: those that can't be opened,
// and the others with their columns. It also returns the declaration of each
// table in the second group, by name.
func scanTables(ctx context.Context, db sqlz.DB, schemaName string,
) (unopenable, openable []*metadata.Table, ddls map[string]string, err error) {
	if unopenable, err = getUnopenableTables(ctx, db, schemaName); err != nil {
		return nil, nil, nil, err
	}
	excluded, err := tableNamesJSON(unopenable)
	if err != nil {
		return nil, nil, nil, err
	}
	if openable, ddls, err = readTableColumns(ctx, db, schemaName, excluded); err != nil {
		return nil, nil, nil, err
	}
	return unopenable, openable, ddls, nil
}

// readTableColumns returns metadata for each table that can be opened, with only
// its name, type and columns set, and the declaration of each table, by name.
// Arg excluded is a JSON array of the names of the tables that can't be opened.
// They're left out because any one of them would fail the query that reads the
// columns of all tables.
func readTableColumns(ctx context.Context, db sqlz.DB, schemaName, excluded string,
) (tblMetas []*metadata.Table, tblDDLs map[string]string, err error) {
	log := lg.FromContext(ctx)
	// This query returns a row for each column of each table,
	// order by table name then col id (ordinal).
	// Results will look like:
	//
	// table_name	type	cid	name		type		"notnull"	dflt_value	pk
	// actor		table	0	actor_id	numeric		1			<null>		1
	// actor		table	1	first_name	VARCHAR(45)	1			<null>		0
	// actor		table	2	last_name	VARCHAR(45)	1			<null>		0
	// actor		table	3	last_update	TIMESTAMP	1			<null>		0
	// address		table	0	address_id	int			1			<null>		1
	// address		table	1	address		VARCHAR(50)	1			<null>		0
	// address		table	2	address2	VARCHAR(50)	0			NULL		0
	// address		table	3	district	VARCHAR(20)	1			<null>		0
	//
	// Note: dflt_value of col "address2" is the string "NULL", rather
	// that NULL value itself.
	// pragma_table_xinfo (rather than table_info) is joined so generated
	// columns are reported; p.hidden distinguishes them (2/3) and flags
	// virtual-table hidden columns (1) for exclusion below.
	// m.sql (the CREATE DDL) repeats for every column row in the join; it is
	// captured once per table during the scan via tblDDLs, eliminating a
	// per-table getTableDDL round-trip in the post-scan loop.
	query := `
SELECT m.name as table_name, m.type, p.cid, p.name, p.type, p.'notnull' as 'notnull', p.dflt_value, p.pk, p.hidden,
(substr(m.sql, 0, 21) == 'CREATE VIRTUAL TABLE') AS is_virtual,
COALESCE(m.sql, '') AS table_ddl,
` + noPKIndexExpr("m.name") + ` AS no_pk_index
FROM sqlite_master AS m JOIN pragma_table_xinfo(m.name) AS p
WHERE m.type IN ('table', 'view') AND m.name NOT IN (SELECT value FROM json_each(?))
ORDER BY m.name, p.cid
`

	tblDDLs = make(map[string]string)
	var (
		curTblName      string
		curTblType      string
		curTblDDL       string
		curTblIsVirtual bool
		curTblMeta      *metadata.Table
	)

	rows, err := db.QueryContext(ctx, query, excluded)
	if err != nil {
		return nil, nil, errw(err)
	}

	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)
		select {
		case <-ctx.Done():
			sqlz.CloseRows(log, rows)
			return nil, nil, ctx.Err()
		default:
		}

		col := &metadata.Column{}
		var notnull, hidden int64
		var noPKIndex bool
		colDefault := &sql.NullString{}
		pkValue := &sql.NullInt64{}

		err = rows.Scan(
			&curTblName,
			&curTblType,
			&col.Position,
			&col.Name,
			&col.ColumnType,
			&notnull,
			colDefault,
			pkValue,
			&hidden,
			&curTblIsVirtual,
			&curTblDDL,
			&noPKIndex,
		)
		if err != nil {
			sqlz.CloseRows(log, rows)
			return nil, nil, errw(err)
		}
		col.Position++ // cid counts from 0; see getTableMetadata.

		if strings.HasPrefix(curTblName, "sqlite_") {
			// Skip system table "sqlite_sequence" etc.
			continue
		}

		if curTblMeta == nil || curTblMeta.Name != curTblName {
			// On our first time encountering a new table name, we create a new Table.
			// Capture the DDL from m.sql (same for all rows of this table).
			tblDDLs[curTblName] = curTblDDL
			curTblMeta = &metadata.Table{
				Name:        curTblName,
				FQName:      schemaName + "." + curTblName,
				Size:        nil, // No easy way of getting the storage size of a table
				DBTableType: curTblType,
			}

			switch {
			case curTblIsVirtual:
				curTblMeta.TableType = sqlz.TableTypeVirtual
			case curTblMeta.DBTableType == sqlz.TableTypeView:
				curTblMeta.TableType = sqlz.TableTypeView
			case curTblMeta.DBTableType == sqlz.TableTypeTable:
				curTblMeta.TableType = sqlz.TableTypeTable
			default:
			}

			tblMetas = append(tblMetas, curTblMeta)
		}

		if hidden == 1 {
			// Virtual-table hidden column: excluded to match the
			// user-visible column set pragma_table_info reports. The
			// owning table is still registered above.
			continue
		}
		col.Generated = hidden == 2 || hidden == 3

		col.PrimaryKey = pkValue.Int64 > 0 // pkVal can be 0,1,2 etc.
		col.BaseType, col.TypeParams = sqlparser.ColumnTypeFields(col.ColumnType)
		isRowidAlias := col.PrimaryKey && noPKIndex
		col.Nullable = notnull == 0 && !isRowidAlias
		col.DefaultValue = colDefault.String
		if col.ColumnType != "" {
			col.Kind = kindFromDBTypeName(ctx, col.Name, col.ColumnType, nil)
		}

		curTblMeta.Columns = append(curTblMeta.Columns, col)
	}

	err = rows.Err()
	sqlz.CloseRows(log, rows)
	if err != nil {
		return nil, nil, errw(err)
	}

	return tblMetas, tblDDLs, nil
}

// completeTableMetadata sets the fields of tblMetas that [readTableColumns]
// doesn't, except for triggers, and returns tblMetas without any table that was
// dropped since its columns were read. Arg tblDDLs has the declaration of each
// table, by name.
func completeTableMetadata(ctx context.Context, db sqlz.DB, tblMetas []*metadata.Table, tblDDLs map[string]string,
	counts driver.RowCounts,
) ([]*metadata.Table, error) {
	var err error
	if tblMetas, err = setTblRowCounts(ctx, db, tblMetas, tblDDLs, counts); err != nil {
		return nil, err
	}

	// Populate untyped columns, DDL-derived metadata, outgoing foreign keys,
	// unique constraints, and indexes per table. Cross-table linking
	// (FK.Incoming) is handled at the Source level by metadata.LinkForeignKeys.
	kept := tblMetas[:0]
	for _, tblMeta := range tblMetas {
		if tblMeta.Error != "" {
			kept = append(kept, tblMeta)
			continue
		}

		// The DDL was captured from m.sql during the bulk scan, so no additional
		// round-trip is needed here.
		ddl := tblDDLs[tblMeta.Name]

		if err = populateUntypedColumns(ctx, db, tblMeta); err != nil {
			switch {
			case isVanished(tblMeta, err):
				// The table was dropped by concurrent DDL after it was counted.
				// Omit it, as for a table that vanishes before its count.
				logVanished(ctx, tblMeta.Name)
			case canBeUnreadable(tblMeta, err):
				// If the rows weren't counted, this is the first query to read any.
				kept = append(kept, newUnreadableTable(tblMeta.Name, tblMeta.FQName, tblMeta.DBTableType, ddl, err))
			default:
				return nil, err
			}
			continue
		}
		kept = append(kept, tblMeta)

		if tblMeta.TableType == sqlz.TableTypeView {
			tblMeta.ViewDefinition = ddl
		}

		// pragma_foreign_key_list / index_list are only meaningful for
		// tables, not views.
		if tblMeta.TableType != sqlz.TableTypeTable {
			continue
		}

		applyTableDDLMetadata(ctx, ddl, tblMeta)

		outgoing, err := getTableForeignKeys(ctx, db, tblMeta.Name)
		if err != nil {
			return nil, err
		}
		tblMeta.FK = metadata.NewFKGroup(outgoing, nil)

		tblMeta.UniqueConstraints, tblMeta.Indexes, err = getTableIndexes(ctx, db, tblMeta.Name)
		if err != nil {
			return nil, err
		}
	}

	return kept, nil
}

// isNotExistFor reports whether err is a driver.NotExistError for table
// tblName itself. A view whose query reads a missing table fails with a
// NotExistError for that other table, which isn't a vanished tblName. SQLite
// names that table with its schema, for which the error's Name is empty, so an
// empty Name never matches, even for a table or view named "".
//
// The match is exact: the query names tblName as sqlite_master spells it, and
// SQLite's error repeats the name as the query spells it.
func isNotExistFor(err error, tblName string) bool {
	nfe, ok := errz.As[*driver.NotExistError](err)
	return ok && nfe.Name != "" && nfe.Name == tblName
}

// isVanished reports whether err, from a query that reads only tblMeta, means
// that tblMeta was dropped. For a virtual table or view whose name SQLite's error
// doesn't give in a usable form, such as "a.b", it returns false, and
// [omitDroppedUnreadable] finds out whether the table still exists.
func isVanished(tblMeta *metadata.Table, err error) bool {
	if tblMeta.TableType == sqlz.TableTypeTable {
		// An ordinary table doesn't read other tables.
		return errz.Has[*driver.NotExistError](err)
	}
	return isNotExistFor(err, tblMeta.Name)
}

// setTblRowCounts sets the row count of each of tblMetas, and returns tblMetas
// without any table that vanished since its columns were read: a dropped table
// must not appear in the results with a nonsensical count, and the caller's
// per-table FK/index queries would be querying a relation that no longer exists.
// A virtual table or view that can't be counted is replaced by the metadata of
// an unreadable table. Arg ddls has the declaration of each table, by name.
//
// If counts is driver.NoRowCounts, it sets each count to -1 without a query. A
// table that vanished isn't noticed then, and is returned as it was read.
func setTblRowCounts(ctx context.Context, db sqlz.DB, tblMetas []*metadata.Table, ddls map[string]string,
	counts driver.RowCounts,
) ([]*metadata.Table, error) {
	if counts == driver.NoRowCounts {
		for _, tblMeta := range tblMetas {
			tblMeta.RowCount = -1
		}
		return tblMetas, nil
	}

	tblNames := make([]string, len(tblMetas))
	for i := range tblMetas {
		tblNames[i] = tblMetas[i].Name
	}
	rowCounts, err := getTblRowCounts(ctx, db, tblNames)
	if err != nil {
		return nil, err
	}

	kept := tblMetas[:0]
	for i, tblMeta := range tblMetas {
		countErr := rowCounts[i].err
		switch {
		case countErr == nil:
			tblMeta.RowCount = rowCounts[i].count
			kept = append(kept, tblMeta)
		case isVanished(tblMeta, countErr):
			logVanished(ctx, tblMeta.Name)
		case canBeUnreadable(tblMeta, countErr):
			kept = append(kept, newUnreadableTable(tblMeta.Name, tblMeta.FQName, tblMeta.DBTableType,
				ddls[tblMeta.Name], countErr))
		default:
			return nil, countErr
		}
	}
	return kept, nil
}

// tblRowCount is the result of counting the rows of a table.
type tblRowCount struct {
	// err is the reason that the table couldn't be counted. It's nil if count is
	// valid.
	err   error
	count int64
}

// getTblRowCounts returns the number of rows in each table. Its error is one
// that says nothing about any one table, such as a canceled context. If a table
// can't be counted, because concurrent DDL dropped it after it was listed, or
// because it can't be read (see [isUnreadableErr]), the error is in that table's
// result, and the other tables are still counted.
func getTblRowCounts(ctx context.Context, db sqlz.DB, tblNames []string) ([]tblRowCount, error) {
	// See: https://stackoverflow.com/questions/7524612/how-to-count-rows-from-multiple-tables-in-sqlite
	//
	// Several approaches were benchmarked. Ultimately the union-based
	// query was selected.
	//
	// BenchmarkGetTblRowCounts/benchGetTblRowCountsBaseline-16         	     864	  43631750 ns/op
	// BenchmarkGetTblRowCounts/getTblRowCounts-16                      	    3948	   9126191 ns/op
	//
	// Note that there is a limit (SQLITE_MAX_COMPOUND_SELECT)
	// to the number of "terms" (SELECT clauses) in a query.
	// See https://www.sqlite.org/limits.html#max_compound_select
	//
	// Thus if len(tblNames) > 500, we need to execute multiple queries.
	const maxCompoundSelect = 500

	results := make([]tblRowCount, 0, len(tblNames))
	for batch := range slices.Chunk(tblNames, maxCompoundSelect) {
		counts, err := countTblsInBatch(ctx, db, batch)
		for _, count := range counts {
			results = append(results, tblRowCount{count: count})
		}
		if err == nil {
			continue
		}
		if !isUnreadableErr(err) {
			return nil, err
		}

		// One of the tables can't be counted, which fails the whole statement.
		// Its error doesn't say which one, so count each of the rest by itself.
		rest, err := countTblsIndividually(ctx, db, batch[len(counts):])
		if err != nil {
			return nil, err
		}
		results = append(results, rest...)
	}
	return results, nil
}

// countTblsInBatch returns the number of rows in each table, using one query. If
// the query fails, countTblsInBatch returns the counts that it read before that,
// and the error. SQLite counts the tables in order, but if a table can't be
// opened, the query fails before it counts any.
//
// The query looks like:
//
//	SELECT COUNT(*) FROM "actor"
//	UNION ALL
//	SELECT COUNT(*) FROM "address"
//	UNION ALL
//	SELECT COUNT(*) FROM "category"
func countTblsInBatch(ctx context.Context, db sqlz.DB, tblNames []string) ([]int64, error) {
	var sb strings.Builder
	for i, name := range tblNames {
		if i > 0 {
			sb.WriteString(" UNION ALL ")
		}
		sb.WriteString("SELECT COUNT(*) FROM " + stringz.DoubleQuote(name))
	}

	rows, err := db.QueryContext(ctx, sb.String())
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	counts := make([]int64, 0, len(tblNames))
	for rows.Next() {
		var count int64
		if err = rows.Scan(&count); err != nil {
			return counts, errw(err)
		}
		counts = append(counts, count)
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)
	}
	return counts, errw(rows.Err())
}

// countTblsIndividually is the fallback that [getTblRowCounts] uses if
// [countTblsInBatch] fails. It issues a SELECT COUNT(*) for each table.
func countTblsIndividually(ctx context.Context, db sqlz.DB, tblNames []string) ([]tblRowCount, error) {
	results := make([]tblRowCount, len(tblNames))
	for i, name := range tblNames {
		if ctx.Err() != nil {
			return nil, errz.Err(ctx.Err())
		}
		err := db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM "+stringz.DoubleQuote(name)).Scan(&results[i].count)
		if err != nil {
			if !isUnreadableErr(err) {
				return nil, errw(err)
			}
			results[i].err = errw(err)
			continue
		}
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)
	}
	return results, nil
}

// getTableDDL returns the CREATE statement text recorded in
// sqlite_master for the named table or view, or empty string if no such
// row exists (or its sql is NULL, as for some auto-created objects).
func getTableDDL(ctx context.Context, db sqlz.DB, tblName string) (string, error) {
	const q = `SELECT COALESCE(sql, '') FROM sqlite_master
WHERE name = ? AND type IN ('table','view') LIMIT 1`
	var ddl string
	err := db.QueryRowContext(ctx, q, tblName).Scan(&ddl)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", errw(err)
	}
	progress.Incr(ctx, 1)
	return ddl, nil
}

// applyTableDDLMetadata supplements the pragma results with the table's DDL.
func applyTableDDLMetadata(ctx context.Context, ddl string, tblMeta *metadata.Table) {
	if ddl == "" {
		return
	}
	if err := sqlparser.ApplyTableDDLInfo(ddl, tblMeta); err != nil {
		lg.FromContext(ctx).Debug("sqlite3: failed to parse table DDL; skipping CHECK constraints and column DDL info",
			lga.Table, tblMeta.Name, lga.Err, err)
	}
}

// buildSQLiteTrigger constructs a *metadata.Trigger from its raw parts via
// the shared sqlparser.BuildTrigger, logging a parse failure with the
// sqlite3 driver prefix. The graceful fallback (raw Definition kept,
// structured fields left empty) and Trigger.Enabled staying nil live in
// sqlparser.BuildTrigger, shared with the rqlite driver.
func buildSQLiteTrigger(ctx context.Context, name, tblName, ddl string) *metadata.Trigger {
	trg, parseErr := sqlparser.BuildTrigger(name, tblName, ddl)
	if parseErr != nil {
		lg.FromContext(ctx).Debug("sqlite3: failed to parse trigger DDL; keeping raw definition",
			lga.Name, name, lga.Err, parseErr)
	}
	return trg
}

// getAllTableTriggers fetches all triggers for the database in a single
// round-trip and returns them grouped by table name. It is the bulk
// counterpart of getTableTriggers; per-trigger construction is shared
// via buildSQLiteTrigger.
//
// A trigger's tbl_name holds the table name as spelled in its ON clause,
// which may differ in case from the table's own name (gh1311). The join
// back to sqlite_master resolves it to the table's stored spelling, so the
// map is keyed by the same name as the table metadata.
func getAllTableTriggers(ctx context.Context, db sqlz.DB) (map[string][]*metadata.Trigger, error) {
	log := lg.FromContext(ctx)
	const q = `SELECT trg.name, COALESCE(tbl.name, trg.tbl_name), COALESCE(trg.sql, '')
FROM sqlite_master AS trg
LEFT JOIN sqlite_master AS tbl
 ON tbl.name = trg.tbl_name COLLATE NOCASE AND tbl.type IN ('table','view')
WHERE trg.type = 'trigger' ORDER BY 2, trg.name`
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	byTable := make(map[string][]*metadata.Trigger)
	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)
		var name, tblName, ddl string
		if err = rows.Scan(&name, &tblName, &ddl); err != nil {
			return nil, errw(err)
		}
		byTable[tblName] = append(byTable[tblName], buildSQLiteTrigger(ctx, name, tblName, ddl))
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return byTable, nil
}

// getTableTriggers returns the triggers attached to tblName, reading them
// from sqlite_master (type='trigger'). Each trigger's raw DDL is parsed
// for its timing (BEFORE/AFTER/INSTEAD OF) and firing events
// (INSERT/UPDATE/DELETE); a parse failure keeps the raw Definition and
// leaves the structured fields empty rather than failing inspect.
// Trigger.Enabled stays nil; SQLite has no enabled/disabled concept.
// This per-table function is used by the single-table path (getTableMetadata);
// the bulk path (getAllTableMetadata) uses getAllTableTriggers instead.
//
// The tbl_name match is case-insensitive because tbl_name holds the table
// name as spelled in the trigger's ON clause, which may differ in case
// from tblName (gh1311).
func getTableTriggers(ctx context.Context, db sqlz.DB, tblName string) ([]*metadata.Trigger, error) {
	log := lg.FromContext(ctx)
	const q = `SELECT name, COALESCE(sql, '') FROM sqlite_master
WHERE type = 'trigger' AND tbl_name = ? COLLATE NOCASE ORDER BY name`
	rows, err := db.QueryContext(ctx, q, tblName)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	var triggers []*metadata.Trigger
	for rows.Next() {
		progress.Incr(ctx, 1)
		var name, ddl string
		if err = rows.Scan(&name, &ddl); err != nil {
			return nil, errw(err)
		}
		triggers = append(triggers, buildSQLiteTrigger(ctx, name, tblName, ddl))
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return triggers, nil
}

// populateUntypedColumns infers Kind for any column
// in tblMeta with no declared type (such as untyped table columns, view
// expressions, and virtual tables) via a single query. Callers must close any
// open rows on db first so this does not deadlock when conn.max-open is 1.
func populateUntypedColumns(ctx context.Context, db sqlz.DB, tblMeta *metadata.Table) error {
	var untyped []*metadata.Column
	for _, col := range tblMeta.Columns {
		if col.ColumnType == "" {
			untyped = append(untyped, col)
		}
	}
	if len(untyped) == 0 {
		return nil
	}

	colTypes, err := getTypesOfColumns(ctx, db, tblMeta.Name, untyped)
	if err != nil {
		return err
	}
	for i, col := range untyped {
		col.Kind = kindFromDBTypeName(ctx, col.Name, colTypes[i], nil)
		progress.Incr(ctx, 1)
	}
	return nil
}

// getTypesOfColumns executes "SELECT typeof(c1), typeof(c2), ... FROM tbl LIMIT 1"
// for cols in a single query, returning one entry per column. Empty strings are
// returned if the table has no rows, as SQLite determines storage class per cell
// rather than per column.
//
// Every type comes from the same row, the first that the query returns. A
// query per column wouldn't do that: SQLite can answer each from an index on
// that column, and so type each column from a different row.
func getTypesOfColumns(ctx context.Context, db sqlz.DB, tblName string, cols []*metadata.Column) ([]string, error) {
	if len(cols) == 0 {
		return nil, nil
	}

	var sb strings.Builder
	sb.WriteString("SELECT ")
	for i, col := range cols {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString("typeof(")
		sb.WriteString(stringz.DoubleQuote(col.Name))
		sb.WriteByte(')')
	}
	sb.WriteString(" FROM ")
	sb.WriteString(stringz.DoubleQuote(tblName))
	sb.WriteString(" LIMIT 1")

	colTypes := make([]string, len(cols))
	dests := make([]any, len(cols))
	for i := range colTypes {
		dests[i] = &colTypes[i]
	}

	if err := db.QueryRowContext(ctx, sb.String()).Scan(dests...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return colTypes, nil
		}

		return nil, errw(err)
	}

	return colTypes, nil
}

// semverRx matches a leading dotted-numeric version token (up to three parts).
var semverRx = regexp.MustCompile(`^v?(\d+(?:\.\d+){0,2})`)

// parseSemver normalizes a SQLite version string to canonical semver (e.g.
// "v3.45.1").
func parseSemver(raw string) (string, error) {
	m := semverRx.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return "", errz.Errorf("no semver in sqlite version string: %q", raw)
	}
	v := semver.Canonical("v" + m[1])
	if !semver.IsValid(v) {
		return "", errz.Errorf("invalid sqlite semver %q from %q", v, raw)
	}
	return v, nil
}

// DBSemver implements driver.SQLDriver.
func (d *driveri) DBSemver(ctx context.Context, db sqlz.DB) (string, error) {
	var raw string
	if err := db.QueryRowContext(ctx, "SELECT sqlite_version()").Scan(&raw); err != nil {
		return "", errw(err)
	}
	return parseSemver(raw)
}

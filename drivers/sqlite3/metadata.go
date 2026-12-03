package sqlite3

import "C"
import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"

	mattn "github.com/mattn/go-sqlite3"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/drivers/sqlite3/vecdecl"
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
func recordMetaFromColumnTypes(ctx context.Context, colTypes []*sql.ColumnType, hints driver.ResultHints,
) (record.Meta, error) {
	// hints.Kinds carries forced result-column kinds recorded during rendering
	// (e.g. sum() pinned to kind.Decimal). SQLite reports no usable type for
	// such expressions, so without a hint they would be surfaced as int/float
	// from the scanned value. See issue #839. Likewise, sqlite-vec declares
	// vec0 columns with no type, so hints.Vectors marks those that are
	// vectors.
	sColTypeData := make([]*record.ColumnTypeData, len(colTypes))
	ogColNames := make([]string, len(colTypes))
	for i, colType := range colTypes {
		// sqlite is very forgiving at times, e.g. execute
		// a query with a non-existent column name.
		// This can manifest as an empty db type name. This also
		// happens for functions such as COUNT(*).
		dbTypeName := colType.DatabaseTypeName()

		knd := kindFromDBTypeName(ctx, colType.Name(), dbTypeName, colType.ScanType())
		if hint, ok := hints.Kinds[i]; ok {
			// Force the renderer-pinned kind. setScanType derives the scan
			// target from the kind, so kind.Decimal yields a decimal scan.
			knd = hint
		}
		if _, ok := hints.Vectors[i]; ok {
			knd = kind.Vector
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

	case kind.Vector:
		scanType = sqlz.RTypeAny

	case kind.Bytes:
		scanType = sqlz.RTypeBytes

	case kind.Datetime:
		scanType = rtypeNullTime

	case kind.Date:
		scanType = rtypeNullTime

	case kind.Time:
		scanType = sqlz.RTypeNullString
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

	// libSQL vector types such as F32_BLOB(4) and FLOAT32(3) must be
	// checked before the BLOB and FLOA substring fallbacks below.
	if _, ok := vecdecl.ParseLibSQLType(dbTypeName); ok {
		return kind.Vector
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
	case kind.Bytes, kind.Vector:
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

// getTableMetadata returns metadata for tblName in db.
func getTableMetadata(ctx context.Context, db sqlz.DB, tblName string) (*metadata.Table, error) {
	log := lg.FromContext(ctx)
	tblMeta := &metadata.Table{Name: tblName}
	// Note that there's no easy way of getting the physical size of
	// a table, so tblMeta.Size remains nil.

	// A virtual table whose module is unavailable (or rejects the table's
	// declaration) can't be opened at all; report it with an error
	// instead of failing.
	if ddl, isVirtual, err := getVirtualTableDDL(ctx, db, tblName); err != nil {
		return nil, err
	} else if isVirtual {
		probeErr, err := probeVirtualTable(ctx, db, tblName)
		if err != nil {
			return nil, err
		}
		if probeErr != "" {
			var schema string
			err = db.QueryRowContext(ctx,
				"SELECT name FROM pragma_database_list ORDER BY seq LIMIT 1").Scan(&schema)
			if err != nil {
				return nil, errw(err)
			}
			return unopenableTable(ctx, schema, tblName, ddl, probeErr), nil
		}
	}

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
(SELECT COUNT(*) FROM %s),
(SELECT name FROM sqlite_master WHERE name = ? COLLATE NOCASE AND type IN ('table','view') LIMIT 1),
(SELECT type FROM sqlite_master WHERE name = ? COLLATE NOCASE AND type IN ('table','view') LIMIT 1),
(SELECT 1 FROM sqlite_master WHERE name = ? COLLATE NOCASE
 AND type = 'table' AND substr("sql",0,21) == 'CREATE VIRTUAL TABLE') AS is_virtual,
(SELECT name FROM pragma_database_list ORDER BY seq LIMIT 1)`

	var schema string
	var catalogName, dbTableType sql.NullString
	var isVirtualTbl sql.NullBool
	vecIdxTbls, err := getLibSQLVectorIndexedTables(ctx, db, tblMeta.Name)
	if err != nil {
		return nil, err
	}
	query := fmt.Sprintf(tpl, fromTableClause(tblMeta.Name, vecIdxTbls[strings.ToLower(tblMeta.Name)]))
	err = db.QueryRowContext(ctx, query, tblMeta.Name, tblMeta.Name, tblMeta.Name).
		Scan(&tblMeta.RowCount, &catalogName, &dbTableType, &isVirtualTbl, &schema)
	if err != nil {
		return nil, errw(err)
	}
	if !catalogName.Valid || !dbTableType.Valid {
		return nil, driver.NewNotExistError(errz.Errorf("sqlite3: table {%s} not found", tblName))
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
	defer sqlz.CloseRows(log, rows)

	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)

		col := &metadata.Column{}
		var notnull, hidden int64
		var noPKIndex bool
		defaultValue := &sql.NullString{}
		pkValue := &sql.NullInt64{}
		err = rows.Scan(&col.Position, &col.Name, &col.BaseType, &notnull, defaultValue, pkValue, &hidden, &noPKIndex)
		if err != nil {
			return nil, errw(err)
		}

		if hidden == 1 {
			// Virtual-table hidden column: excluded from inspect to match
			// the user-visible column set that pragma_table_info reports.
			continue
		}
		col.Generated = hidden == 2 || hidden == 3

		if col.BaseType == "" {
			// The TABLE_INFO pragma doesn't return column types for virtual tables.
			//
			// REVISIT: This logic should be pulled out into a separate query for
			// all "untyped" columns, instead of invoking it for every untyped column.
			if col.BaseType, err = getTypeOfColumn(ctx, db, tblMeta.Name, col.Name); err != nil {
				return nil, err
			}
			progress.Incr(ctx, 1)
		}

		col.PrimaryKey = pkValue.Int64 > 0 // pkVal can be 0,1,2 etc
		col.ColumnType = col.BaseType
		isRowidAlias := col.PrimaryKey && noPKIndex
		col.Nullable = notnull == 0 && !isRowidAlias
		col.DefaultValue = defaultValue.String
		col.Kind = kindFromDBTypeName(ctx, col.Name, col.BaseType, nil)

		tblMeta.Columns = append(tblMeta.Columns, col)
	}

	err = rows.Err()
	if err != nil {
		return nil, errw(err)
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
	applyVectorMetadata(ctx, ddl, tblMeta)

	// Triggers attach to both tables and views (INSTEAD OF triggers).
	tblMeta.Triggers, err = getTableTriggers(ctx, db, tblMeta.Name)
	if err != nil {
		return nil, err
	}

	// pragma_foreign_key_list / pragma_index_list are only meaningful
	// for real tables — views have no FKs or indexes, and SQLite
	// virtual tables (FTS5, r-tree, etc.) can error on these pragmas
	// depending on the module. Mirror the same guard the source-level
	// path uses in getAllTableMetadata.
	if tblMeta.TableType != sqlz.TableTypeTable {
		return tblMeta, nil
	}

	applyTableDDLMetadata(ctx, ddl, tblMeta)

	outgoing, err := getTableForeignKeys(ctx, db, tblMeta.Name)
	if err != nil {
		return nil, err
	}
	incoming, err := getTableIncomingFKs(ctx, db, tblMeta.Name)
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

// applyVectorMetadata sets the vector-related fields of tblMeta's columns.
// It is shared by getTableMetadata and getAllTableMetadata so that both
// paths report identical column metadata.
//
// For a vec0 virtual table (sqlite-vec), the columns are overlaid with the
// declarations parsed from ddl, because SQLite reports no declared types for
// virtual-table columns. For any other table, a column whose declared type is
// a libSQL vector type (F32_BLOB(4) etc.) gets its vector.Type assigned.
func applyVectorMetadata(ctx context.Context, ddl string, tblMeta *metadata.Table) {
	if tblMeta.TableType == sqlz.TableTypeVirtual {
		if !strings.EqualFold(vecdecl.VirtualTableModule(ddl), "vec0") {
			return
		}

		decls, err := vecdecl.ParseVec0(ddl)
		if err != nil {
			lg.FromContext(ctx).Warn("Failed to parse vec0 table DDL",
				lga.Table, tblMeta.Name, lga.Err, err)
			return
		}

		byName := make(map[string]vecdecl.Vec0Column, len(decls))
		for _, d := range decls {
			byName[d.Name] = d
		}

		for _, col := range tblMeta.Columns {
			d, ok := byName[col.Name]
			if !ok {
				continue
			}

			col.BaseType = d.DeclType
			col.ColumnType = d.DeclType
			if d.Vector != nil {
				v := *d.Vector
				col.Vector = &v
				col.Kind = kind.Vector
			} else {
				col.Kind = kindFromDBTypeName(ctx, col.Name, d.DeclType, nil)
			}
			if d.Role == vecdecl.RolePrimaryKey {
				col.PrimaryKey = true
			}
			switch d.Role {
			case vecdecl.RolePartitionKey, vecdecl.RoleMetadata, vecdecl.RoleAuxiliary:
				col.Role = string(d.Role)
			case vecdecl.RoleVector, vecdecl.RolePrimaryKey:
				// Self-evident from Kind and PrimaryKey.
			}
		}
		return
	}

	for _, col := range tblMeta.Columns {
		if vt, ok := vecdecl.ParseLibSQLType(col.BaseType); ok {
			col.Kind = kind.Vector
			col.Vector = &vt
		}
	}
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
		if metadata.AllExpressionKeys(cols) {
			var idxSQL sql.NullString
			err = db.QueryRowContext(ctx,
				`SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?`,
				info.name).Scan(&idxSQL)
			if err != nil {
				return nil, nil, errw(err)
			}
			if col, iv, ok := vecdecl.ParseLibSQLVectorIndex(idxSQL.String); ok {
				indexes = append(indexes, &metadata.Index{
					Name:    info.name,
					Table:   tblName,
					Columns: []string{col},
					Vector:  iv,
				})
				continue
			}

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
	const q = `SELECT id, seq, "table", "from", "to", on_update, on_delete
FROM pragma_foreign_key_list(?)
ORDER BY id, seq`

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
// view to filter on directly.
func getTableIncomingFKs(ctx context.Context, db sqlz.DB, tblName string) ([]*metadata.ForeignKey, error) {
	log := lg.FromContext(ctx)

	// Filter virtual tables out of the m.type='table' set: their
	// pragma_foreign_key_list may error on some VTAB modules and they
	// can't carry FK constraints anyway.
	const q = `SELECT m.name AS fk_table, fkl.id, fkl.seq, fkl."from", fkl."to", fkl.on_update, fkl.on_delete
FROM sqlite_master AS m
JOIN pragma_foreign_key_list(m.name) AS fkl
WHERE m.type = 'table'
  AND m.name NOT LIKE 'sqlite_%'
  AND substr(COALESCE(m.sql, ''), 1, 20) != 'CREATE VIRTUAL TABLE'
  AND fkl."table" = ?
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
func getAllTableMetadata(ctx context.Context, db sqlz.DB, schemaName string) ([]*metadata.Table, error) {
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
WHERE m.name NOT IN (SELECT value FROM json_each(?))
ORDER BY m.name, p.cid
`

	// A virtual table that can't be opened would fail the whole query
	// above, so such tables are found first, excluded from the query (the
	// names are passed as a bound JSON array), and added back below.
	unopenable, err := findUnopenableVirtualTables(ctx, db)
	if err != nil {
		return nil, err
	}
	excludeJSON, err := vtabNamesJSON(unopenable)
	if err != nil {
		return nil, err
	}

	var (
		tblMetas        []*metadata.Table
		tblNames        []string
		tblDDLs         = make(map[string]string)
		curTblName      string
		curTblType      string
		curTblDDL       string
		curTblIsVirtual bool
		curTblMeta      *metadata.Table
	)

	rows, err := db.QueryContext(ctx, query, excludeJSON)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	for rows.Next() {
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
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
			&col.BaseType,
			&notnull,
			colDefault,
			pkValue,
			&hidden,
			&curTblIsVirtual,
			&curTblDDL,
			&noPKIndex,
		)
		if err != nil {
			return nil, errw(err)
		}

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

			tblNames = append(tblNames, curTblName)
			tblMetas = append(tblMetas, curTblMeta)
		}

		if hidden == 1 {
			// Virtual-table hidden column: excluded to match the
			// user-visible column set pragma_table_info reports. The
			// owning table is still registered above.
			continue
		}
		col.Generated = hidden == 2 || hidden == 3

		if col.BaseType == "" {
			// The TABLE_INFO pragma doesn't return column types for virtual tables.
			//
			// REVISIT: This logic should be pulled out into a separate query for
			// all "untyped" columns, instead of invoking it for every untyped column.
			if col.BaseType, err = getTypeOfColumn(ctx, db, curTblName, col.Name); err != nil {
				return nil, err
			}
			progress.Incr(ctx, 1)
		}

		col.PrimaryKey = pkValue.Int64 > 0 // pkVal can be 0,1,2 etc
		col.ColumnType = col.BaseType
		isRowidAlias := col.PrimaryKey && noPKIndex
		col.Nullable = notnull == 0 && !isRowidAlias
		col.DefaultValue = colDefault.String
		col.Kind = kindFromDBTypeName(ctx, col.Name, col.BaseType, nil)

		curTblMeta.Columns = append(curTblMeta.Columns, col)
	}

	err = rows.Err()
	if err != nil {
		return nil, errw(err)
	}

	// Separately, we need to get the row counts for the tables
	var rowCounts []int64
	rowCounts, err = getTblRowCounts(ctx, db, tblNames)
	if err != nil {
		return nil, errw(err)
	}

	// Assign counts, omitting any table that vanished mid-scan (recorded as -1
	// by getTblRowCounts): a dropped table must not appear in the results with
	// a nonsensical count, and the per-table FK/index queries below would be
	// querying a relation that no longer exists.
	kept := tblMetas[:0]
	for i := range rowCounts {
		if rowCounts[i] < 0 {
			lg.FromContext(ctx).Warn("Table vanished during metadata scan; omitting",
				lga.Table, tblMetas[i].Name)
			continue
		}
		tblMetas[i].RowCount = rowCounts[i]
		kept = append(kept, tblMetas[i])
	}
	tblMetas = kept

	// Batch-fetch all triggers in a single round-trip (replaces N per-table
	// getTableTriggers calls).
	allTriggers, err := getAllTableTriggers(ctx, db)
	if err != nil {
		return nil, err
	}

	// Populate outgoing foreign keys, unique constraints, and indexes
	// per table. Cross-table linking (FK.Incoming) is handled at the
	// Source level by metadata.LinkForeignKeys.
	for _, tblMeta := range tblMetas {
		// The DDL was captured from m.sql during the bulk scan above,
		// so no additional round-trip is needed here.
		ddl := tblDDLs[tblMeta.Name]
		if tblMeta.TableType == sqlz.TableTypeView {
			tblMeta.ViewDefinition = ddl
		}
		applyVectorMetadata(ctx, ddl, tblMeta)

		// Triggers attach to both tables and views (INSTEAD OF triggers).
		tblMeta.Triggers = allTriggers[tblMeta.Name]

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

	return addUnopenableTables(ctx, tblMetas, unopenable, allTriggers, schemaName), nil
}

// vtabNamesJSON returns the names of vtabs as a JSON array.
func vtabNamesJSON(vtabs []unopenableVTab) (string, error) {
	names := make([]string, len(vtabs))
	for i := range vtabs {
		names[i] = vtabs[i].name
	}
	b, err := json.Marshal(names)
	if err != nil {
		return "", errz.Err(err)
	}
	return string(b), nil
}

// addUnopenableTables appends a fallback table for each of vtabs to tblMetas,
// and returns the result sorted by table name.
func addUnopenableTables(ctx context.Context, tblMetas []*metadata.Table, vtabs []unopenableVTab,
	triggers map[string][]*metadata.Trigger, schemaName string,
) []*metadata.Table {
	if len(vtabs) == 0 {
		return tblMetas
	}
	for _, u := range vtabs {
		tbl := unopenableTable(ctx, schemaName, u.name, u.ddl, u.errText)
		tbl.Triggers = triggers[u.name]
		tblMetas = append(tblMetas, tbl)
	}
	sort.SliceStable(tblMetas, func(i, j int) bool { return tblMetas[i].Name < tblMetas[j].Name })
	return tblMetas
}

// unopenableVTab describes a virtual table that SQLite can't open.
type unopenableVTab struct {
	name    string
	ddl     string
	errText string
}

// getVirtualTableDDL returns the CREATE DDL of tblName, and whether tblName
// is a virtual table.
func getVirtualTableDDL(ctx context.Context, db sqlz.DB, tblName string) (ddl string, isVirtual bool, err error) {
	const q = `SELECT COALESCE(sql, '') FROM sqlite_master
WHERE name = ? AND type = 'table' AND sql LIKE 'CREATE VIRTUAL TABLE%' LIMIT 1`
	err = db.QueryRowContext(ctx, q, tblName).Scan(&ddl)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", false, nil
	case err != nil:
		return "", false, errw(err)
	}
	return ddl, true, nil
}

// isModuleError reports whether err is the generic SQLITE_ERROR that SQLite
// returns when it can't open a virtual table, for example "no such module"
// or a module constructor error. Other SQLite errors, such as SQLITE_BUSY,
// SQLITE_LOCKED or SQLITE_IOERR, are transient or environmental, and say
// nothing about the table.
func isModuleError(err error) bool {
	var sqliteErr mattn.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code == mattn.ErrError
}

// probeVirtualTable tries to open the virtual table tblName. If SQLite
// itself rejects the table, its error text is returned in errText. Any other
// failure (context cancellation, a busy or locked database, I/O, a closed
// DB) is returned as err, and must not be mistaken for an unopenable table.
func probeVirtualTable(ctx context.Context, db sqlz.DB, tblName string) (errText string, err error) {
	if err = ctx.Err(); err != nil {
		return "", errz.Err(err)
	}

	rows, err := db.QueryContext(ctx, "SELECT 1 FROM "+stringz.DoubleQuote(tblName)+" LIMIT 0")
	if err == nil {
		defer sqlz.CloseRows(lg.FromContext(ctx), rows)
		err = rows.Err()
	}
	if err == nil {
		return "", nil
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", errz.Err(ctxErr)
	}
	if isModuleError(err) {
		return err.Error(), nil
	}
	return "", errw(err)
}

// findUnopenableVirtualTables returns the virtual tables in db that can't be
// opened, such as those of an unavailable module, ordered by name.
func findUnopenableVirtualTables(ctx context.Context, db sqlz.DB) ([]unopenableVTab, error) {
	const q = `SELECT name, COALESCE(sql, '') FROM sqlite_master
WHERE type = 'table' AND sql LIKE 'CREATE VIRTUAL TABLE%' ORDER BY name`
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, errw(err)
	}

	var vtabs []unopenableVTab
	for rows.Next() {
		var v unopenableVTab
		if err = rows.Scan(&v.name, &v.ddl); err != nil {
			sqlz.CloseRows(lg.FromContext(ctx), rows)
			return nil, errw(err)
		}
		vtabs = append(vtabs, v)
	}
	err = rows.Err()
	sqlz.CloseRows(lg.FromContext(ctx), rows)
	if err != nil {
		return nil, errw(err)
	}

	var bad []unopenableVTab
	for _, v := range vtabs {
		if strings.HasPrefix(v.name, "sqlite_") {
			continue
		}
		if v.errText, err = probeVirtualTable(ctx, db, v.name); err != nil {
			return nil, err
		}
		if v.errText != "" {
			bad = append(bad, v)
		}
	}
	return bad, nil
}

// unopenableTable builds the metadata for a virtual table that can't be
// opened. Row count is zero, and Definition holds the table's DDL. For a
// vec0 table the columns are taken from the parsed DDL, via the same overlay
// used for openable tables; for any other module there are no columns. If
// SQLite's error is sqlite-vec failing to parse a vector column that declares
// an index (INDEXED BY), which the bundled sqlite-vec doesn't support, Error
// names that column and index instead. Any other error is kept as is.
func unopenableTable(ctx context.Context, schemaName, tblName, ddl, errText string) *metadata.Table {
	tbl := &metadata.Table{
		Name:        tblName,
		FQName:      schemaName + "." + tblName,
		TableType:   sqlz.TableTypeVirtual,
		DBTableType: sqlz.TableTypeTable,
		Error:       errText,
		Definition:  ddl,
	}

	if strings.EqualFold(vecdecl.VirtualTableModule(ddl), "vec0") {
		if decls, err := vecdecl.ParseVec0(ddl); err == nil {
			for i, d := range decls {
				tbl.Columns = append(tbl.Columns, &metadata.Column{
					Name:     d.Name,
					Position: int64(i),
					Nullable: true,
				})
			}
			applyVectorMetadata(ctx, ddl, tbl)

			for _, d := range decls {
				if d.IndexedBy != "" && isVec0ColumnParseErr(errText, d.Name) {
					tbl.Error = fmt.Sprintf("vec0 column %q: unsupported index type: %s", d.Name, d.IndexedBy)
					break
				}
			}
		}
	}
	return tbl
}

// vec0ColumnParseErr is the text sqlite-vec puts before the column
// definition it failed to parse.
const vec0ColumnParseErr = "could not parse vector column '"

// isVec0ColumnParseErr reports whether errText is sqlite-vec failing to
// parse the definition of column col. Any other error, such as a bad table
// option, is not.
func isVec0ColumnParseErr(errText, col string) bool {
	i := strings.Index(errText, vec0ColumnParseErr)
	if i < 0 {
		return false
	}
	def := strings.TrimLeft(errText[i+len(vec0ColumnParseErr):], "\"`[")
	if len(def) <= len(col) || !strings.EqualFold(def[:len(col)], col) {
		return false
	}
	switch def[len(col)] {
	case ' ', '\t', '\n', '\r', '"', '`', ']':
		return true
	default:
		return false
	}
}

// libsqlVectorIdxPattern matches the SQL of a libSQL vector index. LIKE is
// case-insensitive for ASCII in SQLite. The pattern stops at the function
// name, because libSQL accepts whitespace and comments before the
// parenthesis. An index that mentions the name only in a comment also
// matches; its table is then read with NOT INDEXED, which is slower but
// returns the same rows.
const libsqlVectorIdxPattern = `%libsql_vector_idx%`

// getLibSQLVectorIndexedTables returns the set of tables that have a libSQL
// vector index. Stock SQLite can't maintain such an index (its b-tree is empty),
// yet the query planner may pick it as a covering index, so a query against
// such a table must use NOT INDEXED (gh1298). If tbl is empty, all tables
// are considered, else only tbl.
func getLibSQLVectorIndexedTables(ctx context.Context, db sqlz.DB, tbl string) (map[string]bool, error) {
	log := lg.FromContext(ctx)

	q := `SELECT DISTINCT tbl_name FROM sqlite_master WHERE type = 'index' AND sql LIKE ?`
	args := []any{libsqlVectorIdxPattern}
	if tbl != "" {
		q += ` AND tbl_name = ? COLLATE NOCASE`
		args = append(args, tbl)
	}

	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	set := map[string]bool{}
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return nil, errw(err)
		}
		// SQLite resolves table names case-insensitively, so key by lower case.
		set[strings.ToLower(name)] = true
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return set, nil
}

// fromTableClause returns the FROM clause target for tbl: the quoted table
// name, followed by NOT INDEXED if notIndexed is true.
func fromTableClause(tbl string, notIndexed bool) string {
	s := stringz.DoubleQuote(tbl)
	if notIndexed {
		s += " NOT INDEXED"
	}
	return s
}

// getTblRowCounts returns the number of rows in each table. If a table named
// in tblNames is dropped by concurrent DDL between enumeration and the COUNT
// batch here, the batch fails with "no such table"; getTblRowCounts then falls
// back to per-table COUNTs for that batch (countTblsIndividually) and records
// -1 for any table that has since vanished. The caller (getAllTableMetadata)
// omits such tables from the results.
func getTblRowCounts(ctx context.Context, db sqlz.DB, tblNames []string) ([]int64, error) {
	log := lg.FromContext(ctx)

	// See: https://stackoverflow.com/questions/7524612/how-to-count-rows-from-multiple-tables-in-sqlite
	//
	// Several approaches were benchmarked. Ultimately the union-based
	// query was selected.
	//
	// BenchmarkGetTblRowCounts/benchGetTblRowCountsBaseline-16         	     864	  43631750 ns/op
	// BenchmarkGetTblRowCounts/getTblRowCounts-16                      	    3948	   9126191 ns/op
	//
	// That query looks like:
	//
	//  SELECT COUNT(*) FROM "actor"
	//  UNION ALL
	//  SELECT COUNT(*) FROM "address"
	//  UNION ALL
	//  SELECT COUNT(*) FROM "category"
	//
	// Note that there is a limit (SQLITE_MAX_COMPOUND_SELECT)
	// to the number of "terms" (SELECT clauses) in a query.
	// See https://www.sqlite.org/limits.html#max_compound_select
	//
	// Thus if len(tblNames) > 500, we need to execute multiple queries.
	const maxCompoundSelect = 500

	// Tables with a libSQL vector index must be counted with NOT INDEXED.
	vecIdxTbls, err := getLibSQLVectorIndexedTables(ctx, db, "")
	if err != nil {
		return nil, err
	}

	var (
		tblCounts = make([]int64, len(tblNames))
		sb        strings.Builder
		query     string
		terms     int
		j         int
	)

	for i := 0; i < len(tblNames); i++ {
		if terms > 0 {
			sb.WriteString(" UNION ALL ")
		}
		sb.WriteString("SELECT COUNT(*) FROM " + fromTableClause(tblNames[i], vecIdxTbls[strings.ToLower(tblNames[i])]))
		terms++

		if terms != maxCompoundSelect && i != len(tblNames)-1 {
			continue
		}

		query = sb.String()

		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			wrapped := errw(err)
			if errz.Has[*driver.NotExistError](wrapped) {
				// A table enumerated earlier in the scan was dropped by
				// concurrent DDL before we could COUNT it, which fails the
				// whole compound statement. Fall back to per-table COUNTs
				// across the current batch, recording -1 for any name that
				// has since vanished, so one dropped table doesn't abort the
				// whole source scan.
				batchEnd := j + terms
				if err = countTblsIndividually(ctx, db, tblNames[j:batchEnd], tblCounts[j:batchEnd], vecIdxTbls); err != nil {
					return nil, err
				}
				j = batchEnd
				terms = 0
				sb.Reset()
				continue
			}
			return nil, wrapped
		}

		for rows.Next() {
			err = rows.Scan(&tblCounts[j])
			if err != nil {
				sqlz.CloseRows(log, rows)
				return nil, errw(err)
			}
			j++
			progress.Incr(ctx, 1)
			debugz.DebugSleep(ctx)
		}

		if err = rows.Err(); err != nil {
			sqlz.CloseRows(log, rows)
			return nil, errw(err)
		}

		err = rows.Close()
		if err != nil {
			return nil, errw(err)
		}

		terms = 0
		sb.Reset()
	}

	return tblCounts, nil
}

// countTblsIndividually issues a per-table SELECT COUNT(*) for each name in
// names, writing the result to the matching slot in counts. Tables that have
// vanished (NotExistError) are recorded as -1; any other error aborts. This is
// the fallback path used by getTblRowCounts when the UNION ALL batch fails
// because of a concurrent DROP TABLE.
func countTblsIndividually(ctx context.Context, db sqlz.DB, names []string, counts []int64,
	vecIdxTbls map[string]bool,
) error {
	for i, name := range names {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		var count int64
		err := db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM "+fromTableClause(name, vecIdxTbls[strings.ToLower(name)])).Scan(&count)
		if err != nil {
			wrapped := errw(err)
			if errz.Has[*driver.NotExistError](wrapped) {
				counts[i] = -1
				continue
			}
			return wrapped
		}
		counts[i] = count
		progress.Incr(ctx, 1)
		debugz.DebugSleep(ctx)
	}
	return nil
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

// applyTableDDLMetadata parses a table's CREATE DDL to populate the
// metadata SQLite exposes nowhere else: CHECK constraints, the
// AUTOINCREMENT column flag, and generated-column expressions. Parse
// failures are logged at debug level and swallowed; the column and
// constraint metadata already gathered via pragmas stays intact, and
// inspect never fails on un-parseable DDL.
func applyTableDDLMetadata(ctx context.Context, ddl string, tblMeta *metadata.Table) {
	if ddl == "" {
		return
	}
	log := lg.FromContext(ctx)

	if checks, err := sqlparser.ExtractCheckConstraints(ddl); err != nil {
		log.Debug("sqlite3: failed to parse CHECK constraints from DDL; skipping",
			lga.Table, tblMeta.Name, lga.Err, err)
	} else {
		for _, c := range checks {
			tblMeta.CheckConstraints = append(tblMeta.CheckConstraints, &metadata.CheckConstraint{
				Name:   c.Name,
				Table:  tblMeta.Name,
				Clause: c.Clause,
			})
		}
	}

	colInfo, err := sqlparser.ExtractColumnDDLInfo(ddl)
	if err != nil {
		log.Debug("sqlite3: failed to parse column DDL info; skipping",
			lga.Table, tblMeta.Name, lga.Err, err)
		return
	}
	for _, col := range tblMeta.Columns {
		info, ok := colInfo[col.Name]
		if !ok {
			continue
		}
		col.AutoIncrement = info.AutoIncrement
		// Only attach an expression to a column the pragma already
		// flagged as generated, so a stray AS-clause parse can't
		// mislabel an ordinary column.
		if col.Generated && info.GeneratedExpr != "" {
			col.GeneratedExpr = info.GeneratedExpr
		}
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

// getTypeOfColumn executes "SELECT typeof(colName)", returning the first result.
// Empty string is returned if there are no rows in that table, as SQLite determines
// type on a per-cell basis, not per-column.
func getTypeOfColumn(ctx context.Context, db sqlz.DB, tblName, colName string) (string, error) {
	colTypeQuery := fmt.Sprintf(`SELECT typeof(%s) FROM %s LIMIT 1`,
		stringz.DoubleQuote(colName), stringz.DoubleQuote(tblName))

	var colType string
	if err := db.QueryRowContext(ctx, colTypeQuery).Scan(&colType); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}

		return "", errw(err)
	}

	return colType, nil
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

package rqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// recordMetaFromColumnTypes builds record.Meta for colTypes returned by
// gorqlite. The shape matches the sqlite3 driver's helper: the SQL is
// SQLite's, so the column-type names and affinity rules apply verbatim.
func recordMetaFromColumnTypes(ctx context.Context, colTypes []*sql.ColumnType, kindHints map[int]kind.Kind,
) (record.Meta, error) {
	// kindHints carries forced result-column kinds recorded during rendering
	// (e.g. sum() pinned to kind.Decimal). rqlite is SQLite-backed and reports
	// no usable type for such expressions. See issue #839.
	sColTypeData := make([]*record.ColumnTypeData, len(colTypes))
	ogColNames := make([]string, len(colTypes))
	for i, colType := range colTypes {
		dbTypeName := colType.DatabaseTypeName()
		knd := kindFromDBTypeName(ctx, colType.Name(), dbTypeName, colType.ScanType())
		if hint, ok := kindHints[i]; ok {
			knd = hint
		}
		colTypeData := record.NewColumnTypeData(colType, knd)
		setScanType(ctx, colTypeData)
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

// setScanType normalizes colType.ScanType to the appropriate
// sql.NullTYPE (or rtypeNullTime, for time-kind columns). If the
// driver-supplied scan type is nil — which gorqlite produces for some
// column shapes — the destination is chosen from colType.Kind alone.
func setScanType(ctx context.Context, colType *record.ColumnTypeData) {
	scanType, knd := colType.ScanType, colType.Kind

	if scanType != nil {
		switch scanType {
		default:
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
			// no change.
		}
	}

	switch knd { //nolint:exhaustive
	default:
		lg.FromContext(ctx).Warn(
			"Unknown kind for col",
			lga.Col, colType.Name,
			lga.DBType, colType.DatabaseTypeName,
		)
		scanType = sqlz.RTypeAny
	case kind.Text:
		scanType = sqlz.RTypeNullString
	case kind.UUID:
		// SQLite doesn't enforce the declared type, so a column declared
		// UUID can hold a value of any storage class. Leave the scan type
		// open, as the sqlite3 driver does, so that an integer value isn't
		// turned into text.
		scanType = sqlz.RTypeAny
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
	}

	colType.ScanType = scanType
}

// kindFromDBTypeName resolves a SQLite-affinity column type to its
// kind.Kind. The rules are SQLite's, so the implementation is a copy
// of the sqlite3 driver's. See
// https://www.sqlite.org/datatype3.html#determination_of_column_affinity.
//
// dbTypeName may be empty (e.g. for COUNT(*)); scanType, when non-nil,
// is used to break the tie.
func kindFromDBTypeName(ctx context.Context, colName, dbTypeName string, scanType reflect.Type) kind.Kind {
	log := lg.FromContext(ctx)
	if dbTypeName == "" {
		if scanType == nil {
			// Per the SQLite docs, a column with no declared type has
			// affinity BLOB; that's the safest fallback when we have
			// no scan-type hint either.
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

	// Strip any parameterized suffix (e.g. "VARCHAR(255)" -> "VARCHAR").
	if i := strings.IndexRune(dbTypeName, '('); i > 0 {
		dbTypeName = dbTypeName[0:i]
	}

	// SQLite reports a multi-word declared type as written, so collapse
	// its whitespace. Thus "UUID  TEXT " becomes "UUID TEXT".
	dbTypeName = strings.Join(strings.Fields(dbTypeName), " ")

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
		// NUMERIC could be int, float, or big decimal; Decimal is the
		// safest sink because it accepts any numeric value.
		knd = kind.Decimal
	}

	if knd != kind.Unknown {
		return knd
	}

	// Fall back to SQLite affinity rules. SQLite's default affinity is
	// NUMERIC; sq surfaces that as kind.Text.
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

// DBTypeForKind returns the SQLite database type for kind.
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

// newRecordFromScanRow converts a Scan row into a record.Record. The
// shape mirrors the sqlite3 driver's helper. Two rqlite-specific
// quirks are handled here:
//
//   - gorqlite hands back JSON numbers as float64, so for kind.Int
//     columns the float64 is coerced to int64. For kind.Decimal
//     columns the value is shaped as decimal.Decimal, with a
//     whole-number coercion to int64 that mirrors SQLite's NUMERIC
//     affinity (mattn/go-sqlite3 surfaces integer-valued NUMERIC
//     cells as int64; we match that so the cross-driver record
//     contract is honored).
//   - The scan destination for kind.Decimal columns is
//     *decimal.NullDecimal (set in setScanType), so that case is
//     unwrapped here too.
//
//nolint:funlen,gocognit
func newRecordFromScanRow(meta record.Meta, row []any) (rec record.Record) {
	rec = make([]any, len(row))

	for i := range row {
		if row[i] == nil {
			rec[i] = nil
			continue
		}

		col := row[i]
		if ptr, ok := col.(*any); ok {
			col = *ptr
		}

		switch col := col.(type) {
		default:
			rec[i] = col
			continue
		case nil:
			rec[i] = nil
		case *int64:
			record.SetKindIfUnknown(meta, i, kind.Int)
			rec[i] = *col
		case int64:
			record.SetKindIfUnknown(meta, i, kind.Int)
			rec[i] = col
		case *float64:
			rec[i] = coerceFloat64(meta, i, *col)
		case float64:
			rec[i] = coerceFloat64(meta, i, col)
		case *bool:
			record.SetKindIfUnknown(meta, i, kind.Bool)
			rec[i] = *col
		case bool:
			record.SetKindIfUnknown(meta, i, kind.Bool)
			rec[i] = col
		case *string:
			record.SetKindIfUnknown(meta, i, kind.Text)
			rec[i] = *col
		case string:
			record.SetKindIfUnknown(meta, i, kind.Text)
			rec[i] = col
		case *[]byte:
			if col == nil || *col == nil {
				rec[i] = nil
				continue
			}
			if meta[i].Kind() != kind.Bytes {
				rec[i] = string(*col)
				record.SetKindIfUnknown(meta, i, kind.Text)
				continue
			}
			if len(*col) == 0 {
				rec[i] = []byte{}
			} else {
				dest := make([]byte, len(*col))
				copy(dest, *col)
				rec[i] = dest
			}
			record.SetKindIfUnknown(meta, i, kind.Bytes)
		case *sql.NullInt64:
			if col.Valid {
				rec[i] = col.Int64
			} else {
				rec[i] = nil
			}
			record.SetKindIfUnknown(meta, i, kind.Int)
		case *sql.NullString:
			if col.Valid {
				rec[i] = col.String
			} else {
				rec[i] = nil
			}
			record.SetKindIfUnknown(meta, i, kind.Text)
		case *sql.RawBytes:
			if col == nil || *col == nil {
				rec[i] = nil
				continue
			}
			knd := meta[i].Kind()
			if len(*col) == 0 {
				if knd == kind.Bytes {
					rec[i] = []byte{}
				} else {
					var s string
					rec[i] = s
					record.SetKindIfUnknown(meta, i, kind.Text)
				}
				continue
			}
			dest := make([]byte, len(*col))
			copy(dest, *col)
			if knd == kind.Bytes {
				rec[i] = dest
			} else {
				rec[i] = string(dest)
				record.SetKindIfUnknown(meta, i, kind.Text)
			}
		case *sql.NullFloat64:
			if col.Valid {
				rec[i] = col.Float64
			} else {
				rec[i] = nil
			}
			record.SetKindIfUnknown(meta, i, kind.Float)
		case *decimal.NullDecimal:
			if !col.Valid {
				rec[i] = nil
			} else {
				rec[i] = col.Decimal
			}
			record.SetKindIfUnknown(meta, i, kind.Decimal)
		case *decimal.Decimal:
			rec[i] = *col
			record.SetKindIfUnknown(meta, i, kind.Decimal)
		case decimal.Decimal:
			rec[i] = col
			record.SetKindIfUnknown(meta, i, kind.Decimal)
		case *sql.NullBool:
			if col.Valid {
				rec[i] = col.Bool
			} else {
				rec[i] = nil
			}
			record.SetKindIfUnknown(meta, i, kind.Bool)
		case *sql.NullTime:
			if col.Valid {
				rec[i] = col.Time
			} else {
				rec[i] = nil
			}
			record.SetKindIfUnknown(meta, i, kind.Datetime)
		case *nullTime:
			// No SetKindIfUnknown call here: *nullTime is only allocated
			// for columns already classified as kind.Datetime/Date, so
			// the kind is never unknown at this point.
			switch {
			case !col.Valid:
				rec[i] = nil
			case col.IsTime:
				rec[i] = col.Time
			default:
				rec[i] = col.String
			}
		case *time.Time:
			rec[i] = *col
			record.SetKindIfUnknown(meta, i, kind.Datetime)
		case time.Time:
			rec[i] = col
			record.SetKindIfUnknown(meta, i, kind.Datetime)
		}
	}

	return rec
}

// coerceFloat64 reshapes a float64 to the type implied by the
// column's kind. gorqlite returns every JSON number as float64 so we
// have to demote back to int64 for integer columns; otherwise the
// cross-driver record contract (int columns yield int64) is broken.
// Decimal columns yield a decimal.Decimal, including whole-number
// values: mattn/go-sqlite3 and the other drivers surface a NUMERIC
// column as a decimal regardless of whether the stored value happens
// to be an integer, so rqlite matches that (see issue #839).
//
// Unknown kinds pass through as float64 and have the kind set to
// Float, mirroring the original behavior.
//
// The float64 round trip loses precision for an integer beyond 2^53,
// which also affects sq diff --data: it matches rows by integer primary
// key, and two distinct large keys can decode to the same int64. This is
// accepted until gorqlite decodes numbers exactly (planned upstream).
func coerceFloat64(meta record.Meta, i int, v float64) any {
	switch meta[i].Kind() { //nolint:exhaustive
	case kind.Int:
		return int64(v)
	case kind.Bool:
		return v != 0
	case kind.Decimal:
		return decimal.NewFromFloat(v)
	default:
		record.SetKindIfUnknown(meta, i, kind.Float)
		return v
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
// key column of a table with no such index is the rowid alias. This mirrors
// the sqlite3 driver's helper of the same name.
func noPKIndexExpr(tblExpr string) string {
	return "NOT EXISTS (SELECT 1 FROM pragma_index_list(" + tblExpr + ") WHERE origin = 'pk')"
}

// getTableMetadata returns metadata for a single table. The shape
// mirrors the sqlite3 driver's helper. Virtual-table BaseType
// recovery via SELECT typeof() is omitted; rqlite users are
// unlikely to be hitting FTS5/r-tree tables.
func getTableMetadata(ctx context.Context, db sqlz.DB, tblName string) (*metadata.Table, error) {
	log := lg.FromContext(ctx)
	tblMeta := &metadata.Table{Name: tblName}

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
	// and use its stored spelling for subsequent metadata lookups (gh1311).
	const tpl = `SELECT
(SELECT COUNT(*) FROM %s),
(SELECT name FROM sqlite_master WHERE name = ? COLLATE NOCASE AND type IN ('table','view') LIMIT 1),
(SELECT type FROM sqlite_master WHERE name = ? COLLATE NOCASE AND type IN ('table','view') LIMIT 1),
(SELECT 1 FROM sqlite_master WHERE name = ? COLLATE NOCASE
 AND type = 'table' AND substr("sql",0,21) == 'CREATE VIRTUAL TABLE') AS is_virtual,
(SELECT name FROM pragma_database_list ORDER BY seq LIMIT 1)`

	var schemaName string
	var catalogName, dbTableType sql.NullString
	// is_virtual is read as NullFloat64 because rqlite returns
	// integer SQL literals as JSON numbers, which can't scan into
	// sql.NullBool. NULL means not a virtual table; any non-zero
	// value means virtual.
	var isVirtualTbl sql.NullFloat64
	query := fmt.Sprintf(tpl, stringz.DoubleQuote(tblMeta.Name))
	err := db.QueryRowContext(ctx, query, tblMeta.Name, tblMeta.Name, tblMeta.Name).Scan(
		&tblMeta.RowCount, &catalogName, &dbTableType, &isVirtualTbl, &schemaName,
	)
	if err != nil {
		return nil, errw(err)
	}
	if !catalogName.Valid || !dbTableType.Valid {
		return nil, driver.NewNotExistError(errz.Errorf("rqlite: table {%s} not found", tblName), "")
	}
	tblMeta.Name = catalogName.String
	tblMeta.DBTableType = dbTableType.String

	switch {
	case isVirtualTbl.Valid && isVirtualTbl.Float64 != 0:
		tblMeta.TableType = sqlz.TableTypeVirtual
	case tblMeta.DBTableType == sqlz.TableTypeView:
		tblMeta.TableType = sqlz.TableTypeView
	case tblMeta.DBTableType == sqlz.TableTypeTable:
		tblMeta.TableType = sqlz.TableTypeTable
	default:
	}

	tblMeta.FQName = schemaName + "." + tblMeta.Name

	// pragma_table_xinfo is used (rather than table_info) because it also
	// reports generated columns, which table_info omits; its hidden field
	// is 0 for an ordinary column, 1 for a virtual-table hidden column
	// (skipped), 2 for a VIRTUAL generated column, and 3 for a STORED one.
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
		col := &metadata.Column{}
		var notnull, hidden int64
		var noPKIndex bool
		defaultValue := &sql.NullString{}
		pkValue := &sql.NullInt64{}
		if err = rows.Scan(
			&col.Position, &col.Name, &col.ColumnType, &notnull, defaultValue, pkValue, &hidden, &noPKIndex,
		); err != nil {
			return nil, errw(err)
		}
		// cid counts from 0, but Position counts from 1, as on the other
		// drivers (gh1570).
		col.Position++
		if hidden == 1 {
			// Virtual-table hidden column: excluded to match the
			// user-visible column set pragma_table_info reports.
			continue
		}
		col.Generated = hidden == 2 || hidden == 3
		col.PrimaryKey = pkValue.Int64 > 0
		col.BaseType, col.TypeParams = sqlparser.ColumnTypeFields(col.ColumnType)
		isRowidAlias := col.PrimaryKey && noPKIndex
		col.Nullable = notnull == 0 && !isRowidAlias
		col.DefaultValue = defaultValue.String
		col.Kind = kindFromDBTypeName(ctx, col.Name, col.ColumnType, nil)
		tblMeta.Columns = append(tblMeta.Columns, col)
	}

	if err = rows.Err(); err != nil {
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

	// Triggers attach to both tables and views (INSTEAD OF triggers).
	tblMeta.Triggers, err = getTableTriggers(ctx, db, tblMeta.Name)
	if err != nil {
		return nil, err
	}

	if tblMeta.TableType != sqlz.TableTypeTable {
		return tblMeta, nil
	}

	applyTableDDLMetadata(ctx, ddl, tblMeta)

	outgoing, fkErr := getTableForeignKeys(ctx, db, tblMeta.Name)
	if fkErr != nil {
		return nil, errz.Wrapf(fkErr, "rqlite: failed to read foreign keys for {%s}", tblMeta.Name)
	}
	incoming, fkErr := getTableIncomingFKs(ctx, db, tblMeta.Name)
	if fkErr != nil {
		return nil, errz.Wrapf(fkErr, "rqlite: failed to read incoming foreign keys for {%s}", tblMeta.Name)
	}
	tblMeta.FK = metadata.NewFKGroup(outgoing, incoming)

	tblMeta.UniqueConstraints, tblMeta.Indexes, err = getTableIndexes(ctx, db, tblMeta.Name)
	if err != nil {
		return nil, errz.Wrapf(err, "rqlite: failed to read indexes for {%s}", tblMeta.Name)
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
			log.Debug("rqlite: dropping index with only expression keys",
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
const fkTargetColExpr = `COALESCE(fkl."to",
  (SELECT ti.name FROM pragma_table_info(fkl."table") AS ti WHERE ti.pk = fkl.seq + 1),
  '')`

// getTableIncomingFKs returns the foreign-key constraints declared on
// other tables in this database whose referenced side is tblName. The
// query joins sqlite_master to pragma_foreign_key_list so the entire
// schema is swept in a single round-trip rather than via Go-side
// iteration. The match on the referenced table is case-insensitive
// because pragma_foreign_key_list reports it as spelled in the
// REFERENCES clause (gh1311).
func getTableIncomingFKs(ctx context.Context, db sqlz.DB, tblName string) ([]*metadata.ForeignKey, error) {
	log := lg.FromContext(ctx)

	// Filter virtual tables and internal "sqlite_" tables out of m.type='table'.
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

// getTableForeignKeys returns the outgoing foreign-key constraints
// declared on tblName, using SQLite's pragma_foreign_key_list. Returns
// nil if the table has no foreign keys. Composite foreign keys are
// returned as a single ForeignKey whose Columns/RefColumns slices are
// populated in the order returned by pragma_foreign_key_list (ORDER BY id, seq).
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
LEFT JOIN sqlite_master AS m ON m.name = fkl."table" COLLATE NOCASE AND m.type = 'table'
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

// getAllTableMetadata returns metadata for every table in db's schema,
// including outgoing foreign keys, unique constraints, and indexes.
// Cross-table linking (FK.Incoming) is handled at the Source level by
// metadata.LinkForeignKeys.
func getAllTableMetadata(ctx context.Context, db sqlz.DB, schemaName string) ([]*metadata.Table, error) {
	log := lg.FromContext(ctx)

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
ORDER BY m.name, p.cid
`

	var (
		tblMetas []*metadata.Table
		tblNames []string
		tblDDLs  = make(map[string]string)
		curTblName,
		curTblType,
		curTblDDL string
		// is_virtual is a CASE expression, not a typed column. rqlite
		// returns it as a JSON number so we read it as float64 and
		// treat any non-zero value as virtual.
		curTblIsVirtual float64
		curTblMeta      *metadata.Table
	)

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	for rows.Next() {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}

		col := &metadata.Column{}
		var notnull, hidden int64
		var noPKIndex bool
		colDefault := &sql.NullString{}
		pkValue := &sql.NullInt64{}

		if err = rows.Scan(
			&curTblName, &curTblType, &col.Position, &col.Name, &col.ColumnType,
			&notnull, colDefault, pkValue, &hidden, &curTblIsVirtual, &curTblDDL, &noPKIndex,
		); err != nil {
			return nil, errw(err)
		}
		col.Position++ // cid counts from 0; see getTableMetadata.

		if strings.HasPrefix(curTblName, "sqlite_") {
			// Skip system tables such as sqlite_sequence.
			continue
		}

		if curTblMeta == nil || curTblMeta.Name != curTblName {
			// Capture the DDL from m.sql (same for all rows of this table).
			tblDDLs[curTblName] = curTblDDL
			curTblMeta = &metadata.Table{
				Name:        curTblName,
				FQName:      schemaName + "." + curTblName,
				DBTableType: curTblType,
			}
			switch {
			case curTblIsVirtual != 0:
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
		col.PrimaryKey = pkValue.Int64 > 0
		col.BaseType, col.TypeParams = sqlparser.ColumnTypeFields(col.ColumnType)
		isRowidAlias := col.PrimaryKey && noPKIndex
		col.Nullable = notnull == 0 && !isRowidAlias
		col.DefaultValue = colDefault.String
		col.Kind = kindFromDBTypeName(ctx, col.Name, col.ColumnType, nil)
		curTblMeta.Columns = append(curTblMeta.Columns, col)
	}

	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	rowCounts, err := getTblRowCounts(ctx, db, tblNames)
	if err != nil {
		return nil, errw(err)
	}

	// Assign counts, omitting any table that vanished mid-scan (recorded as -1
	// by getTblRowCounts): a dropped table must not appear in the results with
	// a nonsensical count.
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

	// Enrich each table/view with the DDL-derived metadata SQLite exposes
	// nowhere else (view definitions, CHECK constraints, AUTOINCREMENT,
	// generated-column expressions), triggers, outgoing foreign keys,
	// unique constraints, and indexes. The DDL was captured from m.sql
	// during the bulk scan above, so no additional round-trip is needed
	// for DDL. Cross-table linking (FK.Incoming) is handled at the Source
	// level by metadata.LinkForeignKeys.
	for _, tblMeta := range tblMetas {
		ddl := tblDDLs[tblMeta.Name]
		if tblMeta.TableType == sqlz.TableTypeView {
			tblMeta.ViewDefinition = ddl
		}

		// Triggers attach to both tables and views (INSTEAD OF triggers).
		tblMeta.Triggers = allTriggers[tblMeta.Name]

		if tblMeta.TableType != sqlz.TableTypeTable {
			continue
		}

		applyTableDDLMetadata(ctx, ddl, tblMeta)

		outgoing, err := getTableForeignKeys(ctx, db, tblMeta.Name)
		if err != nil {
			return nil, errz.Wrapf(err, "rqlite: failed to read foreign keys for {%s}", tblMeta.Name)
		}
		tblMeta.FK = metadata.NewFKGroup(outgoing, nil)

		tblMeta.UniqueConstraints, tblMeta.Indexes, err = getTableIndexes(ctx, db, tblMeta.Name)
		if err != nil {
			return nil, errz.Wrapf(err, "rqlite: failed to read indexes for {%s}", tblMeta.Name)
		}
	}

	return tblMetas, nil
}

// getTblRowCounts returns the row count of each named table in a
// single round-trip, using the union-based query the sqlite3 driver
// settled on after benchmarking. SQLITE_MAX_COMPOUND_SELECT caps each
// query at 500 SELECT terms, so we batch.
//
// If a table named in tblNames is dropped by a concurrent writer
// between the enumerate step in getAllTableMetadata and the COUNT
// batch here, the UNION ALL fails with "no such table:". We fall
// back to per-table COUNTs for that batch and record -1 for any
// table that has since vanished. The caller (getAllTableMetadata)
// omits such tables from the results.
func getTblRowCounts(ctx context.Context, db sqlz.DB, tblNames []string) ([]int64, error) {
	log := lg.FromContext(ctx)
	const maxCompoundSelect = 500

	tblCounts := make([]int64, len(tblNames))
	var (
		sb    strings.Builder
		terms int
		j     int
	)

	for i := range tblNames {
		if terms > 0 {
			sb.WriteString(" UNION ALL ")
		}
		sb.WriteString("SELECT COUNT(*) FROM " + stringz.DoubleQuote(tblNames[i]))
		terms++

		if terms != maxCompoundSelect && i != len(tblNames)-1 {
			continue
		}

		rows, err := db.QueryContext(ctx, sb.String())
		if err != nil {
			wrapped := errw(err)
			if errz.Has[*driver.NotExistError](wrapped) {
				// A table enumerated by sqlite_master was dropped
				// before we could COUNT it. Fall back to per-table
				// COUNTs across the current batch, recording -1 for
				// any name that has since vanished.
				batchEnd := j + terms
				if err = countTblsIndividually(ctx, db, tblNames[j:batchEnd], tblCounts[j:batchEnd]); err != nil {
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
			if err = rows.Scan(&tblCounts[j]); err != nil {
				sqlz.CloseRows(log, rows)
				return nil, errw(err)
			}
			j++
		}
		if err = rows.Err(); err != nil {
			sqlz.CloseRows(log, rows)
			return nil, errw(err)
		}
		if err = rows.Close(); err != nil {
			return nil, errw(err)
		}

		terms = 0
		sb.Reset()
	}

	return tblCounts, nil
}

// countTblsIndividually issues a per-table SELECT COUNT(*) for each
// name in names, writing the result to the matching slot in counts.
// Tables that have vanished (NotExistError) are recorded as -1; any
// other error aborts. This is the fallback path used by
// getTblRowCounts when the UNION ALL batch fails because of a
// concurrent DROP TABLE.
func countTblsIndividually(ctx context.Context, db sqlz.DB, names []string, counts []int64) error {
	for i, name := range names {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		var count int64
		err := db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM "+stringz.DoubleQuote(name)).Scan(&count)
		if err != nil {
			wrapped := errw(err)
			if errz.Has[*driver.NotExistError](wrapped) {
				counts[i] = -1
				continue
			}
			return wrapped
		}
		counts[i] = count
	}
	return nil
}

// getSourceMetadata builds the Source-level metadata for grip.
// Schema/version come from a small composite query; tables come from
// getAllTableMetadata (or are skipped when noSchema is true).
func getSourceMetadata(ctx context.Context, src *source.Source, db sqlz.DB, noSchema bool,
) (*metadata.Source, error) {
	md := &metadata.Source{
		Handle:   src.Handle,
		Driver:   drivertype.Rqlite,
		DBDriver: dbDrvr,
		Location: src.Location,
		Catalog:  "default",
	}

	const q = `SELECT sqlite_version(), (SELECT name FROM pragma_database_list ORDER BY seq LIMIT 1)`
	if err := db.QueryRowContext(ctx, q).Scan(&md.DBVersion, &md.Schema); err != nil {
		return nil, errw(err)
	}
	if v, semverErr := parseSemver(md.DBVersion); semverErr != nil {
		lg.FromContext(ctx).Warn("Cannot derive db_semver from db_version",
			lga.Err, semverErr, lga.Version, md.DBVersion)
	} else {
		md.DBSemver = v
	}
	md.DBProduct = "rqlite (SQLite " + md.DBVersion + ")"
	md.Name = md.Schema
	md.FQName = md.Schema

	if noSchema {
		return md, nil
	}

	var err error
	md.Tables, err = getAllTableMetadata(ctx, db, md.Schema)
	if err != nil {
		return nil, err
	}
	metadata.LinkForeignKeys(lg.FromContext(ctx), md)
	md.RecomputeTableCounts()

	return md, nil
}

// getTableDDL returns the CREATE statement text recorded in
// sqlite_master for the named table or view, or empty string if no such
// row exists (or its sql is NULL). The shape mirrors the sqlite3 driver's
// helper; the DDL semantics are identical (rqlite is SQLite-over-HTTP).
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
	return ddl, nil
}

// applyTableDDLMetadata supplements the pragma results with the table's DDL.
func applyTableDDLMetadata(ctx context.Context, ddl string, tblMeta *metadata.Table) {
	if ddl == "" {
		return
	}
	if err := sqlparser.ApplyTableDDLInfo(ddl, tblMeta); err != nil {
		lg.FromContext(ctx).Debug("rqlite: failed to parse table DDL; skipping CHECK constraints and column DDL info",
			lga.Table, tblMeta.Name, lga.Err, err)
	}
}

// buildRqliteTrigger constructs a *metadata.Trigger from its raw parts via
// the shared sqlparser.BuildTrigger, logging a parse failure with the
// rqlite driver prefix. The graceful fallback (raw Definition kept,
// structured fields left empty) and Trigger.Enabled staying nil live in
// sqlparser.BuildTrigger, shared with the sqlite3 driver.
func buildRqliteTrigger(ctx context.Context, name, tblName, ddl string) *metadata.Trigger {
	trg, parseErr := sqlparser.BuildTrigger(name, tblName, ddl)
	if parseErr != nil {
		lg.FromContext(ctx).Debug("rqlite: failed to parse trigger DDL; keeping raw definition",
			lga.Name, name, lga.Err, parseErr)
	}
	return trg
}

// getAllTableTriggers fetches all triggers for the database in a single
// round-trip and returns them grouped by table name. It is the bulk
// counterpart of getTableTriggers; per-trigger construction is shared
// via buildRqliteTrigger.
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
		var name, tblName, ddl string
		if err = rows.Scan(&name, &tblName, &ddl); err != nil {
			return nil, errw(err)
		}
		byTable[tblName] = append(byTable[tblName], buildRqliteTrigger(ctx, name, tblName, ddl))
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return byTable, nil
}

// getTableTriggers returns the triggers attached to tblName, reading them
// from sqlite_master (type='trigger') and parsing each trigger's DDL for
// its timing and firing events. A parse failure keeps the raw Definition
// and leaves the structured fields empty. Trigger.Enabled stays nil;
// SQLite has no enabled/disabled concept.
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
		var name, ddl string
		if err = rows.Scan(&name, &ddl); err != nil {
			return nil, errw(err)
		}
		triggers = append(triggers, buildRqliteTrigger(ctx, name, tblName, ddl))
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return triggers, nil
}

// semverRx matches a leading dotted-numeric version token (up to three parts).
var semverRx = regexp.MustCompile(`^v?(\d+(?:\.\d+){0,2})`)

// parseSemver normalizes the SQLite version string rqlite reports to canonical
// semver (e.g. "v3.45.1").
func parseSemver(raw string) (string, error) {
	m := semverRx.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return "", errz.Errorf("no semver in rqlite version string: %q", raw)
	}
	v := semver.Canonical("v" + m[1])
	if !semver.IsValid(v) {
		return "", errz.Errorf("invalid rqlite semver %q from %q", v, raw)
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

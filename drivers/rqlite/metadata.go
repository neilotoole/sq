package rqlite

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
	"time"

	"github.com/shopspring/decimal"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/drivers/sqlite3/sl3shared"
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
//
// If tblName is a virtual table or view that can't be read, the returned metadata
// has [metadata.Table.Error] set.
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
%s,
(SELECT name FROM sqlite_master WHERE name = ? COLLATE NOCASE AND type IN ('table','view') LIMIT 1),
(SELECT type FROM sqlite_master WHERE name = ? COLLATE NOCASE AND type IN ('table','view') LIMIT 1),
(SELECT 1 FROM sqlite_master WHERE name = ? COLLATE NOCASE
 AND type = 'table' AND substr("sql",0,21) == 'CREATE VIRTUAL TABLE') AS is_virtual,
` + sl3shared.MaybeFKParentExpr

	countExpr := "(SELECT COUNT(*) FROM " + stringz.DoubleQuote(tblMeta.Name) + ")"
	if counts == driver.NoRowCounts {
		// The count is never run, but SQLite still looks up the table, so the
		// query fails in the same way if the table doesn't exist, or if it's a
		// view of a table that doesn't.
		countExpr = "CASE WHEN 0 THEN " + countExpr + " ELSE -1 END"
	}

	var catalogName, dbTableType sql.NullString
	// is_virtual is read as NullFloat64 because rqlite returns
	// integer SQL literals as JSON numbers, which can't scan into
	// sql.NullBool. NULL means not a virtual table; any non-zero
	// value means virtual.
	var isVirtualTbl sql.NullFloat64
	var maybeFKParent float64
	query := fmt.Sprintf(tpl, countExpr)
	err := db.QueryRowContext(ctx, query,
		tblMeta.Name, tblMeta.Name, tblMeta.Name, sl3shared.FKParentParam(tblMeta.Name),
	).Scan(
		&tblMeta.RowCount, &catalogName, &dbTableType, &isVirtualTbl, &maybeFKParent,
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

	tblMeta.FQName = defaultSchema + "." + tblMeta.Name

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
		// A view or virtual table has no foreign keys or indexes of its own, but a
		// foreign key of another table can reference it.
		if maybeFKParent != 0 {
			incoming, fkErr := getTableIncomingFKs(ctx, db, tblMeta.Name)
			if fkErr != nil {
				return nil, errz.Wrapf(fkErr, "rqlite: failed to read incoming foreign keys for {%s}", tblMeta.Name)
			}
			tblMeta.FK = metadata.NewFKGroup(nil, incoming)
		}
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

	idxs, err := getIndexes(ctx, db, tblMeta.Name)
	if err != nil {
		return nil, errz.Wrapf(err, "rqlite: failed to read indexes for {%s}", tblMeta.Name)
	}
	tblMeta.UniqueConstraints, tblMeta.Indexes = idxs[tblMeta.Name].uniques, idxs[tblMeta.Name].indexes

	return tblMeta, nil
}

// keyTablesCond limits a query of sqlite_master, aliased as m, to the tables
// that can have foreign keys and indexes. It leaves out views, virtual tables
// and SQLite's internal "sqlite_" tables. The "_" is escaped because in LIKE it
// matches any character.
const keyTablesCond = `m.type = 'table'
  AND m.name NOT LIKE 'sqlite\_%' ESCAPE '\'
  AND substr(COALESCE(m.sql, ''), 1, 20) != 'CREATE VIRTUAL TABLE'`

// tableIndexes holds the unique constraints and indexes of a table. Either
// slice may be nil.
type tableIndexes struct {
	uniques []*metadata.UniqueConstraint
	indexes []*metadata.Index
}

// getIndexes returns the unique constraints and indexes of table tblName, or
// of every table if tblName is empty, by table name. A table without any may
// be absent from the map. It makes a single query, because each query is an
// HTTP request (gh2262).
//
// Unique constraints are derived from the pragma_index_list rows whose origin
// is 'u' (CREATE TABLE ... UNIQUE). An index that backs a primary key has
// origin 'pk', and one from CREATE INDEX has origin 'c'.
func getIndexes(ctx context.Context, db sqlz.DB, tblName string) (map[string]tableIndexes, error) {
	log := lg.FromContext(ctx)

	q := `SELECT m.name, il.name, il."unique", il.origin, ii.name
FROM sqlite_master AS m
JOIN pragma_index_list(m.name) AS il
JOIN pragma_index_info(il.name) AS ii
WHERE ` + keyTablesCond
	var args []any
	if tblName != "" {
		q += "\n  AND m.name = ?"
		args = append(args, tblName)
	}
	q += "\nORDER BY m.name, il.seq, ii.seqno"

	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	// There's a row for each key column. The rows of an index are adjacent.
	var (
		all     []*metadata.Index
		origins []string
		cur     *metadata.Index
	)
	for rows.Next() {
		var (
			tbl, name, origin string
			uniqueFlag        int64
			col               sql.NullString
		)
		if err = rows.Scan(&tbl, &name, &uniqueFlag, &origin, &col); err != nil {
			return nil, errw(err)
		}
		// Index names are unique within a schema.
		if cur == nil || cur.Name != name {
			cur = &metadata.Index{Name: name, Table: tbl, Unique: uniqueFlag != 0, Primary: origin == "pk"}
			all = append(all, cur)
			origins = append(origins, origin)
		}
		// A NULL name marks an expression key position; record the
		// empty-string sentinel so Columns preserves the index's key
		// arity and the position of the expression. See
		// metadata.Index.Columns.
		cur.Columns = append(cur.Columns, col.String)
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	byTable := map[string]tableIndexes{}
	for i, idx := range all {
		if metadata.AllExpressionKeys(idx.Columns) {
			log.Debug("rqlite: dropping index with only expression keys",
				"table", idx.Table, "index", idx.Name)
			continue
		}

		ti := byTable[idx.Table]
		ti.indexes = append(ti.indexes, idx)
		// The PK is reported separately on Column.PrimaryKey, so it isn't
		// repeated as a unique constraint.
		if origins[i] == "u" {
			ti.uniques = append(ti.uniques, &metadata.UniqueConstraint{
				Name:    idx.Name,
				Table:   idx.Table,
				Columns: idx.Columns,
			})
		}
		byTable[idx.Table] = ti
	}
	return byTable, nil
}

// getTableIncomingFKs returns the foreign keys that reference tblName. The
// match ignores case because pragma_foreign_key_list reports the referenced
// table as spelled in the REFERENCES clause (gh1311).
func getTableIncomingFKs(ctx context.Context, db sqlz.DB, tblName string) ([]*metadata.ForeignKey, error) {
	return queryForeignKeys(ctx, db, `fkl."table" = ? COLLATE NOCASE`, tblName)
}

// getTableForeignKeys returns the foreign keys declared on tblName.
func getTableForeignKeys(ctx context.Context, db sqlz.DB, tblName string) ([]*metadata.ForeignKey, error) {
	return queryForeignKeys(ctx, db, `m.name = ?`, tblName)
}

// getAllForeignKeys returns the foreign keys declared on every table, by the
// name of the declaring table.
func getAllForeignKeys(ctx context.Context, db sqlz.DB) (map[string][]*metadata.ForeignKey, error) {
	fks, err := queryForeignKeys(ctx, db, "")
	if err != nil {
		return nil, err
	}
	byTable := map[string][]*metadata.ForeignKey{}
	for _, fk := range fks {
		byTable[fk.Table] = append(byTable[fk.Table], fk)
	}
	return byTable, nil
}

// queryForeignKeys returns the foreign keys that match the SQL condition cond,
// or every foreign key if cond is empty, ordered by declaring table. In cond, m
// is the declaring table's sqlite_master row, and fkl is the foreign key's
// pragma_foreign_key_list row. It makes a single query, because each query is
// an HTTP request (gh2262).
func queryForeignKeys(ctx context.Context, db sqlz.DB, cond string, args ...any) ([]*metadata.ForeignKey, error) {
	// pragma_foreign_key_list returns columns:
	//   id, seq, table, from, to, on_update, on_delete, match
	// One row per (constraint, column-pair). id groups composite FKs, and is
	// unique within the declaring table.
	//
	// The "table" column holds the parent table as spelled in the REFERENCES
	// clause, which may differ in case from the parent's own name (gh1311). The
	// join to ref resolves it to the stored spelling, so RefTable matches the
	// parent's table metadata.
	q := `SELECT m.name, fkl.id, COALESCE(ref.name, fkl."table"), fkl."from", ` + sl3shared.FKTargetColExpr + `,
  fkl.on_update, fkl.on_delete
FROM sqlite_master AS m
JOIN pragma_foreign_key_list(m.name) AS fkl
LEFT JOIN sqlite_master AS ref ON ref.name = fkl."table" COLLATE NOCASE AND ref.type IN ('table', 'view')
WHERE ` + keyTablesCond
	if cond != "" {
		q += "\n  AND " + cond
	}
	q += "\nORDER BY m.name, fkl.id, fkl.seq"

	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	var (
		fks   []*metadata.ForeignKey
		cur   *metadata.ForeignKey
		curID int64
	)
	for rows.Next() {
		var (
			id                            int64
			tbl, refTable, fromCol, toCol string
			onUpdate, onDelete            sql.NullString
		)
		if err = rows.Scan(&tbl, &id, &refTable, &fromCol, &toCol, &onUpdate, &onDelete); err != nil {
			return nil, errw(err)
		}

		if cur == nil || cur.Table != tbl || curID != id {
			curID = id
			cur = &metadata.ForeignKey{
				Table:    tbl,
				RefTable: refTable,
				OnDelete: onDelete.String,
				OnUpdate: onUpdate.String,
			}
			fks = append(fks, cur)
		}
		cur.Columns = append(cur.Columns, fromCol)
		cur.RefColumns = append(cur.RefColumns, toCol)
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
//
// A virtual table or view that can't be read is included, with
// [metadata.Table.Error] set.
func getAllTableMetadata(ctx context.Context, db sqlz.DB, schemaName string, counts driver.RowCounts,
) ([]*metadata.Table, error) {
	var unopenable []*metadata.Table
	tblMetas, tblDDLs, err := readTableColumns(ctx, db, schemaName, nil)
	for range 2 {
		if !mayBeUnopenable(err) {
			break
		}
		// One table that can't be opened fails the scan of the others. Find each
		// such table, and leave it out. If concurrent DDL then breaks another, for
		// example by dropping a table that a view reads, the second try finds it.
		if unopenable, err = getUnopenableTables(ctx, db, schemaName); err != nil {
			return nil, err
		}
		tblMetas, tblDDLs, err = readTableColumns(ctx, db, schemaName, unopenable)
	}
	if err != nil {
		return nil, err
	}

	if tblMetas, err = setTblRowCounts(ctx, db, tblMetas, tblDDLs, counts); err != nil {
		return nil, err
	}

	if len(unopenable) > 0 {
		tblMetas = append(tblMetas, unopenable...)
		slices.SortFunc(tblMetas, func(a, b *metadata.Table) int { return cmp.Compare(a.Name, b.Name) })
	}
	if tblMetas, err = sl3shared.OmitDroppedUnreadable(ctx, db, tblMetas, errw); err != nil {
		return nil, err
	}

	// Fetch the triggers, foreign keys and indexes of all tables in one
	// round-trip each, rather than per table.
	allTriggers, err := getAllTableTriggers(ctx, db)
	if err != nil {
		return nil, err
	}
	allFKs, err := getAllForeignKeys(ctx, db)
	if err != nil {
		return nil, errz.Wrap(err, "rqlite: failed to read foreign keys")
	}
	allIndexes, err := getIndexes(ctx, db, "")
	if err != nil {
		return nil, errz.Wrap(err, "rqlite: failed to read indexes")
	}

	// Enrich each table/view with the DDL-derived metadata SQLite exposes
	// nowhere else (view definitions, CHECK constraints, AUTOINCREMENT,
	// generated-column expressions), triggers, outgoing foreign keys,
	// unique constraints, and indexes. The DDL was captured from m.sql
	// during the bulk scan above, so no additional round-trip is needed
	// for DDL. Cross-table linking (FK.Incoming) is handled at the Source
	// level by metadata.LinkForeignKeys.
	for _, tblMeta := range tblMetas {
		// Triggers attach to both tables and views (INSTEAD OF triggers), and are
		// known even for a view that can't be read.
		tblMeta.Triggers = allTriggers[tblMeta.Name]
		if tblMeta.Error != "" {
			continue
		}

		ddl := tblDDLs[tblMeta.Name]
		if tblMeta.TableType == sqlz.TableTypeView {
			tblMeta.ViewDefinition = ddl
		}

		if tblMeta.TableType != sqlz.TableTypeTable {
			continue
		}

		applyTableDDLMetadata(ctx, ddl, tblMeta)

		tblMeta.FK = metadata.NewFKGroup(allFKs[tblMeta.Name], nil)
		idxs := allIndexes[tblMeta.Name]
		tblMeta.UniqueConstraints, tblMeta.Indexes = idxs.uniques, idxs.indexes
	}

	return tblMetas, nil
}

// readTableColumns returns metadata for each table in db except those in exclude,
// with only its name, type and columns set, and the declaration of each table, by
// name. If a table can't be opened, it fails, unless that table is in exclude.
func readTableColumns(ctx context.Context, db sqlz.DB, schemaName string, exclude []*metadata.Table,
) (tblMetas []*metadata.Table, tblDDLs map[string]string, err error) {
	log := lg.FromContext(ctx)
	excluded, err := sl3shared.TableNamesJSON(exclude)
	if err != nil {
		return nil, nil, err
	}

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
		curTblName,
		curTblType,
		curTblDDL string
		// is_virtual is a CASE expression, not a typed column. rqlite
		// returns it as a JSON number so we read it as float64 and
		// treat any non-zero value as virtual.
		curTblIsVirtual float64
		curTblMeta      *metadata.Table
	)

	rows, err := db.QueryContext(ctx, query, excluded)
	if err != nil {
		return nil, nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	for rows.Next() {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, nil, ctxErr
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
			return nil, nil, errw(err)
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
		return nil, nil, errw(err)
	}

	return tblMetas, tblDDLs, nil
}

// setTblRowCounts sets the row count of each of tblMetas, and returns tblMetas
// without any table that vanished since its columns were read: a dropped table
// must not appear in the results with a nonsensical count. A virtual table or view
// that can't be read is replaced by the metadata of an unreadable table. Arg ddls
// has the declaration of each table, by name.
//
// If counts is driver.NoRowCounts, it sets each count to -1, and tests only
// whether the virtual tables and views can be opened, if there are any. Another
// table that vanished isn't noticed then, and is returned as it was read.
func setTblRowCounts(ctx context.Context, db sqlz.DB, tblMetas []*metadata.Table, ddls map[string]string,
	counts driver.RowCounts,
) ([]*metadata.Table, error) {
	query, tested := getTblRowCounts, tblMetas
	if counts == driver.NoRowCounts {
		query, tested = openTables, nil
		for _, tblMeta := range tblMetas {
			tblMeta.RowCount = -1
			if tblMeta.TableType != sqlz.TableTypeTable {
				tested = append(tested, tblMeta)
			}
		}
	}

	tblNames := make([]string, len(tested))
	for i := range tested {
		tblNames[i] = tested[i].Name
	}
	results, err := query(ctx, db, tblNames)
	if err != nil {
		return nil, err
	}

	vanished := map[*metadata.Table]bool{}
	for i, tblMeta := range tested {
		tblErr := results[i].err
		switch {
		case tblErr == nil:
			tblMeta.RowCount = results[i].val
		case isVanished(tblMeta, tblErr):
			vanished[tblMeta] = true
		case canBeUnreadable(tblMeta, tblErr):
			*tblMeta = *newUnreadableTable(tblMeta.Name, tblMeta.FQName, tblMeta.DBTableType,
				ddls[tblMeta.Name], tblErr)
		default:
			return nil, tblErr
		}
	}
	return slices.DeleteFunc(tblMetas, func(tblMeta *metadata.Table) bool {
		if vanished[tblMeta] {
			sl3shared.LogVanished(ctx, tblMeta.Name)
		}
		return vanished[tblMeta]
	}), nil
}

// getTblRowCounts returns the row count of each of the named tables, or the reason
// that it couldn't be counted, such as that the table was dropped.
//
// It doesn't join a SELECT per table with UNION ALL, as the sqlite3 driver
// does, because preparing about 200 of those crashes the rqlite server where
// threads have small stacks, as in its Alpine image (gh2263). Nor does it use
// one SELECT with a subquery per table, because then a table that can't be
// counted fails the whole query, and the others must be counted again.
func getTblRowCounts(ctx context.Context, db sqlz.DB, names []string) ([]tblResult, error) {
	return selectPerTable(ctx, db, names, "COUNT(*) FROM %s")
}

// getSourceMetadata builds the Source-level metadata for grip.
// The schema is always [defaultSchema]; tables come from
// getAllTableMetadata (or are skipped when noSchema is true).
func getSourceMetadata(ctx context.Context, src *source.Source, db sqlz.DB, noSchema bool,
	counts driver.RowCounts,
) (*metadata.Source, error) {
	md := &metadata.Source{
		Handle:   src.Handle,
		Driver:   drivertype.Rqlite,
		DBDriver: dbDrvr,
		Location: src.Location,
		Catalog:  defaultCatalog,
		Schema:   defaultSchema,
	}

	const q = `SELECT sqlite_version()`
	var sqliteVersion string
	if err := db.QueryRowContext(ctx, q).Scan(&sqliteVersion); err != nil {
		return nil, errw(err)
	}
	serverVersion, err := fetchServerVersion(ctx, src)
	if cause := context.Cause(ctx); cause != nil {
		return nil, errz.Err(cause)
	}
	if err != nil {
		lg.FromContext(ctx).Debug("Cannot read rqlite server version", lga.Src, src.Handle, lga.Err, err)
	}
	setSourceVersions(ctx, md, serverVersion, sqliteVersion)
	md.Name = md.Schema
	md.FQName = md.Schema

	if noSchema {
		return md, nil
	}

	md.Tables, err = getAllTableMetadata(ctx, db, md.Schema, counts)
	if err != nil {
		return nil, err
	}
	metadata.LinkForeignKeys(lg.FromContext(ctx), md)
	md.RecomputeTableCounts()

	return md, nil
}

func setSourceVersions(ctx context.Context, md *metadata.Source, serverVersion, sqliteVersion string) {
	md.DBProduct = "rqlite"
	md.DBVersion = serverVersion
	md.DBSemver = ""
	if serverVersion != "" {
		md.DBProduct += " " + serverVersion
		md.DBSemver, _ = parseSemver(serverVersion)
	}

	sqliteSemver, err := parseSemver(sqliteVersion)
	if err != nil {
		lg.FromContext(ctx).Warn("Cannot derive the SQLite dialect semver", lga.Err, err, lga.Version, sqliteVersion)
	}
	md.DBDialect = &metadata.Dialect{Name: "SQLite", Version: sqliteVersion, Semver: sqliteSemver}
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

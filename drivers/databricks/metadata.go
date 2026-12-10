package databricks

import (
	"context"
	"database/sql"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// getSourceMetadata returns metadata for src.
func getSourceMetadata(_ context.Context, _ *source.Source, _ *sql.DB, _ bool) (*metadata.Source, error) {
	return nil, errUnsupported("source metadata")
}

// getTableMetadata returns metadata for the table tblName.
func getTableMetadata(_ context.Context, _ *sql.DB, _ string) (*metadata.Table, error) {
	return nil, errUnsupported("table metadata")
}

// getDBSemver returns the Databricks SQL version as a semver, such as
// "v2026.48.0" for dbsql_version "2026.48".
func getDBSemver(ctx context.Context, db sqlz.DB) (string, error) {
	ver, err := queryString(ctx, db, `SELECT current_version().dbsql_version`)
	if err != nil {
		return "", err
	}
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

package oracle

import (
	"database/sql"
	"fmt"
	"strconv"

	"github.com/neilotoole/sq/libsq/core/sqlz"
)

// inspectColumnType reads the type fields from USER_TAB_COLS. DATA_LENGTH is a
// storage size for types like NUMBER and DATE, so only use it for types whose
// declaration takes a byte length.
func inspectColumnType(dataType string, dataPrecision, dataScale, charLength,
	dataLength sql.NullInt64, charUsed sql.NullString,
) sqlz.TypeInfo {
	base := stripTypeParams(dataType)
	var params sqlz.TypeParams
	switch base {
	case "NUMBER":
		params.Precision = oracleTypeParam(dataPrecision)
		params.Scale = oracleTypeParam(dataScale)
		// INTEGER and NUMBER(*,s) have a scale and no precision.
		// Unconstrained NUMBER has neither.
		params.PrecisionMax = params.Precision == nil && params.Scale != nil
	case "FLOAT":
		params.BinaryPrecision = oracleTypeParam(dataPrecision)
	case "CHAR", "VARCHAR", "VARCHAR2":
		params.Length = oracleTypeParam(charLength)
		if params.Length != nil && charUsed.String == "C" {
			params.LengthUnit = "char"
		}
	case "NCHAR", "NVARCHAR2":
		// National character types always count characters and take no unit.
		params.Length = oracleTypeParam(charLength)
	case "RAW", "UROWID":
		if dataLength.Int64 > 0 {
			params.Length = oracleTypeParam(dataLength)
		}
	case "TIMESTAMP", "TIMESTAMP WITH TIME ZONE", "TIMESTAMP WITH LOCAL TIME ZONE":
		params.DatetimePrecision = oracleTypeParam(dataScale)
		switch base {
		case "TIMESTAMP WITH TIME ZONE":
			params.TimeZone.Clause = sqlz.WithTimeZone
		case "TIMESTAMP WITH LOCAL TIME ZONE":
			params.TimeZone.Clause = sqlz.WithLocalTimeZone
		}
		base = "TIMESTAMP"
	default:
		// Interval fields and user-defined types are outside the vocabulary.
		// VECTOR is also outside it and may be filled by applyVectorColumnTypes.
		return sqlz.TypeInfo{BaseType: base, ColumnType: dataType}
	}

	if params.IsZero() {
		return sqlz.TypeInfo{BaseType: base, ColumnType: dataType}
	}
	return sqlz.TypeInfo{BaseType: base, ColumnType: formatColumnType(base, &params), TypeParams: &params}
}

func oracleTypeParam(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	return &n.Int64
}

// formatColumnType rebuilds a native declaration from the supported fields.
// Like DBMS_METADATA.GET_DDL, it spells out a stored scale of zero and omits
// BYTE. The TIMESTAMP precision uses the catalog's compact spelling.
func formatColumnType(base string, p *sqlz.TypeParams) string {
	if p == nil {
		return base
	}
	switch {
	case p.PrecisionMax && p.Scale != nil:
		return fmt.Sprintf("%s(*,%d)", base, *p.Scale)
	case p.Precision != nil:
		if p.Scale != nil {
			return fmt.Sprintf("%s(%d,%d)", base, *p.Precision, *p.Scale)
		}
		return fmt.Sprintf("%s(%d)", base, *p.Precision)
	case p.BinaryPrecision != nil:
		return fmt.Sprintf("%s(%d)", base, *p.BinaryPrecision)
	case p.Length != nil:
		if p.LengthUnit == "char" {
			return fmt.Sprintf("%s(%d CHAR)", base, *p.Length)
		}
		return fmt.Sprintf("%s(%d)", base, *p.Length)
	}
	if p.DatetimePrecision != nil {
		base += "(" + strconv.FormatInt(*p.DatetimePrecision, 10) + ")"
	}
	switch p.TimeZone.Clause {
	case sqlz.WithTimeZone:
		return base + " WITH TIME ZONE"
	case sqlz.WithLocalTimeZone:
		return base + " WITH LOCAL TIME ZONE"
	default:
		return base
	}
}

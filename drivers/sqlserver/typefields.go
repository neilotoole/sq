package sqlserver

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// setTypeFields sets col's type fields from c, the column's catalog row:
// base_type, type_schema, column_type, type_params and underlying_type.
//
// For a built-in type, base_type is INFORMATION_SCHEMA's DATA_TYPE, and
// type_params holds only the parameters a declaration can carry: the length
// of a character or binary type (MAX as length_max), the precision and scale
// of decimal and numeric, and the fractional-second precision of datetime2,
// time and datetimeoffset. The catalog also reports values for types that
// take no parameter, such as int's precision of 10, float's 53 or
// hierarchyid's length of 892; those are fixed by the type and aren't
// reported.
//
// For an alias type (CREATE TYPE ssn FROM varchar(11)), DATA_TYPE is the
// underlying system type and DOMAIN_SCHEMA and DOMAIN_NAME name the alias.
// base_type is then the alias, type_schema its schema, column_type the
// schema-qualified name, and underlying_type the system type. A system alias
// type such as sysname has no DOMAIN_NAME and is reported as its system type,
// nvarchar(128).
//
// See #1365.
func setTypeFields(col *metadata.Column, c columnMeta) {
	baseType := c.DataType
	params := builtinTypeParams(c)
	if !c.DomainName.Valid || c.DomainName.String == "" {
		col.BaseType = baseType
		col.TypeParams = params
		col.ColumnType = formatColumnType(baseType, "", params)
		return
	}

	col.BaseType = c.DomainName.String
	col.TypeSchema = c.DomainSchema.String
	col.ColumnType = formatColumnType(col.BaseType, col.TypeSchema, nil)
	col.UnderlyingType = &sqlz.TypeInfo{
		BaseType:   baseType,
		ColumnType: formatColumnType(baseType, "", params),
		TypeParams: params,
	}
}

// builtinTypeParams returns the type parameters of c's system type,
// DATA_TYPE, or nil if it takes none. See setTypeFields.
func builtinTypeParams(c columnMeta) *sqlz.TypeParams {
	switch strings.ToLower(c.DataType) {
	case "varchar", "nvarchar", "varbinary":
		if !c.CharMaxLength.Valid {
			return nil
		}
		if c.CharMaxLength.Int64 == -1 {
			return &sqlz.TypeParams{LengthMax: true}
		}
		return &sqlz.TypeParams{Length: new(c.CharMaxLength.Int64)}
	case "char", "nchar", "binary":
		if !c.CharMaxLength.Valid {
			return nil
		}
		return &sqlz.TypeParams{Length: new(c.CharMaxLength.Int64)}
	case "decimal", "numeric":
		if !c.NumericPrecision.Valid || !c.NumericScale.Valid {
			return nil
		}
		return &sqlz.TypeParams{Precision: new(c.NumericPrecision.Int64), Scale: new(c.NumericScale.Int64)}
	case "datetime2", "time", "datetimeoffset":
		if !c.DateTimePrecision.Valid {
			return nil
		}
		return &sqlz.TypeParams{DatetimePrecision: new(c.DateTimePrecision.Int64)}
	default:
		return nil
	}
}

// formatColumnType returns a column_type: baseType, qualified by
// typeSchema if that's set, followed by the parameters in p in parentheses.
// A length is written as a number, or as max for p.LengthMax; precision and
// scale as two numbers, as in decimal(5,2); and a fractional-second
// precision as one, as in datetime2(7). The schema and name of a
// user-defined type are bracket-quoted where SQL Server requires it.
//
// It is also the driver's rule for rebuilding column_type from base_type,
// type_schema and type_params (see #1365), so it reads nothing else.
func formatColumnType(baseType, typeSchema string, p *sqlz.TypeParams) string {
	var sb strings.Builder
	if typeSchema != "" {
		sb.WriteString(quoteIdentIfNeeded(typeSchema))
		sb.WriteByte('.')
		sb.WriteString(quoteIdentIfNeeded(baseType))
	} else {
		sb.WriteString(baseType)
	}

	if p.IsZero() {
		return sb.String()
	}

	var args []string
	switch {
	case p.LengthMax:
		args = append(args, "max")
	case p.Length != nil:
		args = append(args, strconv.FormatInt(*p.Length, 10))
	}
	if p.Precision != nil {
		args = append(args, strconv.FormatInt(*p.Precision, 10))
		if p.Scale != nil {
			args = append(args, strconv.FormatInt(*p.Scale, 10))
		}
	}
	if p.DatetimePrecision != nil {
		args = append(args, strconv.FormatInt(*p.DatetimePrecision, 10))
	}
	if len(args) > 0 {
		sb.WriteByte('(')
		sb.WriteString(strings.Join(args, ","))
		sb.WriteByte(')')
	}
	return sb.String()
}

// quoteIdentIfNeeded returns s bracket-quoted if SQL Server requires it as
// an identifier: if s isn't a regular identifier (a letter or underscore,
// then letters, digits, _, @, $ or #) or is a reserved keyword. Otherwise it
// returns s as is.
func quoteIdentIfNeeded(s string) string {
	if isRegularIdent(s) && !reservedKeywords[strings.ToUpper(s)] {
		return s
	}
	return bracketQuote(s)
}

// isRegularIdent reports whether s is a SQL Server regular identifier. It
// is stricter than SQL Server, which also allows a leading @ or #: those
// mark variables and temporary objects, so such a name is quoted.
func isRegularIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case unicode.IsLetter(r), r == '_':
		case i > 0 && (unicode.IsDigit(r) || r == '@' || r == '$' || r == '#'):
		default:
			return false
		}
	}
	return true
}

// reservedKeywords holds the Transact-SQL reserved keywords, from
// https://learn.microsoft.com/en-us/sql/t-sql/language-elements/reserved-keywords-transact-sql,
// which must be quoted to be used as an identifier. SQL Server 2022 accepts
// a few of them unquoted as a column name (DISK, DUMP, LOAD, PRECISION,
// SECURITYAUDIT, WITHIN); they stay here, since quoting is always valid.
var reservedKeywords = func() map[string]bool {
	const words = `ADD ALL ALTER AND ANY AS ASC AUTHORIZATION BACKUP BEGIN BETWEEN BREAK BROWSE BULK BY
CASCADE CASE CHECK CHECKPOINT CLOSE CLUSTERED COALESCE COLLATE COLUMN COMMIT COMPUTE CONSTRAINT
CONTAINS CONTAINSTABLE CONTINUE CONVERT CREATE CROSS CURRENT CURRENT_DATE CURRENT_TIME
CURRENT_TIMESTAMP CURRENT_USER CURSOR DATABASE DBCC DEALLOCATE DECLARE DEFAULT DELETE DENY DESC
DISK DISTINCT DISTRIBUTED DOUBLE DROP DUMP ELSE END ERRLVL ESCAPE EXCEPT EXEC EXECUTE EXISTS EXIT
EXTERNAL FETCH FILE FILLFACTOR FOR FOREIGN FREETEXT FREETEXTTABLE FROM FULL FUNCTION GOTO GRANT
GROUP HAVING HOLDLOCK IDENTITY IDENTITY_INSERT IDENTITYCOL IF IN INDEX INNER INSERT INTERSECT INTO
IS JOIN KEY KILL LEFT LIKE LINENO LOAD MERGE NATIONAL NOCHECK NONCLUSTERED NOT NULL NULLIF OF OFF
OFFSETS ON OPEN OPENDATASOURCE OPENQUERY OPENROWSET OPENXML OPTION OR ORDER OUTER OVER PERCENT
PIVOT PLAN PRECISION PRIMARY PRINT PROC PROCEDURE PUBLIC RAISERROR READ READTEXT RECONFIGURE
REFERENCES REPLICATION RESTORE RESTRICT RETURN REVERT REVOKE RIGHT ROLLBACK ROWCOUNT ROWGUIDCOL
RULE SAVE SCHEMA SECURITYAUDIT SELECT SEMANTICKEYPHRASETABLE SEMANTICSIMILARITYDETAILSTABLE
SEMANTICSIMILARITYTABLE SESSION_USER SET SETUSER SHUTDOWN SOME STATISTICS SYSTEM_USER TABLE
TABLESAMPLE TEXTSIZE THEN TO TOP TRAN TRANSACTION TRIGGER TRUNCATE TRY_CONVERT TSEQUAL UNION
UNIQUE UNPIVOT UPDATE UPDATETEXT USE USER VALUES VARYING VIEW WAITFOR WHEN WHERE WHILE WITH WITHIN
WRITETEXT`
	m := map[string]bool{}
	for w := range strings.FieldsSeq(words) {
		m[w] = true
	}
	return m
}()

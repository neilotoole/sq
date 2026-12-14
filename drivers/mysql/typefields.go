package mysql

import (
	"context"
	"database/sql"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// colTypeMeta holds the information_schema.COLUMNS fields that describe a
// column's type and default.
type colTypeMeta struct {
	// dataType is DATA_TYPE, the type's bare name, such as int or varchar.
	dataType string

	// columnType is COLUMN_TYPE, the type as SHOW CREATE TABLE writes it,
	// such as int(5) unsigned zerofill or varchar(16).
	columnType string

	// extra is EXTRA, such as auto_increment or DEFAULT_GENERATED.
	extra string

	// colDefault is COLUMN_DEFAULT.
	colDefault sql.NullString

	charMaxLength     sql.NullInt64 // CHARACTER_MAXIMUM_LENGTH
	numericPrecision  sql.NullInt64 // NUMERIC_PRECISION
	numericScale      sql.NullInt64 // NUMERIC_SCALE
	datetimePrecision sql.NullInt64 // DATETIME_PRECISION
}

// setTypeFields sets col's base_type, column_type, type_params, kind and
// default_value from m, the column's catalog row, on server srv. If
// tinyInt1Bool is true, a signed TINYINT(1) column is kind bool (see
// OptTinyint1As).
//
// base_type is DATA_TYPE, and column_type is COLUMN_TYPE, the spelling
// SHOW CREATE TABLE uses. type_params holds the parameters in column_type's
// parentheses, and its unsigned and zerofill modifiers (see typeParams). A
// type outside the type_params vocabulary, such as enum('a','b'), has no
// type_params, and column_type is the catalog's text.
//
// See #1365.
func setTypeFields(ctx context.Context, col *metadata.Column, m *colTypeMeta, srv serverVersion, tinyInt1Bool bool) {
	col.BaseType = m.dataType
	col.ColumnType = m.columnType
	col.TypeParams = typeParams(m)
	col.Kind = kindFromTypeFields(ctx, col.Name, col.BaseType, col.TypeParams, tinyInt1Bool)
	col.DefaultValue = columnDefault(m, srv)
}

// paramSlot says what the numbers in a type's parentheses are: see
// typeParamSlots.
type paramSlot int

const (
	slotNone         paramSlot = iota // No parameters in the vocabulary.
	slotDisplayWidth                  // int(11), year(4)
	slotLength                        // varchar(16), binary(16)
	slotBitLength                     // bit(64): length, stored in NUMERIC_PRECISION
	slotPrecScale                     // decimal(5,2), float(7,4)
	slotDatetimePrec                  // datetime(6), time(3)
)

// typeParamSlots maps a DATA_TYPE to what the numbers in its parentheses
// are. A type not listed is outside the type_params vocabulary: enum and set,
// whose parentheses hold values (#1833), MariaDB's vector, and so on.
var typeParamSlots = map[string]paramSlot{
	"tinyint":   slotDisplayWidth,
	"smallint":  slotDisplayWidth,
	"mediumint": slotDisplayWidth,
	"int":       slotDisplayWidth,
	"bigint":    slotDisplayWidth,
	"year":      slotDisplayWidth,
	"char":      slotLength,
	"varchar":   slotLength,
	"binary":    slotLength,
	"varbinary": slotLength,
	"bit":       slotBitLength,
	"decimal":   slotPrecScale,
	"float":     slotPrecScale,
	"double":    slotPrecScale,
	"datetime":  slotDatetimePrec,
	"timestamp": slotDatetimePrec,
	"time":      slotDatetimePrec,
}

// columnTypeRx matches a COLUMN_TYPE whose parentheses, if any, hold one or
// two integers, followed by any of the unsigned and zerofill modifiers:
// int(5) unsigned zerofill, decimal(5,2), float unsigned, varchar(16).
var columnTypeRx = regexp.MustCompile(`^([a-z]+)(?:\((\d+)(?:,(\d+))?\))?((?: unsigned| zerofill)*)$`)

// typeParams returns the type parameters of m's column, or nil if it has
// none or its type is outside the vocabulary.
//
// A parameter is reported only where column_type shows it, which is what
// the catalog stores (#1365, D10): MySQL 8.0.19 and later report an integer's
// display width only for TINYINT(1) and ZEROFILL columns, while MySQL 5.x and
// MariaDB report it for every integer column. The values come from the
// catalog's numeric columns where it has one for the parameter
// (CHARACTER_MAXIMUM_LENGTH, NUMERIC_PRECISION and NUMERIC_SCALE,
// DATETIME_PRECISION), and from column_type for a display width, which the
// catalog stores nowhere else. A BIT column's length is its
// NUMERIC_PRECISION; a bare BIT is stored as bit(1).
func typeParams(m *colTypeMeta) *sqlz.TypeParams {
	slot, ok := typeParamSlots[m.dataType]
	if !ok {
		return nil
	}

	sm := columnTypeRx.FindStringSubmatch(m.columnType)
	if sm == nil || sm[1] != m.dataType {
		// Not a form sq can break down, such as MariaDB's
		// "datetime /* mariadb-5.3 */" for an old-format temporal column.
		return nil
	}
	args := sm[2:4]
	nArgs := 0
	for _, a := range args {
		if a != "" {
			nArgs++
		}
	}

	p := &sqlz.TypeParams{
		Unsigned: strings.Contains(sm[4], " unsigned"),
		Zerofill: strings.Contains(sm[4], " zerofill"),
	}

	switch {
	case nArgs == 0:
	case slot == slotDisplayWidth && nArgs == 1:
		p.DisplayWidth = parseArg(args[0])
	case slot == slotLength && nArgs == 1:
		p.Length = catalogOrArg(m.charMaxLength, args[0])
	case slot == slotBitLength && nArgs == 1:
		p.Length = catalogOrArg(m.numericPrecision, args[0])
	case slot == slotPrecScale && nArgs == 2:
		p.Precision = catalogOrArg(m.numericPrecision, args[0])
		p.Scale = catalogOrArg(m.numericScale, args[1])
	case slot == slotDatetimePrec && nArgs == 1:
		p.DatetimePrecision = catalogOrArg(m.datetimePrecision, args[0])
	default:
		return nil
	}

	if p.IsZero() {
		return nil
	}
	return p
}

// catalogOrArg returns the catalog's value v for a parameter if it has one,
// and otherwise arg, the parameter as column_type writes it.
func catalogOrArg(v sql.NullInt64, arg string) *int64 {
	if v.Valid {
		return new(v.Int64)
	}
	return parseArg(arg)
}

// parseArg returns the integer arg, from column_type's parentheses. The
// regexp that found arg allows only digits.
func parseArg(arg string) *int64 {
	n, err := strconv.ParseInt(arg, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

// isTinyInt1 reports whether a column of type baseType with params p is a
// signed TINYINT(1), which MySQL stores BOOLEAN as. TINYINT(1) UNSIGNED and
// TINYINT(1) ZEROFILL (which implies UNSIGNED) aren't. This is
// go-sql-driver/mysql's rule for its tinyInt1IsBool DSN parameter (a tiny
// field of length 1, neither unsigned nor zerofill), so that inspect and
// query results agree (#1365, D17).
func isTinyInt1(baseType string, p *sqlz.TypeParams) bool {
	return baseType == "tinyint" && p != nil && p.DisplayWidth != nil && *p.DisplayWidth == 1 &&
		!p.Unsigned && !p.Zerofill
}

// kindFromTypeFields returns the kind of column colName from its type
// fields, baseType and params. If tinyInt1Bool is true, a signed TINYINT(1)
// is kind bool (see isTinyInt1 and OptTinyint1As); any other type's kind
// comes from its name, as a query result's does (see kindFromDBTypeName).
func kindFromTypeFields(ctx context.Context, colName, baseType string, params *sqlz.TypeParams,
	tinyInt1Bool bool,
) kind.Kind {
	if tinyInt1Bool && isTinyInt1(baseType, params) {
		return kind.Bool
	}
	return kindFromDBTypeName(ctx, colName, baseType)
}

// currentTimestampRx matches CURRENT_TIMESTAMP, with or without a
// fractional-seconds precision, as the catalog stores a CURRENT_TIMESTAMP,
// NOW() or LOCALTIMESTAMP default on a DATETIME or TIMESTAMP column.
var currentTimestampRx = regexp.MustCompile(`^CURRENT_TIMESTAMP(\(\d+\))?$`)

// columnDefault returns the default_value sq reports for m's column on server
// srv: the column's default as a SQL expression that DEFAULT can be followed
// by in a column definition (#1365, D18), or empty if the catalog records no
// default.
//
// Since 10.2.7, MariaDB's COLUMN_DEFAULT is already such an expression, with
// a string literal quoted and an expression bare (MariaDB accepts a bare
// expression in DEFAULT), and it's reported as is. MariaDB reports a
// nullable column with no declared default as having the default NULL. sq
// reports that as no default, as it does on MySQL, where COLUMN_DEFAULT is
// itself NULL. A string default of 'NULL' isn't mistaken for it: MariaDB
// reports a string default quoted.
//
// MySQL, and MariaDB before 10.2.7, store the default's raw value, which sq
// writes as SHOW CREATE TABLE does, except that a number stays bare (see
// mysqlDefault).
//
// If srv is unknown (the zero value), the server is taken to be MySQL, as
// elsewhere in the driver; on MariaDB, a string default is then quoted again.
func columnDefault(m *colTypeMeta, srv serverVersion) string {
	if !m.colDefault.Valid {
		return ""
	}
	def := m.colDefault.String
	if srv.mariaDB && semver.Compare(srv.semver, "v10.2.7") >= 0 {
		if def == "NULL" {
			return ""
		}
		return def
	}
	return mysqlDefault(m, srv)
}

// mysqlDefault returns the default_value of m's column on MySQL, or on
// MariaDB before 10.2.7, whose COLUMN_DEFAULT is not NULL. See columnDefault.
//
//   - An expression default (EXTRA has DEFAULT_GENERATED, from MySQL
//     8.0.13) is stored with a backslash before each backslash and single
//     quote, and without the parentheses MySQL requires around it: DEFAULT
//     (uuid()) is stored as uuid(). The escaping is undone, once, and the
//     parentheses put back, except around CURRENT_TIMESTAMP, with or without
//     a precision, which SHOW CREATE TABLE writes bare.
//   - CURRENT_TIMESTAMP on a DATETIME or TIMESTAMP column, before MySQL
//     8.0.13 marked it DEFAULT_GENERATED, stays bare. Such a column can't
//     have the string CURRENT_TIMESTAMP as a default.
//   - A number or a BIT value (b'101') stays as stored.
//   - A BINARY or VARBINARY value on MySQL 8 and later is stored as a hex
//     literal, but only up to its first NUL byte: BINARY(4) DEFAULT
//     0x610062 is stored as 0x61, and a value that starts with NUL as 0x,
//     which isn't SQL. The loaders replace such a default with its exact
//     bytes (see needsExactBinaryDefault and setExactBinaryDefaults). Until then, or for a view's
//     column, the stored hex stays, and a bare 0x is reported as the
//     empty string literal.
//   - Any other default, a string, date or time, is quoted and escaped as a
//     string literal (see quoteLiteral). That includes a BINARY or
//     VARBINARY value on MySQL 5.x, which stores its raw bytes.
func mysqlDefault(m *colTypeMeta, srv serverVersion) string {
	def := m.colDefault.String
	if strings.Contains(strings.ToUpper(m.extra), "DEFAULT_GENERATED") {
		expr := unescapeCatalogExpr(def)
		if currentTimestampRx.MatchString(expr) {
			return expr
		}
		return "(" + expr + ")"
	}

	switch m.dataType {
	case "datetime", "timestamp":
		if currentTimestampRx.MatchString(def) {
			return def
		}
	case "tinyint", "smallint", "mediumint", "int", "bigint",
		"decimal", "float", "double", "year", "bit":
		return def
	case "binary", "varbinary":
		if storesBinaryDefaultAsHex(srv) && strings.HasPrefix(def, "0x") {
			if def == "0x" {
				return "''"
			}
			return def
		}
	}
	return quoteLiteral(def)
}

// unescapeCatalogExpr undoes the escaping MySQL applies to an expression
// default in information_schema.COLUMNS.COLUMN_DEFAULT: a backslash before
// each backslash and each single quote, and nothing else. It reads s left to
// right, turning \\ into \ and \' into ', and leaves any other backslash as
// is.
func unescapeCatalogExpr(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '\\' || s[i+1] == '\'') {
			i++
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

// quoteLiteral returns s as a MySQL string literal, quoted and escaped as
// SHOW CREATE TABLE writes a default: a single quote doubled, and a
// backslash before a backslash, and before a newline, carriage return or NUL
// byte, written \n, \r and \0. Other characters, tab and Ctrl-Z among them,
// are written as they are.
//
// The backslash escapes assume the default sql_mode. Under
// NO_BACKSLASH_ESCAPES, a backslash in a string literal is an ordinary
// character; SHOW CREATE TABLE has the same limitation.
func quoteLiteral(s string) string {
	var sb strings.Builder
	sb.Grow(len(s) + 2)
	sb.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\'':
			sb.WriteString("''")
		case '\\':
			sb.WriteString(`\\`)
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case 0:
			sb.WriteString(`\0`)
		default:
			sb.WriteByte(c)
		}
	}
	sb.WriteByte('\'')
	return sb.String()
}

// storesBinaryDefaultAsHex reports whether server srv stores a BINARY or
// VARBINARY column's literal default in information_schema as a hex literal
// truncated at its first NUL byte, as MySQL 8.4 and 9 do. MySQL 5.7 stores
// the raw bytes, NULs included. The version of the change in the 8.0 series
// isn't known, so every 8.x server is taken to store hex; if an early 8.0
// server stores raw bytes, needsExactBinaryDefault still recovers them.
// MariaDB, from 10.2.7, stores a quoted or hex literal of the whole value.
func storesBinaryDefaultAsHex(srv serverVersion) bool {
	return !srv.mariaDB && semver.Compare(srv.semver, "v8.0.0") >= 0
}

// needsExactBinaryDefault reports whether m's column, in a base table on
// server srv, has a literal BINARY or VARBINARY default that the catalog may
// have truncated (see storesBinaryDefaultAsHex), so that the loaders must
// read its exact bytes with setExactBinaryDefaults.
func needsExactBinaryDefault(m *colTypeMeta, srv serverVersion) bool {
	return (m.dataType == "binary" || m.dataType == "varbinary") &&
		m.colDefault.Valid &&
		!strings.Contains(strings.ToUpper(m.extra), "DEFAULT_GENERATED") &&
		storesBinaryDefaultAsHex(srv)
}

// setExactBinaryDefaults sets the default_value of each column in cols, the
// columns of base table tblName in the current database for which
// needsExactBinaryDefault is true, to its default's exact bytes: as a hex
// literal (0x61006200), or as the empty string literal if the default is
// empty. A BINARY column's
// default includes its NUL padding, as an insert of it does.
//
// The bytes come from the table's SHOW CREATE TABLE, read once for the
// table, which writes such a default exactly: as a hex literal, or as a
// quoted string literal (see binaryDefaultBytes). DEFAULT(col) over an outer
// join, which gives a row whether or not the table has any, would also read
// them, but only for a nullable column: it's NULL for a NOT NULL one.
//
// If SHOW CREATE TABLE fails, as it does if the table has been dropped since
// its columns were read, or a column's default can't be read from its output,
// the column keeps the default_value it has. The output is in the
// connection's character set: a location that sets a charset other than
// utf8mb4 can change the bytes of a quoted literal.
func setExactBinaryDefaults(ctx context.Context, db sqlz.DB, tblName string, cols []*metadata.Column) {
	if len(cols) == 0 {
		return
	}

	log := lg.FromContext(ctx)
	var name, showCreate string
	err := db.QueryRowContext(ctx, "SHOW CREATE TABLE "+stringz.BacktickQuote(tblName)).Scan(&name, &showCreate)
	if err != nil {
		if hasErrCode(err, errNumTableNotExist) {
			log.Debug("Table dropped before its binary defaults were read", lga.Table, tblName)
			return
		}
		// The exact bytes only correct the catalog's value, so a failure to
		// read them doesn't fail the inspect.
		log.Warn("Cannot read binary column defaults from SHOW CREATE TABLE",
			lga.Table, tblName, lga.Err, errw(err))
		return
	}

	for _, col := range cols {
		b, ok := binaryDefaultBytes(showCreate, col.Name)
		if !ok {
			log.Warn("Cannot read binary column default from SHOW CREATE TABLE",
				lga.Table, tblName, lga.Col, col.Name)
			continue
		}
		if len(b) == 0 {
			col.DefaultValue = "''"
			continue
		}
		col.DefaultValue = "0x" + strings.ToUpper(hex.EncodeToString(b))
	}
}

// binaryDefaultBytes returns the bytes of column col's literal default in
// showCreate, a table's SHOW CREATE TABLE output, and false if col isn't
// found or has no literal default. SHOW CREATE TABLE writes a BINARY or
// VARBINARY default as a hex literal (0xFF0027, or x'ff0027') if its bytes aren't valid
// in the connection's character set, and otherwise as a quoted string literal
// ('a\0b'), whose escapes parseStringLiteral undoes.
func binaryDefaultBytes(showCreate, col string) ([]byte, bool) {
	def, ok := showCreateColumnDef(showCreate, col)
	if !ok {
		return nil, false
	}
	// A binary column definition holds no quoted text before its DEFAULT
	// clause: the type, then NULL or NOT NULL.
	_, lit, ok := strings.Cut(def, " DEFAULT ")
	if !ok {
		return nil, false
	}
	lit = strings.TrimPrefix(lit, "_binary")
	if len(lit) > 2 && (lit[0] == 'x' || lit[0] == 'X') && lit[1] == '\'' {
		// A hex string literal, x'610062'.
		end := strings.IndexByte(lit[2:], '\'')
		if end < 0 {
			return nil, false
		}
		b, err := hex.DecodeString(lit[2 : 2+end])
		if err != nil {
			return nil, false
		}
		return b, true
	}
	if rest, isHex := strings.CutPrefix(lit, "0x"); isHex {
		end := strings.IndexFunc(rest, func(r rune) bool {
			return !strings.ContainsRune("0123456789abcdefABCDEF", r)
		})
		if end < 0 {
			end = len(rest)
		}
		b, err := hex.DecodeString(rest[:end])
		if err != nil {
			return nil, false
		}
		return b, true
	}
	return parseStringLiteral(lit)
}

// showCreateColumnDef returns column col's definition in showCreate, a
// table's SHOW CREATE TABLE output, after the column name, and false if col
// isn't found. SHOW CREATE TABLE quotes a name with backticks, or with double
// quotes under the ANSI_QUOTES sql_mode, and with sql_quote_show_create off
// leaves a name that needs no quoting bare.
func showCreateColumnDef(showCreate, col string) (string, bool) {
	for _, name := range []string{
		stringz.BacktickQuote(col),
		`"` + strings.ReplaceAll(col, `"`, `""`) + `"`,
		col,
	} {
		for line := range strings.SplitSeq(showCreate, "\n") {
			rest, ok := strings.CutPrefix(strings.TrimSpace(line), name+" ")
			if ok {
				return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), ",")), true
			}
		}
	}
	return "", false
}

// parseStringLiteral returns the bytes of the single-quoted MySQL string
// literal at the start of s, and false if s doesn't start with one. A doubled
// quote is a quote, and a backslash escape is read as MySQL reads it under the
// default sql_mode: \0, \b, \n, \r, \t and \Z are NUL, backspace,
// newline, carriage return, tab and Ctrl-Z; \% and \_ keep their backslash;
// any other escaped character is itself.
func parseStringLiteral(s string) ([]byte, bool) {
	if !strings.HasPrefix(s, "'") {
		return nil, false
	}
	var b []byte
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			i++
			switch e := s[i]; e {
			case '0':
				b = append(b, 0)
			case 'b':
				b = append(b, '\b')
			case 'n':
				b = append(b, '\n')
			case 'r':
				b = append(b, '\r')
			case 't':
				b = append(b, '\t')
			case 'Z':
				b = append(b, 0x1a)
			case '%', '_':
				b = append(b, '\\', e)
			default:
				b = append(b, e)
			}
		case c == '\'':
			if i+1 < len(s) && s[i+1] == '\'' {
				b = append(b, '\'')
				i++
				continue
			}
			return b, true
		default:
			b = append(b, c)
		}
	}
	return nil, false
}

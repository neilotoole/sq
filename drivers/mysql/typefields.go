package mysql

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/mod/semver"
	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/neilotoole/sq/libsq/core/errz"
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

	// charset is CHARACTER_SET_NAME, such as utf8mb4, or empty for a type
	// that has none.
	charset string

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
// If srv is unknown (the zero value), the two forms can't be told apart, and
// the catalog's value is reported as is, without quoting a string or
// rewriting a hex literal.
func columnDefault(m *colTypeMeta, srv serverVersion) string {
	if !m.colDefault.Valid {
		return ""
	}
	def := m.colDefault.String
	if srv.semver == "" {
		return def
	}
	if srv.mariaDB && semver.Compare(srv.semver, "v10.2.7") >= 0 {
		if def == "NULL" {
			return ""
		}
		return def
	}
	return mysqlDefault(m, srv)
}

// isDefaultGenerated reports whether extra, a column's EXTRA, marks its
// default as an expression, as MySQL 8.0.13 and later do.
func isDefaultGenerated(extra string) bool {
	return strings.Contains(strings.ToUpper(extra), "DEFAULT_GENERATED")
}

// mysqlDefault returns the default_value of m's column on MySQL, or on
// MariaDB before 10.2.7, whose COLUMN_DEFAULT is not NULL. See columnDefault.
//
//   - An expression default (EXTRA has DEFAULT_GENERATED, from MySQL
//     8.0.13) is stored escaped and re-encoded (see catalogExpr), and
//     without the parentheses MySQL requires around it: DEFAULT (uuid()) is
//     stored as uuid(). The parentheses are put back, except around
//     CURRENT_TIMESTAMP, with or without a precision, which SHOW CREATE TABLE
//     writes bare.
//   - CURRENT_TIMESTAMP on a DATETIME or TIMESTAMP column, before MySQL
//     8.0.13 marked it DEFAULT_GENERATED, stays bare. Such a column can't
//     have the string CURRENT_TIMESTAMP as a default.
//   - A number or a BIT value (b'101') stays as stored.
//   - A BINARY or VARBINARY value on MySQL 8 and later is stored as a hex
//     literal, but only up to its first NUL byte: BINARY(4) DEFAULT
//     0x610062 is stored as 0x61, and a value that starts with NUL as 0x,
//     which isn't SQL. The loaders replace such a default with its exact
//     bytes (see needsShowCreateDefault and setExactDefaults). Until then, or
//     for a view's column, the stored hex stays, and a bare 0x is reported
//     as the empty string literal.
//   - Any other default, a string, date or time, is quoted and escaped as a
//     string literal (see quoteLiteral). That includes a BINARY or
//     VARBINARY value on MySQL 5.x, which stores its raw bytes. On MySQL 8
//     and later, the loaders replace a string default that has a question
//     mark, which may stand for a character the catalog can't hold (see
//     needsShowCreateDefault).
func mysqlDefault(m *colTypeMeta, srv serverVersion) string {
	def := m.colDefault.String
	if isDefaultGenerated(m.extra) {
		expr := catalogExpr(def)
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
		if isMySQL8(srv) && strings.HasPrefix(def, "0x") {
			if def == "0x" {
				return "''"
			}
			return def
		}
	}
	return quoteLiteral(def)
}

// catalogExpr returns the text of an expression default from s, its
// COLUMN_DEFAULT on MySQL 8.0.13 or later.
//
// MySQL stores an expression default as the bytes the client sent, with a
// character set introducer before each string literal, such as
// _utf8mb4'café'. The catalog escapes that text (see unescapeCatalogExpr),
// and presents each of its bytes as the Latin-1 character with that code:
// the two bytes of é, C3 A9, become Ã and ©, which are stored in four bytes.
// MySQL 8.4 and 9 do this, and SHOW CREATE TABLE has no better copy: it
// writes a character outside the Basic Multilingual Plane, such as 🍋, as
// question marks.
//
// catalogExpr undoes the escaping, then turns each character back into the
// byte it came from (see latin1Bytes and exprFromBytes). If the text has a
// character that can't have come from a byte, or the bytes aren't valid for
// the character sets the expression names, the catalog didn't re-encode the
// expression, and its unescaped text is returned.
func catalogExpr(s string) string {
	expr := unescapeCatalogExpr(s)
	raw, ok := latin1Bytes(expr)
	if !ok {
		return expr
	}
	if fixed, ok := exprFromBytes(raw); ok {
		return fixed
	}
	return expr
}

// latin1Bytes returns the bytes whose Latin-1 (ISO 8859-1) characters are
// s, and false if s isn't valid UTF-8 or has a character above U+00FF.
func latin1Bytes(s string) (string, bool) {
	if !utf8.ValidString(s) {
		return "", false
	}
	b := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 0xFF {
			return "", false
		}
		b = append(b, byte(r)) //nolint:gosec // r is at most 0xFF.
	}
	return string(b), true
}

// introducerRx matches a character set introducer, such as _latin1, at the
// end of the text before a string literal.
var introducerRx = regexp.MustCompile(`(?:^|[^0-9A-Za-z_$])_([0-9A-Za-z]+)\s*$`)

// exprFromBytes returns raw, an expression default's bytes (see
// catalogExpr), as UTF-8 text, and false if raw can't be the bytes of such
// an expression.
//
// Valid UTF-8 is returned as is: MySQL reads it, over a utf8mb4 connection,
// as the same bytes. Otherwise, each string literal that isn't valid UTF-8
// must follow an introducer for a character set other than UTF-8, such as
// _latin1'caf\xE9' from a latin1 connection, and is rewritten as a hex
// literal with the same introducer, _latin1 X'636166E9', which holds the same
// bytes. Any other invalid byte, such as in a _utf8mb4 literal, means raw
// didn't come from the catalog's re-encoding.
func exprFromBytes(raw string) (string, bool) {
	if utf8.ValidString(raw) {
		return raw, true
	}
	var sb strings.Builder
	sb.Grow(len(raw) * 2)
	for i := 0; i < len(raw); {
		switch raw[i] {
		case '`', '"':
			end := quotedEnd(raw, i)
			sb.WriteString(raw[i:end])
			i = end
		case '\'':
			end := quotedEnd(raw, i)
			lit := raw[i:end]
			i = end
			if utf8.ValidString(lit) {
				sb.WriteString(lit)
				continue
			}
			sm := introducerRx.FindStringSubmatch(sb.String())
			if sm == nil || strings.HasPrefix(strings.ToLower(sm[1]), "utf8") {
				return "", false
			}
			b, ok := parseStringLiteral(lit)
			if !ok {
				return "", false
			}
			sb.WriteString(" X'" + strings.ToUpper(hex.EncodeToString(b)) + "'")
		default:
			sb.WriteByte(raw[i])
			i++
		}
	}
	out := sb.String()
	if !utf8.ValidString(out) {
		return "", false
	}
	return out, true
}

// unescapeCatalogExpr undoes the escaping MySQL applies to an expression
// default in information_schema.COLUMNS.COLUMN_DEFAULT: a backslash before
// each backslash and each single quote, and a NUL, newline, carriage return
// or Ctrl-Z written \0, \n, \r or \Z. A string literal in the expression
// has its own escapes, whose backslashes the catalog doubles, so those can
// appear only in a quoted name, such as a column name with a newline. It
// reads s left to right, and leaves any other backslash as is.
func unescapeCatalogExpr(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			sb.WriteByte(s[i])
			continue
		}
		switch e := s[i+1]; e {
		case '\\', '\'':
			sb.WriteByte(e)
		case '0':
			sb.WriteByte(0)
		case 'n':
			sb.WriteByte('\n')
		case 'r':
			sb.WriteByte('\r')
		case 'Z':
			sb.WriteByte(0x1a)
		default:
			sb.WriteByte(s[i])
			continue
		}
		i++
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

// isMySQL8 reports whether srv is MySQL 8 or later, and not MariaDB.
//
// Such a server stores a BINARY or VARBINARY column's literal default in
// information_schema as a hex literal truncated at its first NUL byte, as
// MySQL 8.4 and 9 do. MySQL 5.7 stores the raw bytes, NULs included. The
// version of the change in the 8.0 series isn't known, so every 8.x server
// is taken to store hex; if an early 8.0 server stores raw bytes,
// setExactDefaults still recovers them. MariaDB, from 10.2.7, stores a
// quoted or hex literal of the whole value.
//
// Such a server also writes a string default's character that information_schema can't
// hold, one outside the Basic Multilingual Plane, as a question mark, while
// SHOW CREATE TABLE writes the whole default as a hex literal. MySQL 5.x and
// MariaDB write the question mark in both.
func isMySQL8(srv serverVersion) bool {
	return !srv.mariaDB && semver.Compare(srv.semver, "v8.0.0") >= 0
}

// needsShowCreateDefault reports whether m's column, in a base table on
// server srv, has a literal default that the catalog may have stored
// inexactly, so that the loaders must read it from SHOW CREATE TABLE with
// setExactDefaults. On MySQL 8 and later (see isMySQL8), that's a BINARY or
// VARBINARY default, and a string default with a question mark.
func needsShowCreateDefault(m *colTypeMeta, srv serverVersion) bool {
	if !isMySQL8(srv) || !m.colDefault.Valid || isDefaultGenerated(m.extra) {
		return false
	}
	switch m.dataType {
	case "binary", "varbinary":
		return true
	case "char", "varchar", "enum", "set":
		return strings.Contains(m.colDefault.String, "?")
	default:
		return false
	}
}

// exactDefault is a column whose default_value setExactDefaults reads from
// SHOW CREATE TABLE.
type exactDefault struct {
	col *metadata.Column

	// dataType is the column's DATA_TYPE.
	dataType string

	// columnType is the column's COLUMN_TYPE.
	columnType string

	// charset is the column's CHARACTER_SET_NAME.
	charset string

	// catalog is the column's COLUMN_DEFAULT.
	catalog string
}

// exactDefault returns col, whose catalog row is m, as an exactDefault.
func (m *colTypeMeta) exactDefault(col *metadata.Column) exactDefault {
	return exactDefault{
		col: col, dataType: m.dataType, columnType: m.columnType, charset: m.charset,
		catalog: m.colDefault.String,
	}
}

// showCreateTable returns a function that reads base table tblName's
// SHOW CREATE TABLE output from db, in utf8mb4 (see withUTF8MB4Results).
func showCreateTable(db sqlz.DB, tblName string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		var showCreate string
		err := withUTF8MB4Results(ctx, db, func(ctx context.Context, sess sqlz.DB) error {
			var name string
			return errw(sess.QueryRowContext(ctx, "SHOW CREATE TABLE "+stringz.BacktickQuote(tblName)).
				Scan(&name, &showCreate))
		})
		return showCreate, err
	}
}

// restoreTimeout is how long withUTF8MB4Results waits to restore a session's
// character_set_results, whether or not its context has ended.
const restoreTimeout = 10 * time.Second

// charsetNameRx matches a character set name, such as latin1.
var charsetNameRx = regexp.MustCompile(`^[0-9A-Za-z_]+$`)

// withUTF8MB4Results calls fn with a session of db whose
// character_set_results is utf8mb4, so that the server sends SHOW CREATE
// TABLE output unconverted. A location can set another character set, such
// as latin1, which converts the text of a quoted BINARY or VARBINARY default
// whose bytes are valid UTF-8, X'6100C3A9' among them, to other bytes. Where
// the catalog value is cut off at a NUL byte, as it is on MySQL 8 and later
// (see isMySQL8), nothing tells the converted bytes from the real ones.
//
// If db is a *sql.DB, the session is a connection of its own, for the length
// of fn. If the session's character_set_results is already utf8mb4, fn is
// called with it as is. Otherwise, it's set to utf8mb4 for fn, and then set
// back, with ctx's values but not its cancellation, so that a connection
// returned to db's pool has the character set it had. If it can't be set
// back, the connection is discarded rather than returned to the pool. A
// session that isn't db's own connection, such as a *sql.Tx, is set back in
// the same way, and an error is returned if that fails.
func withUTF8MB4Results(ctx context.Context, db sqlz.DB, fn func(ctx context.Context, sess sqlz.DB) error) error {
	sess := db
	var conn *sql.Conn
	if pool, ok := db.(interface {
		Conn(ctx context.Context) (*sql.Conn, error)
	}); ok {
		var err error
		if conn, err = pool.Conn(ctx); err != nil {
			return errw(err)
		}
		sess = conn
	}
	discard := false
	defer func() {
		if conn == nil {
			return
		}
		if discard {
			// database/sql closes a connection whose Raw function returns
			// driver.ErrBadConn, instead of returning it to the pool.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		lg.WarnIfCloseError(lg.FromContext(ctx), "Close connection", conn)
	}()

	var prev sql.NullString
	if err := sess.QueryRowContext(ctx, "SELECT @@session.character_set_results").Scan(&prev); err != nil {
		return errw(err)
	}
	if prev.Valid && strings.EqualFold(prev.String, "utf8mb4") {
		return fn(ctx, sess)
	}
	restore := "SET character_set_results = NULL"
	if prev.Valid {
		if !charsetNameRx.MatchString(prev.String) {
			return errz.Errorf("unexpected character_set_results: %q", prev.String)
		}
		restore = "SET character_set_results = " + prev.String
	}

	_, err := sess.ExecContext(ctx, "SET character_set_results = utf8mb4")
	if err != nil {
		err = errw(err)
	} else {
		err = fn(ctx, sess)
	}

	// Set it back even if the SET failed, which it may have done after the
	// server applied it, as when ctx ended.
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restoreTimeout)
	defer cancel()
	if _, restoreErr := sess.ExecContext(restoreCtx, restore); restoreErr != nil {
		if conn != nil {
			discard = true
			lg.FromContext(ctx).Warn("Discarding connection: cannot restore character_set_results",
				lga.Err, restoreErr)
		} else if err == nil {
			err = errz.Wrap(errw(restoreErr), "restore character_set_results")
		}
	}
	return err
}

// scanThenSetExactDefaults runs scan, which reads a source's tables from the
// catalog, then counts, which counts their rows, and retries the two with
// doRetry. Once they have succeeded, it calls setTablesExactDefaults for the
// columns scan returns, with the function showCreate returns for each table
// to read its SHOW CREATE TABLE output.
//
// The SHOW CREATE TABLE reads are outside the scan's retry: a slow read can't
// use up the budget the scan has to retry, such as a row count that fails
// with too many connections, and a retried scan doesn't repeat reads that
// have succeeded. Each read has its own retry budget.
func scanThenSetExactDefaults(ctx context.Context, scan func() (map[string][]exactDefault, error),
	counts func() error, showCreate func(tblName string) func(context.Context) (string, error),
) error {
	var cols map[string][]exactDefault
	if err := doRetry(ctx, func() error {
		var err error
		if cols, err = scan(); err != nil {
			return err
		}
		return counts()
	}); err != nil {
		return err
	}
	return setTablesExactDefaults(ctx, cols, showCreate)
}

// setTablesExactDefaults calls setExactDefaults for each table in cols, a
// map of table name to the table's columns for which needsShowCreateDefault
// is true, reading each table's SHOW CREATE TABLE output with the function
// showCreate returns for it.
//
// Each table's read has its own retry budget (see doRetry), so that a slow
// catalog scan before it, or the reads of other tables, don't use up the
// time it has to retry. A failure that outlasts the budget is returned as a
// *retriedError, which a retry around this one doesn't repeat.
func setTablesExactDefaults(ctx context.Context, cols map[string][]exactDefault,
	showCreate func(tblName string) func(context.Context) (string, error),
) error {
	for tblName, tblCols := range cols {
		if len(tblCols) == 0 {
			continue
		}
		read := showCreate(tblName)
		if err := doRetry(ctx, func() error {
			return setExactDefaults(ctx, read, tblName, tblCols)
		}); err != nil {
			return err
		}
	}
	return nil
}

// setExactDefaults sets the default_value of each column in cols, the
// columns of base table tblName for which needsShowCreateDefault is true, to
// its default as SHOW CREATE TABLE writes it, which readShowCreate reads
// once for the table.
//
// SHOW CREATE TABLE writes a BINARY or VARBINARY default exactly: as a hex
// literal, or as a quoted string literal (see literalDefault). It's reported
// as a hex literal (0x61006200), or as the empty string literal if empty. A
// BINARY column's default includes its NUL padding, as an insert of it does.
// It writes a string default as a quoted literal, or as a hex literal if the
// default has a character its output can't hold. A hex string default is
// reported as a quoted literal if its column's character set is UTF-8, and
// as is otherwise. DEFAULT(col) over an outer join, which gives a row
// whether or not the table has any, would also read a default exactly, but
// only for a nullable column: it's NULL for a NOT NULL one.
//
// If the table has been dropped since its columns were read, or a column's
// default can't be read from the output, the column keeps the default_value
// it has. If the read fails because the server has too many connections, or
// ctx is done, the error is returned, so that the caller can retry it rather
// than report an inexact default. Any other error is logged, and the columns
// keep their values. The output is in the connection's character set: if a
// location sets a charset other than utf8mb4, the bytes of a quoted literal
// can change, and a column whose bytes don't agree with its catalog value
// keeps that value (see exactDefault.agrees).
func setExactDefaults(ctx context.Context, readShowCreate func(context.Context) (string, error),
	tblName string, cols []exactDefault,
) error {
	if len(cols) == 0 {
		return nil
	}

	log := lg.FromContext(ctx)
	showCreate, err := readShowCreate(ctx)
	if err != nil {
		switch {
		case context.Cause(ctx) != nil:
			// ctx ended during the read. Whatever the read returned, such
			// as a generic context.Canceled, or an error that's otherwise
			// tolerated, ctx's cause is what ended it.
			return causeErr(err, context.Cause(ctx))
		case hasErrCode(err, errNumTableNotExist):
			log.Debug("Table dropped before its column defaults were read", lga.Table, tblName)
			return nil
		case isErrTooManyConnections(err),
			errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return err
		default:
			// The exact defaults only correct the catalog's values, so a
			// failure to read them doesn't fail the inspect.
			log.Warn("Cannot read column defaults from SHOW CREATE TABLE",
				lga.Table, tblName, lga.Err, err)
			return nil
		}
	}

	defs := showCreateColumnDefs(showCreate)
	tblCharset := tableCharset(showCreate)
	for _, c := range cols {
		def := defs[c.col.Name]
		if !c.defAgrees(def, tblCharset) {
			log.Warn("Column type in SHOW CREATE TABLE doesn't match the catalog",
				lga.Table, tblName, lga.Col, c.col.Name)
			continue
		}
		b, isHex, ok := literalDefault(def)
		if !ok {
			log.Warn("Cannot read column default from SHOW CREATE TABLE",
				lga.Table, tblName, lga.Col, c.col.Name)
			continue
		}
		if !c.agrees(b, isHex) {
			log.Warn("Column default in SHOW CREATE TABLE doesn't match the catalog",
				lga.Table, tblName, lga.Col, c.col.Name)
			continue
		}
		c.col.DefaultValue = exactDefaultValue(c, b, isHex)
	}
	return nil
}

// tableCharset returns the default character set in showCreate, a table's
// SHOW CREATE TABLE output, or empty if it has none. It's read from the table
// options after the column list, outside quotes, so that a COMMENT, or a
// TABLESPACE name, can't be mistaken for it.
func tableCharset(showCreate string) string {
	// The column list ends at the first line, outside quotes, that starts
	// with a closing parenthesis.
	i := nextUnquoted(showCreate, 0, func(c byte) bool { return c == '(' })
	for i < len(showCreate) && !strings.HasPrefix(showCreate[i:], "\n)") {
		i = nextUnquoted(showCreate, i+1, func(c byte) bool { return c == '\n' })
	}
	if i >= len(showCreate) {
		return ""
	}
	return wordAfter(showCreate[i:], " DEFAULT CHARSET=")
}

// columnCharset returns the character set that def, a column's definition
// from SHOW CREATE TABLE after its type, names before its DEFAULT clause, or
// empty if it names none.
func columnCharset(def string) string {
	return wordAfter(def[:defaultIndex(def)], " CHARACTER SET ")
}

// wordAfter returns the character set name that follows kw in s, where kw
// starts with a space and is outside quotes, or empty if kw isn't found.
func wordAfter(s, kw string) string {
	i := indexUnquoted(s, kw)
	if i >= len(s) {
		return ""
	}
	rest := s[i+len(kw):]
	end := strings.IndexFunc(rest, func(r rune) bool {
		return r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	})
	if end < 0 {
		end = len(rest)
	}
	return rest[:end]
}

// sameCharset reports whether a and b name the same character set, taking
// utf8 to be utf8mb3, as MySQL 8.0 before 8.0.30 names it.
func sameCharset(a, b string) bool {
	norm := func(s string) string {
		s = strings.ToLower(s)
		if s == "utf8" {
			return "utf8mb3"
		}
		return s
	}
	return norm(a) == norm(b)
}

// bmpText returns s with each character outside the Basic Multilingual Plane
// written as a question mark, as MySQL 8 writes it in information_schema.
func bmpText(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		if r > 0xFFFF {
			r = '?'
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// defAgrees reports whether def, column c's definition from SHOW CREATE
// TABLE, is for a column of c's type and character set, given tblCharset,
// the table's default character set. It isn't if the table was replaced by
// one with a column of the same name but another type after its catalog rows
// were read.
//
// def must start with c's COLUMN_TYPE, which is the type as SHOW CREATE
// TABLE writes it, but with a character outside the Basic Multilingual Plane
// in an ENUM or SET value as a question mark. A BINARY or VARBINARY column
// has no character set. Another column's character set is the one def names
// before its DEFAULT clause, or else the table's, if SHOW CREATE TABLE
// writes it.
func (c exactDefault) defAgrees(def, tblCharset string) bool {
	rest, ok := strings.CutPrefix(def, c.columnType)
	if !ok {
		rest, ok = strings.CutPrefix(bmpText(def), c.columnType)
	}
	if !ok || (rest != "" && rest[0] != ' ') {
		return false
	}

	charset := columnCharset(rest)
	if c.dataType == "binary" || c.dataType == "varbinary" {
		return charset == ""
	}
	if charset == "" {
		charset = tblCharset
	}
	// Under the ANSI sql_mode, SHOW CREATE TABLE writes no table options, and
	// so no DEFAULT CHARSET: a column that has the table's character set has
	// none written, and the comparison of its default (see agrees) decides.
	return charset == "" || sameCharset(charset, c.charset)
}

// agrees reports whether b, column c's default bytes from SHOW CREATE TABLE
// (written as a hex literal if isHex is true), agree with its catalog value,
// as they do unless SHOW CREATE TABLE's output was converted to a connection
// character set that changed them (see setExactDefaults).
//
// A BINARY or VARBINARY catalog value, as a hex literal or raw bytes, must
// be b up to its first NUL byte, or all of b. A string catalog value must
// be b with each character outside the Basic Multilingual Plane written as a
// question mark. A hex string default on a column whose character set isn't
// UTF-8 is in that character set, whatever the connection's, and is decoded
// from it before it's compared (see decodeCharset). If it can't be decoded,
// it doesn't agree.
func (c exactDefault) agrees(b []byte, isHex bool) bool {
	if c.dataType == "binary" || c.dataType == "varbinary" {
		cat := []byte(c.catalog)
		if rest, ok := strings.CutPrefix(c.catalog, "0x"); ok {
			var err error
			if cat, err = hex.DecodeString(rest); err != nil {
				return false
			}
		}
		return bytes.HasPrefix(b, cat) && (len(b) == len(cat) || b[len(cat)] == 0)
	}

	text := string(b)
	if isHex && strings.EqualFold(c.charset, "gb18030") {
		return gb18030Match(b, c.catalog)
	}
	if isHex && !strings.HasPrefix(c.charset, "utf8") {
		var ok bool
		if text, ok = decodeCharset(b, c.charset); !ok {
			return false
		}
	}
	if !utf8.ValidString(text) {
		return false
	}
	if !holdsNonBMP(c.charset) && bmpText(text) != text {
		// A column in the catalog's character set can't have this default.
		// Under the ANSI sql_mode, SHOW CREATE TABLE doesn't write the
		// character set the table now has (see defAgrees).
		return false
	}
	return catalogMatch(text, c.catalog)
}

// holdsNonBMP reports whether the character set charset can hold a
// character outside the Basic Multilingual Plane.
func holdsNonBMP(charset string) bool {
	switch strings.ToLower(charset) {
	case "utf8mb4", "utf16", "utf16le", "utf32", "gb18030":
		return true
	default:
		return false
	}
}

// catalogMatch reports whether text, a default from SHOW CREATE TABLE,
// matches catalog, its information_schema value, which has a question mark
// for each character of text outside the Basic Multilingual Plane.
func catalogMatch(text, catalog string) bool {
	return bmpText(text) == catalog
}

// gb18030Overrides holds the gb18030 characters that MySQL decodes
// differently than Go's decoder, by their bytes, with MySQL's character.
// Go's decoder follows GB18030 as the WHATWG Encoding Standard has it. From
// the encoding of every BMP character on MySQL 8.4.13, these three differ in
// both directions, and Go doesn't decode MySQL's private-use characters,
// U+E000 to U+E864, at all (see gb18030UserDefined and gb18030Unmapped).
var gb18030Overrides = map[string]rune{
	"\xA8\xBC":         0x1E3F, // ḿ: U+FFFD in Go.
	"\x81\x35\xF4\x37": 0xE7C7, // U+1E3F in Go.
	"\xA3\xA0":         0xE5E5, // U+3000 in Go.
}

// gb18030UserDefined returns the character MySQL decodes seq, a two-byte
// gb18030 sequence, as, and true, if seq is in one of GB18030's three
// user-defined areas, which map to U+E000 to U+E765 in order, and which Go's
// decoder decodes as U+FFFD:
//
//   - AAA1 to AFFE: U+E000 to U+E233.
//   - F8A1 to FEFE: U+E234 to U+E4C5.
//   - A140 to A7A0, without a 7F second byte: U+E4C6 to U+E765.
func gb18030UserDefined(seq []byte) (rune, bool) {
	if len(seq) != 2 {
		return 0, false
	}
	b1, b2 := rune(seq[0]), rune(seq[1])
	switch {
	case b1 >= 0xAA && b1 <= 0xAF && b2 >= 0xA1 && b2 <= 0xFE:
		return 0xE000 + (b1-0xAA)*94 + (b2 - 0xA1), true
	case b1 >= 0xF8 && b1 <= 0xFE && b2 >= 0xA1 && b2 <= 0xFE:
		return 0xE234 + (b1-0xF8)*94 + (b2 - 0xA1), true
	case b1 >= 0xA1 && b1 <= 0xA7 && b2 >= 0x40 && b2 <= 0xA0 && b2 != 0x7F:
		if b2 > 0x7F {
			b2--
		}
		return 0xE4C6 + (b1-0xA1)*96 + (b2 - 0x40), true
	default:
		return 0, false
	}
}

// gb18030Unmapped reports whether r is one of the other characters that
// MySQL encodes in gb18030 as a sequence Go's decoder decodes as U+FFFD:
// private-use characters, U+E766 to U+E864, at sequences outside the
// user-defined areas (see gb18030UserDefined), such as A2AB for U+E766.
func gb18030Unmapped(r rune) bool {
	return r >= 0xE766 && r <= 0xE864
}

// gb18030Match reports whether b, a gb18030 default from SHOW CREATE TABLE,
// matches catalog, its information_schema value, as catalogMatch does for
// text. Each gb18030 character is decoded as MySQL decodes it (see
// gb18030Overrides and gb18030UserDefined). Another sequence Go can't decode
// matches only one of MySQL's other private-use characters (see
// gb18030Unmapped), and a U+FFFD that Go decodes from its own sequence,
// 84 31 A4 37, matches only U+FFFD.
func gb18030Match(b []byte, catalog string) bool {
	cat := []rune(catalog)
	n := 0
	for i := 0; i < len(b); {
		size := 1
		switch c := b[i]; {
		case c < 0x80:
		case c == 0x80 || c == 0xFF:
			return false
		case i+1 < len(b) && b[i+1] >= 0x30 && b[i+1] <= 0x39:
			size = 4
		default:
			size = 2
		}
		if i+size > len(b) || n == len(cat) {
			return false
		}
		seq := b[i : i+size]
		i += size

		r, ok := gb18030Overrides[string(seq)]
		if !ok {
			text, err := simplifiedchinese.GB18030.NewDecoder().Bytes(seq)
			runes := []rune(string(text))
			if err != nil || len(runes) != 1 {
				return false
			}
			r = runes[0]
			if r == utf8.RuneError && string(seq) != "\x84\x31\xA4\x37" {
				var ok bool
				if r, ok = gb18030UserDefined(seq); !ok {
					// One of MySQL's other private-use characters, which
					// this matches without telling them apart.
					if !gb18030Unmapped(cat[n]) {
						return false
					}
					n++
					continue
				}
			}
		}
		if r > 0xFFFF {
			r = '?'
		}
		if r != cat[n] {
			return false
		}
		n++
	}
	return n == len(cat)
}

// decodeCharset returns b, a value in the character set charset, as UTF-8
// text, and true if b is valid in charset and charset is one that SHOW CREATE
// TABLE writes a string default in as hex: one that can hold a character
// outside the Basic Multilingual Plane, other than UTF-8 and gb18030 (see
// gb18030Match). Those are utf16, utf16le and utf32, and ucs2, which can't,
// is included.
func decodeCharset(b []byte, charset string) (string, bool) {
	var units []uint16
	switch strings.ToLower(charset) {
	case "ucs2":
		if len(b)%2 != 0 {
			return "", false
		}
		var sb strings.Builder
		for i := 0; i < len(b); i += 2 {
			r := rune(b[i])<<8 | rune(b[i+1])
			if utf16.IsSurrogate(r) {
				return "", false
			}
			sb.WriteRune(r)
		}
		return sb.String(), true
	case "utf16":
		if len(b)%2 != 0 {
			return "", false
		}
		for i := 0; i < len(b); i += 2 {
			units = append(units, uint16(b[i])<<8|uint16(b[i+1]))
		}
	case "utf16le":
		if len(b)%2 != 0 {
			return "", false
		}
		for i := 0; i < len(b); i += 2 {
			units = append(units, uint16(b[i+1])<<8|uint16(b[i]))
		}
	case "utf32":
		if len(b)%4 != 0 {
			return "", false
		}
		var sb strings.Builder
		for i := 0; i < len(b); i += 4 {
			r := rune(b[i])<<24 | rune(b[i+1])<<16 | rune(b[i+2])<<8 | rune(b[i+3])
			if !utf8.ValidRune(r) {
				return "", false
			}
			sb.WriteRune(r)
		}
		return sb.String(), true
	default:
		return "", false
	}
	// utf16.Decode writes an unpaired surrogate as U+FFFD, so check pairing
	// first.
	for i := 0; i < len(units); i++ {
		switch u := units[i]; {
		case utf16.IsSurrogate(rune(u)) && u < 0xDC00:
			if i+1 == len(units) || units[i+1] < 0xDC00 || units[i+1] > 0xDFFF {
				return "", false
			}
			i++
		case utf16.IsSurrogate(rune(u)):
			return "", false
		}
	}
	return string(utf16.Decode(units)), true
}

// exactDefaultValue returns the default_value for column c, whose default's
// bytes are b, written as a hex literal in SHOW CREATE TABLE if isHex is
// true. See setExactDefaults.
func exactDefaultValue(c exactDefault, b []byte, isHex bool) string {
	switch {
	case c.dataType == "binary" || c.dataType == "varbinary":
		if len(b) == 0 {
			return "''"
		}
	case !isHex || (strings.HasPrefix(c.charset, "utf8") && utf8.Valid(b)):
		return quoteLiteral(string(b))
	}
	return "0x" + strings.ToUpper(hex.EncodeToString(b))
}

// showCreateColumnDefs returns the column definitions in showCreate, a
// table's SHOW CREATE TABLE output, by column name: what follows the name,
// such as varchar(10) DEFAULT 'a'. SHOW CREATE TABLE quotes a name with
// backticks, or with double quotes under the ANSI_QUOTES sql_mode, and with
// sql_quote_show_create off leaves a name that needs no quoting bare.
//
// The output has a definition per line, but a quoted name can itself have a
// newline, so the lines are split only at a newline outside quotes. Lines for
// keys and constraints are included under their first word, which no column
// can have as a bare name.
func showCreateColumnDefs(showCreate string) map[string]string {
	defs := map[string]string{}
	isNewline := func(c byte) bool { return c == '\n' }
	i := nextUnquoted(showCreate, 0, func(c byte) bool { return c == '(' })
	for i < len(showCreate) {
		end := nextUnquoted(showCreate, i+1, isNewline)
		line := strings.TrimSpace(showCreate[i+1 : end])
		i = end
		if strings.HasPrefix(line, ")") {
			break
		}
		line = strings.TrimSuffix(line, ",")
		if line == "" {
			continue
		}

		var name, def string
		switch q := line[0]; q {
		case '`', '"':
			nameEnd := quotedEnd(line, 0)
			if nameEnd > len(line) || line[nameEnd-1] != q {
				continue
			}
			name = strings.ReplaceAll(line[1:nameEnd-1], string([]byte{q, q}), string(q))
			def = line[nameEnd:]
		default:
			name, def, _ = strings.Cut(line, " ")
		}
		if _, ok := defs[name]; !ok {
			defs[name] = strings.TrimSpace(def)
		}
	}
	return defs
}

// quotedEnd returns the index just after the quoted text that starts at
// s[i], a single quote, double quote or backtick, or len(s) if it isn't
// closed. A doubled quote character is part of the text, and so, in a
// single-quoted string, is a character after a backslash.
func quotedEnd(s string, i int) int {
	q := s[i]
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			if q == '\'' {
				j++
			}
		case q:
			if j+1 < len(s) && s[j+1] == q {
				j++
				continue
			}
			return j + 1
		}
	}
	return len(s)
}

// nextUnquoted returns the index of the first byte of s from i that's outside
// quotes (see quotedEnd) and for which stop is true, or len(s) if there's
// none.
func nextUnquoted(s string, i int, stop func(byte) bool) int {
	for i < len(s) {
		switch c := s[i]; {
		case c == '\'' || c == '"' || c == '`':
			i = quotedEnd(s, i)
		case stop(c):
			return i
		default:
			i++
		}
	}
	return len(s)
}

// defaultIndex returns the index in def, a column's definition from SHOW
// CREATE TABLE, of its DEFAULT clause, with its leading space, or len(def) if
// it has none. The keyword is matched outside quotes.
func defaultIndex(def string) int {
	return indexUnquoted(def, " DEFAULT ")
}

// indexUnquoted returns the index in s of kw, which starts with a space,
// outside quotes (see nextUnquoted), or len(s) if there's none.
func indexUnquoted(s, kw string) int {
	i := nextUnquoted(s, 0, func(c byte) bool { return c == ' ' })
	for i < len(s) && !strings.HasPrefix(s[i:], kw) {
		i = nextUnquoted(s, i+1, func(c byte) bool { return c == ' ' })
	}
	return i
}

// literalDefault returns the bytes of the literal default in def, a column's
// definition from SHOW CREATE TABLE (see showCreateColumnDefs), and true for
// isHex if the default is a hex literal (0xFF0027, or x'ff0027'), as SHOW
// CREATE TABLE writes a value its output can't hold as text. Otherwise the
// default is a quoted string literal ('a\0b'), whose escapes
// parseStringLiteral undoes. ok is false if def has no literal default.
func literalDefault(def string) (b []byte, isHex, ok bool) {
	const kw = " DEFAULT "
	i := defaultIndex(def)
	if i >= len(def) {
		return nil, false, false
	}

	var err error
	lit := strings.TrimPrefix(def[i+len(kw):], "_binary")
	if len(lit) > 2 && (lit[0] == 'x' || lit[0] == 'X') && lit[1] == '\'' {
		end := strings.IndexByte(lit[2:], '\'')
		if end < 0 {
			return nil, false, false
		}
		if b, err = hex.DecodeString(lit[2 : 2+end]); err != nil {
			return nil, false, false
		}
		return b, true, true
	}
	if rest, found := strings.CutPrefix(lit, "0x"); found {
		end := strings.IndexFunc(rest, func(r rune) bool {
			return !strings.ContainsRune("0123456789abcdefABCDEF", r)
		})
		if end < 0 {
			end = len(rest)
		}
		if b, err = hex.DecodeString(rest[:end]); err != nil {
			return nil, false, false
		}
		return b, true, true
	}
	b, ok = parseStringLiteral(lit)
	return b, false, ok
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

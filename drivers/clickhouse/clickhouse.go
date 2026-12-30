// Package clickhouse implements the sq driver for ClickHouse, a column-oriented
// OLAP database management system. This driver uses the clickhouse-go v2 library
// to communicate with ClickHouse servers via the native TCP protocol.
//
// # Connection String Format
//
// ClickHouse connection strings follow the URL format:
//
//	clickhouse://[username:password@]host[:port]/database[?param=value]
//
// Examples:
//
//	clickhouse://default:@localhost:9000/default
//	clickhouse://user:pass@host:9000/mydb?secure=true
//
// Unlike some database drivers (e.g., pgx for PostgreSQL), clickhouse-go does
// not automatically apply a default port. This driver handles that by applying
// port 9000 for non-secure connections or 9440 for secure connections (when
// secure=true is specified).
//
// # ClickHouse-Specific Behavior
//
// ClickHouse differs from traditional SQL databases in several ways that affect
// this driver's implementation:
//
//   - No ACID Transactions: ClickHouse is optimized for OLAP workloads and does
//     not support traditional transactions. Inserts are atomic at the batch level.
//
//   - MergeTree Engine: All tables created by this driver use the MergeTree
//     engine, which requires an ORDER BY clause. The ordering key is the
//     primary key column, else the first NOT NULL column, else tuple() (no
//     ordering key).
//
//   - ALTER TABLE UPDATE: ClickHouse does not support standard UPDATE statements.
//     Instead, this driver uses ALTER TABLE ... UPDATE syntax.
//
//   - Schema = Database: ClickHouse uses "database" terminology where other SQL
//     databases use "schema". This driver maps both concepts to ClickHouse databases.
//
//   - Type System: ClickHouse has distinct signed (Int8-64) and unsigned (UInt8-64)
//     integer types, nullable wrappers (Nullable(T)), and storage optimizations
//     (LowCardinality(T)). See typefields.go for type mapping details.
//
// # Driver Registration
//
// The driver is registered with sq's driver registry via the Provider type:
//
//	registry.AddProvider(drivertype.ClickHouse, &clickhouse.Provider{Log: log})
package clickhouse

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"

	chv2 "github.com/ClickHouse/clickhouse-go/v2" // Also registers the "clickhouse" database/sql driver.

	"github.com/neilotoole/sq/drivers/internal/dbprops"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/httpz"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

const (
	// Type is the ClickHouse driver type.
	Type = drivertype.ClickHouse

	// defaultPort is the default ClickHouse native protocol port (non-secure).
	defaultPort = 9000

	// defaultSecurePort is the default ClickHouse native protocol port with TLS.
	defaultSecurePort = 9440
)

// locationWithDefaultPort returns the location string with the default port
// added if no port is specified. The second return value is the port added,
// or zero if none was added. The clickhouse-go driver does not apply a
// default port automatically.
//
// The default port depends on whether TLS is enabled:
//   - Non-secure (default): 9000
//   - Secure (secure=true): 9440
func locationWithDefaultPort(loc string) (string, int, error) {
	u, err := url.Parse(loc)
	if err != nil {
		// Both the URL and the underlying parse error can quote credentials.
		return "", 0, errz.Wrap(httpz.RedactURLError(err), "parse clickhouse location")
	}

	if u.Port() != "" {
		// Port already specified, return as-is
		return loc, 0, nil
	}

	// Determine the appropriate default port based on secure parameter
	port := defaultPort
	if u.Query().Get("secure") == "true" {
		port = defaultSecurePort
	}

	// No port specified, add the default port
	u.Host = u.Hostname() + ":" + strconv.Itoa(port)
	return u.String(), port, nil
}

// locationWithDatabase returns loc with its database set to dbName. It sets the
// "database" param, which clickhouse-go prefers to a database in loc's path.
func locationWithDatabase(loc, dbName string) (string, error) {
	u, err := url.Parse(loc)
	if err != nil {
		// Both the URL and the underlying parse error can quote credentials.
		return "", errz.Wrap(httpz.RedactURLError(err), "parse clickhouse location")
	}

	q := u.Query()
	q.Set("database", dbName)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// connLocation returns the location that src's connections are opened with, the options that
// clickhouse-go reads from it, and the default port that it added, or zero. If src has a schema
// override, it's the location's database, so it's the current database of every connection.
// Anything that opens a connection must use this location or these options: otherwise, it would
// read or write tables in another database than src's other connections.
func connLocation(src *source.Source) (loc string, opts *chv2.Options, portAdded int, err error) {
	if loc, opts, portAdded, err = parseLocation(src.Location.Reveal(), src.Schema); err != nil {
		return "", nil, 0, locationError(src, err)
	}
	return loc, opts, portAdded, nil
}

// parseLocation implements connLocation for text, a location, and schma, which can be empty. The
// error can quote text.
func parseLocation(text, schma string) (loc string, opts *chv2.Options, portAdded int, err error) {
	if loc, portAdded, err = locationWithDefaultPort(text); err != nil {
		return "", nil, 0, err
	}
	if schma != "" {
		if loc, err = locationWithDatabase(loc, schma); err != nil {
			return "", nil, 0, err
		}
	}
	if opts, err = chv2.ParseDSN(loc); err != nil {
		return "", nil, 0, errz.Err(err)
	}
	return loc, opts, portAdded, nil
}

// locationError returns the error for src if its location can't be parsed. Arg err is the error
// from clickhouse-go or net/url.
func locationError(src *source.Source, err error) error {
	accepts := func(text string) bool {
		_, _, _, parseErr := parseLocation(text, src.Schema)
		return parseErr == nil
	}
	return driver.LocationError(src, err, accepts,
		"clickhouse [dsn parse]: https without TLS",
		"clickhouse [dsn parse]: http with TLS specify",
		"clickhouse [dsn parse]: tls_server_name must not be empty",
		"clickhouse [dsn parse]: tls_server_name requires secure=true",
		"block_buffer_size must be greater than 0",
	)
}

// Provider is the ClickHouse implementation of driver.Provider.
// It serves as a factory for creating ClickHouse driver instances.
//
// Provider is registered with sq's driver registry to handle sources
// with the "clickhouse" driver type. When sq needs to interact with a
// ClickHouse source, it calls DriverFor to obtain a driver instance.
type Provider struct {
	// Log is the logger used by driver instances created by this provider.
	// It should be set before registering the provider with the driver registry.
	Log *slog.Logger

	// Scrubber gets the passwords that clickhouse-go reads from a source's location. It can be nil.
	Scrubber *secret.Scrubber
}

// DriverFor implements driver.Provider.
func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != Type {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}

	return &driveri{log: p.Log, scrubber: p.Scrubber}, nil
}

var (
	_ driver.Provider  = (*Provider)(nil)
	_ driver.SQLDriver = (*driveri)(nil)
)

// driveri is the ClickHouse implementation of driver.SQLDriver.
// It provides all the database operations needed by sq to interact with
// ClickHouse sources, including connection management, DDL operations
// (CREATE TABLE, DROP TABLE, etc.), DML operations (INSERT, UPDATE),
// and metadata retrieval.
//
// The "i" suffix follows the sq convention for internal driver implementations
// that are not exported (e.g., driveri, grip).
type driveri struct {
	// log is the logger for driver operations. It is passed from the Provider
	// when the driver is created via DriverFor.
	log *slog.Logger

	// scrubber is Provider.Scrubber.
	scrubber *secret.Scrubber

	// keepJoinUseNulls is true if the location of the source that the driver was
	// opened for sets join_use_nulls. SLQ queries then leave the setting alone:
	// see renderOuterJoinNulls. It's set only on the driver of an open source.
	keepJoinUseNulls bool
}

// ConnParams implements driver.SQLDriver. It returns the ClickHouse-specific
// connection parameters that can be used in connection strings. Each parameter
// maps to a list of valid values (or example values for open-ended parameters).
//
// Supported parameters:
//   - dial_timeout: Connection timeout (e.g., "10s")
//   - compress: Compression algorithm (true, false, lz4, zstd, gzip)
//   - secure: Enable TLS (true, false)
//   - skip_verify: Skip TLS certificate verification (true, false)
//   - connection_open_strategy: Load balancing strategy (in_order, round_robin)
//   - max_open_conns: Maximum open connections
//   - max_idle_conns: Maximum idle connections
//   - conn_max_lifetime: Connection maximum lifetime (e.g., "1h")
func (d *driveri) ConnParams() map[string][]string {
	return map[string][]string{
		"dial_timeout":             {"10s"},
		"compress":                 {"true", "false", "lz4", "zstd", "gzip"},
		"secure":                   {"true", "false"},
		"skip_verify":              {"true", "false"},
		"connection_open_strategy": {"in_order", "round_robin"},
		"max_open_conns":           {"10"},
		"max_idle_conns":           {"5"},
		"conn_max_lifetime":        {"1h"},
	}
}

// LocationShape implements driver.SQLDriver.
func (d *driveri) LocationShape() driver.LocationShape {
	return driver.LocationShape{
		Type:    drivertype.ClickHouse,
		Schemes: []string{"clickhouse"},
		Segments: []driver.Segment{
			{Kind: driver.SegCredentials, Optional: true},
			{Kind: driver.SegAuthority},
			{Kind: driver.SegPathName, Optional: true, Placeholder: "db"},
			{Kind: driver.SegConnParams, Optional: true},
		},
	}
}

// ErrWrapFunc implements driver.SQLDriver.
func (d *driveri) ErrWrapFunc() func(error) error {
	return errw
}

// DriverMetadata implements driver.Driver.
func (d *driveri) DriverMetadata() driver.Metadata {
	return driver.Metadata{
		Type:        Type,
		Description: "ClickHouse",
		Doc:         "https://github.com/ClickHouse/clickhouse-go",
		IsSQL:       true,
		DefaultPort: defaultPort,
	}
}

func classifyFunc(name string, _ int) ast.FuncClass {
	switch name {
	case "any", "anylast", "first_value", "last_value", "uniq", "uniqexact", "uniqcombined", "grouparray",
		"groupuniqarray", "groupconcat", "argmin", "argmax", "median", "quantile",
		"quantiles", "stddevpop", "stddevsamp", "varpop", "varsamp":
		return ast.FuncAggregate
	default:
		return dialect.DefaultFuncClass(name)
	}
}

// Dialect implements driver.SQLDriver. It returns the SQL dialect configuration
// for ClickHouse, which defines how SQL is generated for this database.
//
// Key dialect characteristics:
//   - Placeholders: Uses ? for positional parameters (like MySQL)
//   - Enquote: Uses backticks for identifier quoting (e.g., `table_name`)
//   - MaxBatchValues: 10000 (ClickHouse is optimized for large batch inserts)
//   - Joins: Supports all standard join types
func (d *driveri) Dialect() dialect.Dialect {
	return dialect.Dialect{
		IngestDecimal:             kind.DecimalRange{IntegerDigits: 14, FractionalDigits: 4},
		ClassifyFunc:              classifyFunc,
		Type:                      Type,
		Placeholders:              placeholders,
		Enquote:                   enquoteClickHouse,
		ExecModeFor:               execModeFor,
		MaxBatchValues:            10000,
		Ops:                       dialect.DefaultOps(),
		Joins:                     jointype.All(),
		IsRowsAffectedUnsupported: true,
		// clickhouse-go's transactions do nothing, and NewBatchInsert
		// writes over its own native connection.
		TxSupport: dialect.TxNoOp,
		StableRead: dialect.StableRead{
			OrderByColumns: true,
			Unsortable:     unsortableType,
			SortType:       sortType,
			StoredOrder:    storedOrder,
		},
	}
}

// unsortableTypeNames are the ClickHouse types that can't appear in ORDER BY,
// alone or nested in another type such as Array or Tuple. ClickHouse rejects
// them with code 44 (ILLEGAL_COLUMN).
var unsortableTypeNames = map[string]struct{}{
	"AggregateFunction": {},
	"Dynamic":           {},
	// Geometry is a Variant of the geo types.
	"Geometry": {},
	"QBit":     {},
	"Variant":  {},
}

// unsortableType reports whether a column of ClickHouse type colType, as in
// system.columns.type (for example "Array(Variant(String, UInt8))"), can't
// appear in ORDER BY. It looks for a type name from unsortableTypeNames among
// the identifiers in colType, skipping quoted text (see quotedEnd). It
// implements dialect.StableRead.Unsortable.
//
// A Tuple field or JSON path whose name needs no quoting isn't told apart
// from a type, so a field named Dynamic, as in "Tuple(Dynamic String)", makes
// the column unsortable. That only leaves the column out of the order.
//
// A plain read of a ClickHouse table reads its parts in parallel, and returns
// the rows in a different order from one read to the next, so sq diff orders
// the read. That's cheap when the order starts with the table's sorting key,
// because each part of a MergeTree table is stored sorted by it, and ClickHouse
// merges the sorted parts rather than sorting the whole table.
func unsortableType(colType string) bool {
	for i := 0; i < len(colType); {
		c := colType[i]
		switch {
		case c == '\'' || c == '`':
			i = quotedEnd(colType, i)
		case isIdentByte(c):
			j := i
			for j < len(colType) && isIdentByte(colType[j]) {
				j++
			}
			if _, ok := unsortableTypeNames[colType[i:j]]; ok {
				return true
			}
			i = j
		default:
			i++
		}
	}
	return false
}

// quotedEnd returns the index just after the quoted text in a ClickHouse type
// that starts at s[i], which is its opening quote: a single quote, as around
// an Enum label or a time zone, or a backquote, as around a Tuple field name
// that needs quoting, such as `it's`. A backslash in the text escapes the
// next character. It returns len(s) if the text has no closing quote.
func quotedEnd(s string, i int) int {
	quote := s[i]
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++ // Skip the escaped character.
		case quote:
			return j + 1
		}
	}
	return len(s)
}

// sortWrappers are the ClickHouse type wrappers that don't change how the
// wrapped type sorts its values: Nullable adds NULL, which sorts after every
// value, and LowCardinality changes only how the values are stored.
var sortWrappers = map[string]struct{}{
	"LowCardinality": {},
	"Nullable":       {},
}

// sortTypeClasses maps a ClickHouse type name, as system.columns.type has
// it, to the name of the types that sort its values in the same order. Every
// integer type sorts by numeric value, and so do every floating-point type
// and every Decimal type. Both date types sort by date, and both
// date-and-time types by point in time.
var sortTypeClasses = map[string]string{
	"Int8": "Int", "Int16": "Int", "Int32": "Int", "Int64": "Int", "Int128": "Int", "Int256": "Int",
	"UInt8": "Int", "UInt16": "Int", "UInt32": "Int", "UInt64": "Int", "UInt128": "Int", "UInt256": "Int",
	"BFloat16": "Float", "Float32": "Float", "Float64": "Float",
	"Date": "Date", "Date32": "Date",
	"DateTime": "DateTime", "DateTime64": "DateTime",
	"Decimal": "Decimal",
}

// sortClassesNoArgs are the classes of sortTypeClasses whose types take
// arguments that don't change how the type sorts its values: the precision
// and scale of a Decimal, and the precision and time zone of a DateTime or
// DateTime64, which changes only how a value is shown.
var sortClassesNoArgs = map[string]struct{}{
	"DateTime": {},
	"Decimal":  {},
}

// sortType returns the type that a column of ClickHouse type colType, as in
// system.columns.type, sorts like, so that two types that sort the same
// values in the same order give the same result. It drops the sortWrappers,
// at any depth, and renames each type in sortTypeClasses to its class,
// without its arguments if the class is in sortClassesNoArgs. So
// "Array(Nullable(UInt32))" gives "Array(Int)", and "DateTime64(3, 'UTC')"
// gives "DateTime". Quoted text, such as an Enum label or a quoted Tuple
// field name, is kept as it is (see quotedEnd). It implements
// dialect.StableRead.SortType.
//
// Any other two types that differ are taken to sort differently. Some do:
// ClickHouse sorts an Enum by its numbers rather than its labels, and a UUID
// by its two 64-bit halves, so neither sorts like a String holding the same
// text, which is how sq reads them.
func sortType(colType string) string {
	var sb strings.Builder
	// drops records, for each open parenthesis, whether its closing
	// parenthesis is dropped too, because it closes a wrapper.
	var drops []bool
	for i := 0; i < len(colType); {
		c := colType[i]
		switch {
		case c == '\'' || c == '`':
			// Copy the quoted text as it is.
			j := quotedEnd(colType, i)
			sb.WriteString(colType[i:j])
			i = j
		case isIdentByte(c):
			j := i
			for j < len(colType) && isIdentByte(colType[j]) {
				j++
			}
			name := colType[i:j]
			if _, ok := sortWrappers[name]; ok && j < len(colType) && colType[j] == '(' {
				drops = append(drops, true)
				i = j + 1
				continue
			}
			if class, ok := sortTypeClasses[name]; ok {
				name = class
				if _, noArgs := sortClassesNoArgs[class]; noArgs && j < len(colType) && colType[j] == '(' {
					j = parenEnd(colType, j)
				}
			}
			sb.WriteString(name)
			i = j
		case c == '(':
			drops = append(drops, false)
			sb.WriteByte(c)
			i++
		case c == ')':
			var drop bool
			if n := len(drops); n > 0 {
				drop, drops = drops[n-1], drops[:n-1]
			}
			if !drop {
				sb.WriteByte(c)
			}
			i++
		default:
			sb.WriteByte(c)
			i++
		}
	}
	return sb.String()
}

// parenEnd returns the index just after the parenthesized text in a
// ClickHouse type that starts at s[i], which is its opening parenthesis, such
// as a type's arguments: the index just after the matching closing
// parenthesis. A parenthesis in quoted text doesn't count (see quotedEnd). It
// returns len(s) if the text has no matching closing parenthesis.
func parenEnd(s string, i int) int {
	depth := 0
	for i < len(s) {
		switch s[i] {
		case '\'', '`':
			i = quotedEnd(s, i)
			continue
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i + 1
			}
		}
		i++
	}
	return len(s)
}

// storedOrder returns the virtual columns that give the position at which a
// table of the given engine, as in system.tables.engine, stores each row, or
// nil if the engine has none. It implements dialect.StableRead.StoredOrder.
//
// Every engine of the MergeTree family, such as ReplacingMergeTree or
// ReplicatedMergeTree, has _part_index, the index of the row's part among the
// parts that the query reads, and _part_offset, the row's offset in that
// part. Ordered by them, the rows come back as a read on one thread returns
// them: part by part, and within a part in the order it stores them. The
// parts come in the order of their partition IDs, as text, so partition 10
// comes before partition 2, and within a partition in the order of their
// block numbers. A merge of parts keeps rows that tie on the sorting key in
// that order, so the order of such rows doesn't change when parts are merged.
//
// The order doesn't use _part, the part's name, because it sorts as text:
// all_10_10_0 sorts before all_2_2_0, though the table stores it after.
func storedOrder(engine string) []string {
	if strings.HasSuffix(engine, "MergeTree") {
		return []string{"_part_index", "_part_offset"}
	}
	return nil
}

// isIdentByte reports whether c can appear in a ClickHouse type identifier.
func isIdentByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// placeholders generates SQL placeholder strings for parameterized queries.
// ClickHouse uses positional ? placeholders (like MySQL), not numbered
// placeholders (like PostgreSQL's $1, $2).
//
// For example, placeholders(2, 3) returns "(?, ?), (?, ?), (?, ?)".
//
// This function is used by the dialect to generate INSERT statements with
// multiple rows of values.
func placeholders(numCols, numRows int) string {
	rows := make([]string, numRows)

	var sb strings.Builder
	for i := range numRows {
		sb.Reset()
		sb.WriteRune('(')
		for j := range numCols {
			sb.WriteRune('?')
			if j < numCols-1 {
				sb.WriteString(driver.Comma)
			}
		}
		sb.WriteRune(')')
		rows[i] = sb.String()
	}

	return strings.Join(rows, driver.Comma)
}

// Renderer implements driver.SQLDriver. It returns a SQL renderer configured
// for ClickHouse's SQL dialect.
//
// The renderer maps sq's built-in functions to ClickHouse equivalents:
//   - schema() -> currentDatabase()
//   - catalog() -> currentDatabase()
//   - contains(col, lit) -> position(col, 'lit') > 0
//   - startswith(col, lit) -> startsWith(col, 'lit')
//   - endswith(col, lit) -> endsWith(col, 'lit')
//   - icontains(col, lit) -> positionCaseInsensitive(col, 'lit') > 0
//   - istartswith(col, lit) -> startsWith(lower(col), lower('lit'))
//     (special-cased to length(col) >= 0 for empty pattern to preserve
//     NULL propagation under negation).
//   - iendswith(col, lit) -> endsWith(lower(col), lower('lit'))
//     (same empty-pattern special case as istartswith).
//   - like(col, lit) -> col LIKE 'lit' (no ESCAPE clause; ClickHouse
//     LIKE doesn't accept ESCAPE).
//   - ilike(col, lit) -> col ILIKE 'lit' (no ESCAPE clause).
//
// Both schema and catalog map to currentDatabase() because ClickHouse uses
// "database" terminology where other SQL databases distinguish between
// catalogs and schemas.
//
// The substring-matching overrides exist because ClickHouse doesn't support
// the LIKE ... ESCAPE clause that the default renderer emits. Instead we
// use ClickHouse's first-class case-sensitive substring functions, which
// take literal strings rather than LIKE patterns, so no wildcard escaping
// is required.
func (d *driveri) Renderer() *render.Renderer {
	r := render.NewDefaultRenderer()
	if !d.keepJoinUseNulls {
		r.Render = renderOuterJoinNulls(r.Render)
	}
	r.SelectAliasesFirst = true
	r.QuoteString = quoteString
	r.FunctionNames[ast.FuncNameSchema] = "currentDatabase"
	r.FunctionNames[ast.FuncNameCatalog] = "currentDatabase"
	r.FunctionOverrides[ast.FuncNameContains] = renderFuncContains
	r.FunctionOverrides[ast.FuncNameStartsWith] = renderFuncStartsWith
	r.FunctionOverrides[ast.FuncNameEndsWith] = renderFuncEndsWith
	r.FunctionOverrides[ast.FuncNameIContains] = renderFuncIContains
	r.FunctionOverrides[ast.FuncNameIStartsWith] = renderFuncIStartsWith
	r.FunctionOverrides[ast.FuncNameIEndsWith] = renderFuncIEndsWith
	// FuncNameLike falls through to the default doFuncLike: ClickHouse's
	// LIKE matches the default RenderLikeRaw shape exactly. ILike needs
	// an override because the default emits LOWER(col) LIKE LOWER(pat),
	// whereas ClickHouse supports native ILIKE.
	r.FunctionOverrides[ast.FuncNameILike] = renderFuncILike
	// sum() is harmonized to decimal across drivers (issue #839). ClickHouse
	// already returns sum() over a decimal column as a decimal, but sum() over an
	// integer column as an integer; casting the result to Decimal unifies both as
	// decimal. The cast target is wrapped in Nullable because ClickHouse's
	// Decimal is non-nullable and sum() over a nullable column can yield NULL
	// (e.g. an all-NULL or empty input); casting that NULL to a bare Decimal
	// raises an error. A Nullable(Decimal) result scans as decimal.NullDecimal,
	// so trailing zeros from the fixed scale are trimmed by stringz.FormatDecimal
	// at render time, as on the other result-cast drivers.
	r.FunctionOverrides[ast.FuncNameSum] = render.FuncOverrideCastResult(
		fmt.Sprintf("Nullable(Decimal(%d, %d))", render.AggDecimalPrecision, render.AggDecimalScale),
	)
	r.BitwiseNot = renderBitwiseNot
	return r
}

// RecordMeta implements driver.SQLDriver.
func (d *driveri) RecordMeta(ctx context.Context, colTypes []*sql.ColumnType, _ map[int]kind.Kind) (
	record.Meta, driver.NewRecordFunc, error,
) {
	recMeta, err := recordMetaFromColumnTypes(ctx, colTypes)
	if err != nil {
		return nil, nil, err
	}
	mungeFn := getNewRecordFunc(recMeta)
	return recMeta, mungeFn, nil
}

// Open implements driver.Driver. It opens a connection to the ClickHouse
// source and returns a Grip (database handle) for performing operations.
//
// The connection process:
//  1. Opens a database connection using doOpen
//  2. Performs a ping to verify connectivity
//  3. Returns a grip wrapping the connection
//
// The returned grip should be closed when no longer needed to release
// the database connection.
func (d *driveri) Open(ctx context.Context, src *source.Source, _ driver.AccessMode) (driver.Grip, error) {
	lg.FromContext(ctx).Debug(lgm.OpenSrc, lga.Src, src.Handle)

	_, opts, _, err := connLocation(src)
	if err != nil {
		return nil, err
	}
	drvr := &driveri{log: d.log, scrubber: d.scrubber}
	_, drvr.keepJoinUseNulls = opts.Settings[settingJoinUseNulls]

	db, err := d.doOpen(ctx, src)
	if err != nil {
		return nil, err
	}

	ver, err := driver.OpeningPing(ctx, src, db, d.DBSemver)
	if err != nil {
		return nil, err
	}

	g := &grip{log: d.log, db: db, src: src, drvr: drvr}
	g.semver.Prime(ver)
	return g, nil
}

// connInput returns the location that doOpen passes to clickhouse-go, and the
// options that clickhouse-go reads from it: see connLocation.
func connInput(ctx context.Context, src *source.Source) (string, *chv2.Options, error) {
	log := lg.FromContext(ctx)

	// Apply default port if not specified. This is a fallback for legacy sources
	// that may have been added before ValidateSource applied the default port.
	// Unlike some other database drivers (e.g. pgx for Postgres), clickhouse-go
	// does not apply a default port automatically.
	loc, opts, portAdded, err := connLocation(src)
	if err != nil {
		return "", nil, err
	}

	if portAdded != 0 {
		log.Debug(
			"Applied default ClickHouse port at connection time",
			lga.Src, src.Handle,
			lga.Default, portAdded,
		)
	}

	return loc, opts, nil
}

// registerPasswords adds the passwords in opts, for the server and a proxy, to
// d's scrubber. Arg opts is from src's location.
func (d *driveri) registerPasswords(src *source.Source, opts *chv2.Options) {
	names := []string{string(Type), opts.Auth.Username, opts.Auth.Database}
	if src.Schema != "" {
		// The database in opts is the schema override, not the location's.
		if _, locOpts, _, err := parseLocation(src.Location.Reveal(), ""); err == nil {
			names = append(names, locOpts.Auth.Database)
		}
	}
	for _, addr := range opts.Addr {
		names = append(names, addr)
		if host, _, err := net.SplitHostPort(addr); err == nil {
			names = append(names, host)
		}
	}
	d.scrubber.AddExcept(names, opts.Auth.Password)
	if opts.HTTPProxyURL != nil {
		password, _ := opts.HTTPProxyURL.User.Password()
		d.scrubber.AddExcept(names, password)
	}
}

// doOpen creates the underlying sql.DB connection to ClickHouse.
// It handles default port application and connection pool configuration. If src
// has a schema override, it's the current database of every connection, as on
// Postgres and MySQL. ClickHouse refuses the connection if there's no such
// database.
//
// This is an internal helper used by both Open (for normal connections)
// and other methods that need temporary connections (e.g., Ping, Truncate).
func (d *driveri) doOpen(ctx context.Context, src *source.Source) (*sql.DB, error) {
	ctx = options.NewContext(ctx, src.Options)

	loc, opts, err := connInput(ctx, src)
	if err != nil {
		return nil, err
	}
	d.registerPasswords(src, opts)

	db, err := sql.Open("clickhouse", loc)
	if err != nil {
		return nil, errw(err)
	}

	driver.ConfigureDB(ctx, db, src.Options)

	return db, nil
}

// ValidateSource implements driver.Driver.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	if src.Type() != Type {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}", Type, src.Type())
	}

	// If the location contains a ${scheme:path} secret placeholder, skip
	// the default-port logic: url.Parse can't handle the unresolved
	// placeholder. The same locationWithDefaultPort call runs at Open
	// time on the resolved location, so the default port is still applied.
	//
	// Use Location.Refs rather than a "${"-substring scan: a literal
	// "${" or escaped "$${...}" in src.Location is not actually a
	// placeholder and shouldn't suppress the port-application path. A
	// malformed-placeholder error here surfaces as ValidateSource's
	// error rather than producing a confusing url.Parse failure later.
	refs, err := src.Location.Refs()
	if err != nil {
		return nil, errw(err)
	}
	if len(refs) > 0 {
		return src, nil
	}

	// Apply default port if not specified. Unlike some other database drivers
	// (e.g. pgx for Postgres), clickhouse-go does not apply a default port.
	loc, portAdded, err := locationWithDefaultPort(src.Location.Reveal())
	if err != nil {
		return nil, locationError(src, err)
	}

	if portAdded != 0 {
		d.log.Debug(
			"Applied default ClickHouse port to source location",
			lga.Src, src.Handle,
			lga.Default, portAdded,
		)
		src = src.Clone()
		src.Location = src.Location.WithText(loc)
	}

	return src, nil
}

// Ping implements driver.Driver.
func (d *driveri) Ping(ctx context.Context, src *source.Source, _ driver.AccessMode) error {
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(d.log, lgm.CloseDB, db)

	return errz.Wrapf(db.PingContext(ctx), "ping %s", src.Handle)
}

// DBProperties implements driver.SQLDriver with the non-obsolete session settings.
func (d *driveri) DBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	rows, err := db.QueryContext(ctx, "SELECT name, value, type FROM system.settings WHERE NOT is_obsolete ORDER BY name")
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	props := make(map[string]any)
	for rows.Next() {
		var name, value, typ string
		if err = rows.Scan(&name, &value, &typ); err != nil {
			return nil, errw(err)
		}
		props[name] = convertSetting(typ, value)
		progress.Incr(ctx, 1)
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return props, nil
}

func convertSetting(typ, value string) any {
	// Settings such as format_avro_schema_registry_url can include credentials.
	if dbprops.IsSecretURL(value) {
		return stringz.Redacted
	}
	switch typ {
	case "Bool":
		switch value {
		case "1":
			return true
		case "0":
			return false
		}
	case "Int8", "Int16", "Int32", "Int64", "UInt8", "UInt16", "UInt32", "UInt64", "NonZeroUInt64":
		return dbprops.Integer(value)
	case "Seconds", "Milliseconds":
		if strings.ContainsAny(value, ".eE") {
			return dbprops.Float(value)
		}
		return dbprops.Integer(value)
	case "Float", "Double":
		return dbprops.Float(value)
	}
	return value
}

// Truncate implements driver.Driver. It removes all rows from the specified
// table and returns the number of rows that were deleted.
//
// Note: The second parameter (cascade) is ignored for ClickHouse as it does
// not support cascading truncates in the same way as other databases.
func (d *driveri) Truncate(ctx context.Context, src *source.Source, tbl string, _ bool) (affected int64, err error) {
	db, err := d.doOpen(ctx, src)
	if err != nil {
		return 0, errw(err)
	}
	defer lg.WarnIfCloseError(d.log, lgm.CloseDB, db)

	// Get row count before truncate. If the source sets
	// empty_result_for_aggregation_by_empty_set, the count of an empty table
	// returns no row, which leaves affected at zero.
	affectedQuery := "SELECT COUNT(*) FROM " + enquoteClickHouse(tbl)
	err = db.QueryRowContext(ctx, affectedQuery).Scan(&affected)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, errw(err)
	}

	// ClickHouse uses TRUNCATE TABLE syntax
	truncateQuery := "TRUNCATE TABLE " + enquoteClickHouse(tbl) //nolint:gosec // G202: tbl is backtick-quoted
	_, err = db.ExecContext(ctx, truncateQuery)
	if err != nil {
		return 0, errw(err)
	}

	return affected, nil
}

// CreateSchema implements driver.SQLDriver. It creates a new database in
// ClickHouse.
//
// Note: ClickHouse uses "database" terminology where other SQL databases use
// "schema". This method creates a ClickHouse database using CREATE DATABASE
// IF NOT EXISTS syntax.
func (d *driveri) CreateSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	stmt := "CREATE DATABASE IF NOT EXISTS " + enquoteClickHouse(schemaName)
	_, err := db.ExecContext(ctx, stmt)
	return errw(err)
}

// DropSchema implements driver.SQLDriver. It drops a database from ClickHouse.
//
// This uses DROP DATABASE IF EXISTS syntax, so it will not error if the
// database does not exist.
func (d *driveri) DropSchema(ctx context.Context, db sqlz.DB, schemaName string) error {
	stmt := "DROP DATABASE IF EXISTS " + enquoteClickHouse(schemaName)
	_, err := db.ExecContext(ctx, stmt)
	return errw(err)
}

// CreateTable implements driver.SQLDriver. It creates a new table in ClickHouse
// using the MergeTree engine.
//
// The table is created with:
//   - MergeTree engine (required for most ClickHouse operations)
//   - ORDER BY clause (required by MergeTree) using the primary key column,
//     else the first NOT NULL column, else tuple()
//   - Nullable wrappers for columns where NotNull is false
//
// See buildCreateTableStmt in render.go for the full CREATE TABLE generation.
func (d *driveri) CreateTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error {
	stmt := buildCreateTableStmt(tblDef)
	_, err := db.ExecContext(ctx, stmt)
	return errw(err)
}

// TableExists implements driver.SQLDriver. It checks if a table exists in the
// current database by querying system.tables.
func (d *driveri) TableExists(ctx context.Context, db sqlz.DB, tbl string) (bool, error) {
	return rowExists(ctx, db,
		`SELECT 1 FROM system.tables WHERE name = ? AND database = currentDatabase() LIMIT 1`, tbl)
}

// rowExists reports whether query, which must select a single integer, returns
// a row. The query shouldn't select an aggregate such as COUNT(*): whether that
// returns a row when nothing matches depends on the source's
// empty_result_for_aggregation_by_empty_set setting.
func rowExists(ctx context.Context, db sqlz.DB, query string, args ...any) (bool, error) {
	var n int64
	err := db.QueryRowContext(ctx, query, args...).Scan(&n)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, errw(err)
	}
	return true, nil
}

// CatalogExists implements driver.SQLDriver.
func (d *driveri) CatalogExists(ctx context.Context, db sqlz.DB, catalog string) (bool, error) {
	if catalog == "" {
		return false, nil
	}

	return rowExists(ctx, db, `SELECT 1 FROM system.databases WHERE name = ? LIMIT 1`, catalog)
}

// CurrentCatalog implements driver.SQLDriver.
func (d *driveri) CurrentCatalog(ctx context.Context, db sqlz.DB) (string, error) {
	var catalog string
	const query = `SELECT currentDatabase()`

	if err := db.QueryRowContext(ctx, query).Scan(&catalog); err != nil {
		return "", errw(err)
	}
	return catalog, nil
}

// CurrentSchema implements driver.SQLDriver.
func (d *driveri) CurrentSchema(ctx context.Context, db sqlz.DB) (string, error) {
	var schemaName string
	const query = `SELECT currentDatabase()`

	if err := db.QueryRowContext(ctx, query).Scan(&schemaName); err != nil {
		return "", errw(err)
	}
	return schemaName, nil
}

// ListCatalogs implements driver.SQLDriver. The first element of the returned
// slice is the current catalog (database); the remaining are sorted
// alphabetically.
func (d *driveri) ListCatalogs(ctx context.Context, db sqlz.DB) ([]string, error) {
	catalogs := make([]string, 1, 3)
	if err := db.QueryRowContext(ctx, `SELECT currentDatabase()`).Scan(&catalogs[0]); err != nil {
		return nil, errw(err)
	}

	const query = `SELECT name FROM system.databases WHERE name != currentDatabase() ORDER BY name`

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	for rows.Next() {
		var catalog string
		if err = rows.Scan(&catalog); err != nil {
			return nil, errw(err)
		}
		catalogs = append(catalogs, catalog)
	}

	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	return catalogs, nil
}

// ListSchemaMetadata implements driver.SQLDriver.
func (d *driveri) ListSchemaMetadata(ctx context.Context, db sqlz.DB) ([]*metadata.Schema, error) {
	log := lg.FromContext(ctx)
	const query = `SELECT name FROM system.databases ORDER BY name`

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	var schemas []*metadata.Schema
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return nil, errw(err)
		}

		s := &metadata.Schema{
			Name:    name,
			Catalog: name, // In ClickHouse, catalog and schema are the same (database)
		}
		schemas = append(schemas, s)
	}

	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	return schemas, nil
}

// ListSchemas implements driver.SQLDriver.
func (d *driveri) ListSchemas(ctx context.Context, db sqlz.DB) ([]string, error) {
	log := lg.FromContext(ctx)
	const query = `SELECT name FROM system.databases ORDER BY name`

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	var schemas []string
	for rows.Next() {
		var schemaName string
		if err = rows.Scan(&schemaName); err != nil {
			return nil, errw(err)
		}
		schemas = append(schemas, schemaName)
	}

	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	return schemas, nil
}

// ListTableNames implements driver.SQLDriver. It returns the names of tables
// and/or views in the specified schema (database).
//
// Parameters:
//   - schma: The database name. If empty, uses the current database.
//   - tables: Include regular tables in the result.
//   - views: Include views (View and MaterializedView engines) in the result.
//
// ClickHouse distinguishes tables from views via the engine field in
// system.tables. Views have engine "View" or "MaterializedView"; all other
// engines are considered tables.
func (d *driveri) ListTableNames(ctx context.Context, db sqlz.DB, schma string, tables, views bool) ([]string, error) {
	if !tables && !views {
		return []string{}, nil
	}

	// Build query based on table/view filter
	q := "SELECT name FROM system.tables WHERE database = "
	var args []any
	if schma == "" {
		q += "currentDatabase()"
	} else {
		q += "?"
		args = append(args, schma)
	}

	// ClickHouse uses 'engine' field to distinguish views from tables.
	// Views have engine = 'View' or 'MaterializedView'.
	if tables && !views {
		q += " AND engine NOT IN ('View', 'MaterializedView')"
	} else if views && !tables {
		q += " AND (engine = 'View' OR engine = 'MaterializedView')"
	}
	// If both tables and views are true, no filter needed

	q += " ORDER BY name"

	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, errw(err)
	}

	names, err := sqlz.RowsScanColumn[string](ctx, rows)
	if err != nil {
		return nil, errw(err)
	}

	return names, nil
}

// SchemaExists implements driver.SQLDriver.
func (d *driveri) SchemaExists(ctx context.Context, db sqlz.DB, schma string) (bool, error) {
	if schma == "" {
		return false, nil
	}

	return rowExists(ctx, db, `SELECT 1 FROM system.databases WHERE name = ? LIMIT 1`, schma)
}

// CopyTable implements driver.SQLDriver. It creates a copy of a table,
// optionally including its data.
//
// The process:
//  1. Retrieves the source table's schema (column names and types)
//     via [getTableMetadata], which queries ClickHouse system.columns.
//  2. Creates the destination table with the same column schema by executing
//     a schema-qualified CREATE (MergeTree engine, ORDER BY first NOT NULL
//     column or tuple()) so the table lands in toTable's schema; see #652.
//  3. If copyData is true, copies all rows using INSERT INTO ... SELECT.
//
// Both fromTable and toTable are rendered via [tblfmt], which preserves
// any schema or catalog qualifiers present in the [tablefq.T] arguments.
//
// Return values:
//   - If copyData is false, returns (0, nil) — no rows copied.
//   - If copyData is true, returns ([dialect.RowsAffectedUnsupported], nil)
//     on success because ClickHouse does not report row counts for
//     INSERT ... SELECT operations (RowsAffected() always returns 0).
//     Callers that need the actual count must issue a separate
//     SELECT COUNT(*) query.
//
// Note: The destination table always uses the MergeTree engine with
// the first NOT NULL column as the ORDER BY key. This may differ from
// the source table's engine and ordering configuration.
func (d *driveri) CopyTable(
	ctx context.Context, db sqlz.DB, fromTable, toTable tablefq.T, copyData bool,
) (int64, error) {
	// First, get the schema of the source table.
	srcTbl, err := getTableMetadata(ctx, db, fromTable.Schema, fromTable.Table)
	if err != nil {
		return 0, err
	}

	// Create the destination table with same schema, preserving nullability.
	destTblDef := &schema.Table{
		Name: toTable.Table,
		Cols: make([]*schema.Column, len(srcTbl.Columns)),
	}

	for i, col := range srcTbl.Columns {
		destTblDef.Cols[i] = &schema.Column{
			Name:    col.Name,
			Kind:    col.Kind,
			NotNull: !col.Nullable,
		}
	}

	// Build the CREATE from tblfmt(toTable) so that, when toTable.Schema is set,
	// the table lands in that schema rather than the current database; the
	// INSERT below targets the same name. See issue #652.
	createStmt := buildCreateTableStmtName(tblfmt(toTable), destTblDef)
	if _, err = db.ExecContext(ctx, createStmt); err != nil {
		return 0, errw(err)
	}

	if !copyData {
		return 0, nil
	}

	// Copy data using INSERT INTO ... SELECT.
	//
	// ClickHouse Limitation: ClickHouse does not report row counts for
	// INSERT ... SELECT operations. The RowsAffected() method on sql.Result
	// returns 0 regardless of how many rows were actually copied. This is a
	// fundamental limitation of ClickHouse's protocol, not a driver bug.
	//
	// To handle this, we return dialect.RowsAffectedUnsupported (-1) to signal
	// to callers that the row count is unavailable. Callers (e.g., CLI, tests)
	// should check for this value and either:
	//   - Display an "unavailable" message to users
	//   - Verify success via an explicit row count query if needed
	//
	// See: drivers/clickhouse/README.md "Known Limitations" section.
	query := fmt.Sprintf("INSERT INTO %s SELECT * FROM %s",
		tblfmt(toTable),
		tblfmt(fromTable))

	_, err = db.ExecContext(ctx, query)
	if err != nil {
		return 0, errw(err)
	}

	return dialect.RowsAffectedUnsupported, nil
}

// TableColumnTypes implements driver.SQLDriver.
func (d *driveri) TableColumnTypes(
	ctx context.Context, db sqlz.DB, tblName string, colNames []string,
) ([]*sql.ColumnType, error) {
	const queryTpl = "SELECT %s FROM %s LIMIT 0"

	enquote := d.Dialect().Enquote
	tblNameQuoted := enquote(tblName)

	colsClause := "*"
	if len(colNames) > 0 {
		// ClickHouse identifiers in backtick-quoted form are case-sensitive,
		// so a cross-source `--insert=@dest.tbl` from an UPPERCASE source
		// (e.g. Oracle) would otherwise generate `ACTOR_ID` against a column
		// stored as `actor_id` and fail with code 47. Translate input names
		// back to the destination table's stored case.
		actualColNames, err := getTableColumnNames(ctx, db, tblName)
		if err != nil {
			return nil, err
		}
		colNames, err = driver.ResolveTableColumnsFold(actualColNames, colNames)
		if err != nil {
			return nil, errz.Wrapf(err, "table %q", tblName)
		}

		quotedCols := make([]string, len(colNames))
		for i, col := range colNames {
			quotedCols[i] = enquote(col)
		}
		colsClause = strings.Join(quotedCols, driver.Comma)
	}

	query := fmt.Sprintf(queryTpl, colsClause, tblNameQuoted)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}
	defer lg.WarnIfFuncError(d.log, lgm.CloseDBRows, rows.Close)

	colTypes, err := rows.ColumnTypes()
	if err != nil {
		return nil, errw(err)
	}

	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	return colTypes, nil
}

// PrepareInsertStmt implements driver.SQLDriver. It prepares a batch INSERT
// statement for inserting multiple rows into a table.
//
// The returned StmtExecer handles value transformation (munging) to ensure
// values are in the correct format for ClickHouse, and provides an execution
// function for running the prepared statement.
//
// Parameters:
//   - destTbl: The target table name
//   - destColNames: Columns to insert into
//   - numRows: Number of rows to insert per batch
//
// clickhouse-go prepares the statement through the same batch path as
// NewBatchInsert, so a destination column whose name contains a backslash or
// backtick, or parentheses that clickhouse-go can't parse (see
// parenListBreak), isn't handled here (see batchInsertQuery). The insert can
// fail, or, when clickhouse-go drops a column list it can't parse, put values
// in the wrong columns. sq's inserts into ClickHouse go through
// NewBatchInsert, which handles such names, not this method.
func (d *driveri) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	numRows int,
) (*driver.StmtExecer, error) {
	destColsMeta, err := d.getTableRecordMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	stmt, err := driver.PrepareInsertStmt(ctx, d, db, tablefq.New(destTbl), destColsMeta.Names(), numRows)
	if err != nil {
		return nil, err
	}

	execer := driver.NewStmtExecer(stmt, driver.DefaultInsertMungeFunc(destTbl, destColsMeta, nil), newStmtExecFunc(stmt),
		destColsMeta)
	return execer, nil
}

// PrepareUpdateStmt implements driver.SQLDriver. It prepares an UPDATE statement
// for modifying rows in a table.
//
// Note: ClickHouse does not support standard SQL UPDATE statements. Instead,
// this uses ALTER TABLE ... UPDATE syntax, which is ClickHouse's mechanism for
// row-level updates.
//
// ClickHouse mutations are asynchronous by default: the ALTER TABLE UPDATE
// statement returns immediately, before the data is actually modified. A
// subsequent SELECT may still return stale (pre-mutation) data. To ensure
// the mutation completes before this method returns, the query appends
// SETTINGS mutations_sync = 1, which forces synchronous execution.
//
// Even with mutations_sync = 1, ClickHouse does not report the number of
// rows affected by a mutation. The sql.Result.RowsAffected() value returned
// by the driver is always 0. The returned StmtExecer therefore returns
// [dialect.RowsAffectedUnsupported] (-1) to signal "unknown" rather than
// a misleading 0.
//
// Implementation detail: clickhouse-go v2's PrepareContext() only supports
// INSERT and SELECT statements. It internally classifies every non-SELECT
// statement as INSERT and validates accordingly, rejecting ALTER TABLE
// UPDATE with "invalid INSERT query".
// See https://github.com/ClickHouse/clickhouse-go/issues/1203.
//
// To work around this, PrepareUpdateStmt bypasses PrepareContext()
// entirely: it builds the ALTER TABLE UPDATE query string via
// [buildUpdateStmt], appends "SETTINGS mutations_sync = 1" (so the
// mutation completes synchronously), and wraps a direct ExecContext()
// call in a [driver.StmtExecFunc] closure. A nil stmt is passed to
// [driver.NewStmtExecer]; the StmtExecer.Close() method is nil-safe
// to support this pattern.
//
// The returned [driver.StmtExecer] always reports
// [dialect.RowsAffectedUnsupported] (-1) for affected rows because
// ClickHouse's RowsAffected() returns 0 regardless of how many rows
// were actually modified by a mutation.
//
// Parameters:
//   - destTbl: the target table name.
//   - destColNames: columns to update; must be non-empty (validated
//     by [buildUpdateStmt]).
//   - where: WHERE clause body without the "WHERE" keyword. Pass ""
//     to update all rows.
func (d *driveri) PrepareUpdateStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	where string,
) (*driver.StmtExecer, error) {
	destColsMeta, err := d.getTableRecordMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	query, err := buildUpdateStmt(destTbl, destColNames, where)
	if err != nil {
		return nil, err
	}

	// ClickHouse mutations (ALTER TABLE UPDATE) are asynchronous by default:
	// the statement returns immediately, before the data is actually modified.
	// Without mutations_sync=1, a subsequent SELECT may return stale
	// (pre-mutation) data. Append SETTINGS mutations_sync=1 so the mutation
	// completes synchronously before ExecContext returns.
	query += " SETTINGS mutations_sync = 1"

	// clickhouse-go's PrepareContext only supports INSERT/SELECT,
	// rejecting ALTER TABLE UPDATE with "invalid INSERT query".
	// See https://github.com/ClickHouse/clickhouse-go/issues/1203
	// Bypass PrepareContext and use ExecContext directly.
	execFn := func(ctx context.Context, args ...any) (int64, error) {
		_, err := db.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, errw(err)
		}
		// ClickHouse does not report rows affected for mutations:
		// RowsAffected() always returns 0 regardless of how many rows
		// were actually modified. Return RowsAffectedUnsupported (-1)
		// to signal "unknown" rather than a misleading 0.
		return dialect.RowsAffectedUnsupported, nil
	}

	// Pass nil for stmt because we bypass PrepareContext() (see above).
	// StmtExecer.Close() is nil-safe to support this.
	execer := driver.NewStmtExecer(nil,
		driver.DefaultInsertMungeFunc(destTbl, destColsMeta, nil),
		execFn, destColsMeta)
	return execer, nil
}

// AlterTableAddColumn implements driver.SQLDriver. It adds a new column to an
// existing table using ALTER TABLE ... ADD COLUMN syntax.
//
// The column type is wrapped with Nullable() because sq defaults to nullable
// columns (NotNull is false by default), but ClickHouse columns are
// non-nullable by default. This matches the behavior of buildCreateTableStmt.
func (d *driveri) AlterTableAddColumn(ctx context.Context, db sqlz.DB, tbl, col string, knd kind.Kind) error {
	q := fmt.Sprintf(
		"ALTER TABLE %s ADD COLUMN %s Nullable(%s)",
		enquoteClickHouse(tbl),
		enquoteClickHouse(col),
		dbTypeNameFromKind(knd),
	)

	_, err := db.ExecContext(ctx, q)
	return errw(err)
}

// AlterTableRename implements driver.SQLDriver. It renames a table using
// RENAME TABLE syntax.
func (d *driveri) AlterTableRename(ctx context.Context, db sqlz.DB, tbl, newName string) error {
	q := fmt.Sprintf(
		"RENAME TABLE %s TO %s",
		enquoteClickHouse(tbl),
		enquoteClickHouse(newName),
	)

	_, err := db.ExecContext(ctx, q)
	return errw(err)
}

// AlterTableRenameColumn implements driver.SQLDriver. It renames a column
// using ALTER TABLE ... RENAME COLUMN syntax.
func (d *driveri) AlterTableRenameColumn(ctx context.Context, db sqlz.DB, tbl, col, newName string) error {
	q := fmt.Sprintf(
		"ALTER TABLE %s RENAME COLUMN %s TO %s",
		enquoteClickHouse(tbl),
		enquoteClickHouse(col),
		enquoteClickHouse(newName),
	)

	_, err := db.ExecContext(ctx, q)
	return errw(err)
}

// DropTable implements driver.SQLDriver. It drops a table from the
// database using ClickHouse's DROP TABLE statement.
//
// The table reference is rendered via [tblfmt], which preserves any
// schema or catalog qualifiers present in the [tablefq.T] argument.
// For example, a tablefq.T with Schema="mydb" and Table="actors"
// produces DROP TABLE `mydb`.`actors`.
//
// If ifExists is true, the statement uses DROP TABLE IF EXISTS so
// that dropping a non-existent table does not return an error. This
// is used by cleanup paths (e.g. deferred drops in tests) where the
// table may or may not exist.
func (d *driveri) DropTable(ctx context.Context, db sqlz.DB, tbl tablefq.T, ifExists bool) error {
	var stmt string
	if ifExists {
		stmt = "DROP TABLE IF EXISTS " + tblfmt(tbl)
	} else {
		stmt = "DROP TABLE " + tblfmt(tbl)
	}

	_, err := db.ExecContext(ctx, stmt)
	return errw(err)
}

// AlterTableColumnKinds implements driver.SQLDriver. It changes the types of
// the specified columns using ALTER TABLE ... MODIFY COLUMN.
func (d *driveri) AlterTableColumnKinds(ctx context.Context,
	db sqlz.DB, tbl string, colNames []string, kinds []kind.Kind,
) error {
	if len(colNames) != len(kinds) {
		return errz.Errorf(
			"clickhouse: alter table column kinds: mismatched count"+
				" of columns (%d) and kinds (%d)",
			len(colNames), len(kinds),
		)
	}

	for i, col := range colNames {
		q := fmt.Sprintf(
			"ALTER TABLE %s MODIFY COLUMN %s Nullable(%s)",
			enquoteClickHouse(tbl),
			enquoteClickHouse(col),
			dbTypeNameFromKind(kinds[i]),
		)

		if _, err := db.ExecContext(ctx, q); err != nil {
			return errw(err)
		}
	}

	return nil
}

// getTableRecordMeta returns record metadata for specified columns in a table.
// It queries the table with LIMIT 0 to get column type information, then
// builds record.Meta with appropriate scan types for each column.
//
// This is used by PrepareInsertStmt and PrepareUpdateStmt to determine
// how values should be transformed before being passed to ClickHouse.
func (d *driveri) getTableRecordMeta(ctx context.Context, db sqlz.DB, tblName string,
	colNames []string,
) (record.Meta, error) {
	colTypes, err := d.TableColumnTypes(ctx, db, tblName, colNames)
	if err != nil {
		return nil, err
	}

	return recordMetaFromColumnTypes(ctx, colTypes)
}

// newStmtExecFunc returns a StmtExecFunc for executing prepared statements.
// The returned function executes the statement with the given arguments and
// returns [dialect.RowsAffectedUnsupported] because ClickHouse does not
// reliably report rows affected for INSERT operations.
//
// This is used as part of the StmtExecer returned by PrepareInsertStmt
// to provide the actual execution logic.
func newStmtExecFunc(stmt *sql.Stmt) driver.StmtExecFunc {
	return func(ctx context.Context, args ...any) (int64, error) {
		_, err := stmt.ExecContext(ctx, args...)
		if err != nil {
			return 0, errw(err)
		}

		return dialect.RowsAffectedUnsupported, nil
	}
}

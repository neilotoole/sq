package databricks

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	dbsqlerr "github.com/databricks/databricks-sql-go/v2/errors"
	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
)

// destCol is a column of a destination table, from DESCRIBE TABLE.
type destCol struct {
	// Name is the column's name, in the case that the table stores it.
	Name string

	// FullType is the column's type as DESCRIBE TABLE reports it, such as
	// "decimal(5,2)" or "array<int>".
	FullType string

	// Kind is the kind of FullType.
	Kind kind.Kind

	// Nullable reports whether the column is nullable. It's meaningful only
	// if HasNullable is true.
	Nullable bool

	// HasNullable is true if the column's nullability is known.
	HasNullable bool

	// Precision and Scale are a DECIMAL column's precision and scale.
	Precision, Scale int
}

// newDestCol returns the destCol for column name of type fullType, as
// DESCRIBE TABLE reports it. Its nullability is unknown.
func newDestCol(ctx context.Context, name, fullType string) destCol {
	col := destCol{Name: name, FullType: fullType, Kind: kindFromDBTypeName(ctx, name, fullType)}
	if col.Kind == kind.Decimal {
		col.Precision, col.Scale = decimalSize(fullType)
	}
	return col
}

// baseTypeName returns the base type of the Databricks type dbTypeName, in
// upper case and without type parameters, type arguments or collation. For
// example, it returns "DECIMAL" for "decimal(5,2)", "ARRAY" for
// "array<int>", and "STRING" for "string collate UTF8_LCASE".
func baseTypeName(dbTypeName string) string {
	base := strings.ToUpper(strings.TrimSpace(dbTypeName))
	if i := strings.IndexAny(base, "(<"); i >= 0 {
		base = strings.TrimSpace(base[:i])
	}
	return stripCollation(base)
}

// decimalSize returns the precision and scale of the DECIMAL type
// fullType, such as "decimal(5,2)". Omitted, the precision is 10 and the
// scale is 0, as in Databricks.
func decimalSize(fullType string) (precision, scale int) {
	precision, scale = 10, 0
	_, params, ok := strings.Cut(fullType, "(")
	if !ok {
		return precision, scale
	}
	params, _, _ = strings.Cut(params, ")")
	p, s, hasScale := strings.Cut(params, ",")
	if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil {
		precision = n
	}
	if hasScale {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			scale = n
		}
	}
	return precision, scale
}

// destColumns returns the columns of the table tbl of the current schema,
// in order, and whether tbl is a Delta table. The types come from DESCRIBE
// TABLE, which works in every catalog. The nullability and the table's
// format come from DESCRIBE TABLE EXTENDED ... AS JSON: if that fails, other
// than for ctx being done, or its output can't be parsed, the nullability
// is unknown and the table isn't known to be Delta. The server enforces NOT
// NULL anyway.
func destColumns(ctx context.Context, db sqlz.DB, tbl string) (cols []destCol, delta bool, err error) {
	tblQuoted := stringz.BacktickQuote(tbl)
	pairs, err := queryPairs(ctx, db, "DESCRIBE TABLE "+tblQuoted)
	if err != nil {
		return nil, false, err
	}
	cols = destColsFromDescribe(ctx, pairs)
	if len(cols) == 0 {
		return nil, false, errz.Errorf("databricks: table {%s} has no columns", tbl)
	}

	log := lg.FromContext(ctx)
	js, err := queryString(ctx, db, "DESCRIBE TABLE EXTENDED "+tblQuoted+" AS JSON")
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, errz.Err(ctxErr)
		}
		log.Debug("Databricks: destination column nullability unknown", lga.Table, tbl, lga.Err, err)
		return cols, false, nil
	}
	nullable, provider, err := parseDescribeJSON(js)
	if err != nil {
		log.Warn("Databricks: destination column nullability unknown", lga.Table, tbl, lga.Err, err)
		return cols, false, nil
	}
	for i := range cols {
		if n, ok := nullable[cols[i].Name]; ok {
			cols[i].Nullable, cols[i].HasNullable = n, true
		}
	}
	return cols, strings.EqualFold(provider, "delta"), nil
}

// destColsFromDescribe returns the columns that the DESCRIBE TABLE result
// pairs (column name and type) lists. The column rows end at the first
// empty name, or name that starts with "#", which starts a section such as
// "# Partition Information".
func destColsFromDescribe(ctx context.Context, pairs [][2]string) []destCol {
	var cols []destCol
	for _, pair := range pairs {
		name := pair[0]
		if name == "" || strings.HasPrefix(name, "#") {
			break
		}
		cols = append(cols, newDestCol(ctx, name, pair[1]))
	}
	return cols
}

// parseDescribeJSON returns the nullability of each top-level column, by
// name, and the table's provider (its format, such as "delta"), from the
// output js of DESCRIBE TABLE EXTENDED ... AS JSON. A column without a
// nullable field is omitted. The provider is empty if js has none, as for a
// view.
func parseDescribeJSON(js string) (nullable map[string]bool, provider string, err error) {
	type column struct {
		Nullable *bool  `json:"nullable"`
		Name     string `json:"name"`
	}
	var doc struct {
		Provider string   `json:"provider"`
		Columns  []column `json:"columns"`
	}
	if err = json.Unmarshal([]byte(js), &doc); err != nil {
		return nil, "", errz.Wrap(err, "databricks: parse DESCRIBE TABLE AS JSON")
	}

	nullable = make(map[string]bool, len(doc.Columns))
	for _, col := range doc.Columns {
		if col.Nullable != nil {
			nullable[col.Name] = *col.Nullable
		}
	}
	return nullable, doc.Provider, nil
}

// selectDestCols returns the columns of all named by names, in the order of
// names. Names are matched case-insensitively (see
// driver.ResolveTableColumnsFold).
func selectDestCols(all []destCol, names []string) ([]destCol, error) {
	actual := make([]string, len(all))
	byName := make(map[string]destCol, len(all))
	for i, col := range all {
		actual[i] = col.Name
		byName[col.Name] = col
	}

	resolved, err := driver.ResolveTableColumnsFold(actual, names)
	if err != nil {
		return nil, err
	}
	cols := make([]destCol, len(resolved))
	for i, name := range resolved {
		cols[i] = byName[name]
	}
	return cols, nil
}

// destMeta returns the record.Meta of cols.
func destMeta(cols []destCol) record.Meta {
	meta := make(record.Meta, len(cols))
	for i, col := range cols {
		ctd := &record.ColumnTypeData{
			Name:             col.Name,
			DatabaseTypeName: baseTypeName(col.FullType),
			Kind:             col.Kind,
			Nullable:         col.Nullable,
			HasNullable:      col.HasNullable,
		}
		if col.Kind == kind.Decimal {
			ctd.Precision, ctd.Scale, ctd.HasPrecisionScale = int64(col.Precision), int64(col.Scale), true
		}
		setScanType(ctd, col.Kind)
		meta[i] = record.NewFieldMeta(ctd, col.Name)
	}
	return meta
}

// bindError is an error from sq's own binding of values to a statement,
// before the statement is submitted. None of the statement's rows are
// written. The error never includes a value.
type bindError struct {
	msg string
}

// Error implements error.
func (e *bindError) Error() string { return e.msg }

// newBindError returns a bindError for column col of type typ, with the
// problem problem.
func newBindError(col, typ, problem string) error {
	return errz.Err(&bindError{msg: fmt.Sprintf("databricks: column {%s} of type {%s}: %s", col, typ, problem)})
}

// isBindError reports whether err's chain has a bindError.
func isBindError(err error) bool {
	var be *bindError
	return errors.As(err, &be)
}

// colBind is how a value is bound for a destination column: the column's
// placeholder in the statement, and the conversion of the value.
type colBind struct {
	// conv converts a non-nil value for the placeholder. If nil, the value
	// is bound as is.
	conv func(any) (any, error)

	// size returns the length of a non-nil value as sent, after conv. If
	// nil, it is wireLen.
	size func(any) int64

	// placeholder is the column's placeholder, such as "?" or
	// "CAST(? AS DATE)".
	placeholder string
}

// convert returns v converted for b. A nil v is always nil, which is NULL.
func (b colBind) convert(v any) (any, error) {
	if v == nil || b.conv == nil {
		return v, nil
	}
	return b.conv(v)
}

// bindPlan is the colBind of each destination column of a statement, in
// order. See planFor.
type bindPlan []colBind

// convert returns vals, which holds one or more rows of values for the
// plan's columns, converted per the plan. vals isn't modified.
func (p bindPlan) convert(vals []any) ([]any, error) {
	if len(p) == 0 || len(vals)%len(p) != 0 {
		return nil, errz.Err(&bindError{msg: fmt.Sprintf(
			"databricks: %d values don't fill rows of %d columns", len(vals), len(p),
		)})
	}

	out := make([]any, len(vals))
	for i, v := range vals {
		var err error
		if out[i], err = p[i%len(p)].convert(v); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// convertSet returns vals, which holds the values of an UPDATE's SET
// clause, one per the plan's columns, followed by its WHERE clause's args,
// with the SET values converted per the plan. vals isn't modified.
func (p bindPlan) convertSet(vals []any) ([]any, error) {
	if len(vals) < len(p) {
		return nil, errz.Err(&bindError{msg: fmt.Sprintf(
			"databricks: %d values for %d columns", len(vals), len(p),
		)})
	}

	out := make([]any, len(vals))
	copy(out, vals)
	for i, b := range p {
		var err error
		if out[i], err = b.convert(out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// planFor returns the bind plan for cols, from each column's native type, so
// that a value arrives unchanged. Writes to ARRAY, MAP, STRUCT, VARIANT,
// GEOMETRY and GEOGRAPHY columns are refused, with a bindError naming the
// column and type.
func planFor(cols []destCol) (bindPlan, error) {
	plan := make(bindPlan, len(cols))
	for i, col := range cols {
		b, err := bindFor(col)
		if err != nil {
			return nil, err
		}
		plan[i] = b
	}
	return plan, nil
}

// bindFor returns the colBind for col.
//
//   - BINARY: unhex(?), with the value as hex.
//   - TIMESTAMP_NTZ: CAST(? AS TIMESTAMP_NTZ), with a time.Time as an
//     offset-free string of its own wall clock.
//   - TIMESTAMP: ?, with a time.Time in UTC.
//   - DATE: CAST(? AS DATE), with a time.Time as its own date.
//   - TIME(p): CAST(? AS TIME(p)), with a time.Time as its own time of day,
//     to the microsecond, which the server truncates to p digits.
//   - DECIMAL(p,s): CAST(? AS DECIMAL(p,s)), with a number as its exact
//     string, checked to fit.
//   - Other numeric types and BOOLEAN: CAST(? AS type), with the value as is.
//   - STRING, VARCHAR and CHAR: ?, with a []byte as its string, and a
//     time.Time as UTC RFC 3339 text with fractional seconds, so that the
//     text doesn't depend on the session time zone.
//
// A string for a DATE, TIME or timestamp column goes as is, for the server to
// parse. A type not listed, such as one the driver doesn't know, gets ?,
// with the value as is.
// See the [Databricks type rules] for how the server coerces values.
//
// [Databricks type rules]: https://docs.databricks.com/aws/en/sql/language-manual/sql-ref-datatype-rules
func bindFor(col destCol) (colBind, error) {
	base := baseTypeName(col.FullType)
	switch base {
	case "BINARY":
		return colBind{placeholder: "unhex(?)", conv: binaryConv(col.Name, base), size: binarySize}, nil
	case "TIMESTAMP_NTZ":
		return colBind{placeholder: "CAST(? AS TIMESTAMP_NTZ)", conv: ntzConv, size: ntzSize}, nil
	case "TIMESTAMP", "TIMESTAMP_LTZ":
		return colBind{placeholder: "?", conv: timestampConv, size: timestampSize}, nil
	case "DATE":
		return colBind{placeholder: "CAST(? AS DATE)", conv: dateConv, size: dateSize}, nil
	case "TIME":
		return colBind{placeholder: "CAST(? AS " + timeType(col.FullType) + ")", conv: timeConv, size: timeSize}, nil
	case "DECIMAL", "DEC", "NUMERIC":
		typ := fmt.Sprintf("DECIMAL(%d,%d)", col.Precision, col.Scale)
		return colBind{
			placeholder: "CAST(? AS " + typ + ")",
			conv:        decimalConv(col.Name, typ, col.Precision, col.Scale),
		}, nil
	case "ARRAY", "MAP", "STRUCT", "VARIANT":
		return colBind{}, newBindError(col.Name, base,
			"writing to ARRAY, MAP, STRUCT and VARIANT columns isn't supported")
	case "GEOMETRY", "GEOGRAPHY":
		// Databricks has no cast from text to a geospatial type.
		return colBind{}, newBindError(col.Name, base,
			"writing to GEOMETRY and GEOGRAPHY columns isn't supported")
	case "TINYINT", "BYTE", "SMALLINT", "SHORT", "INT", "INTEGER", "BIGINT", "LONG",
		"FLOAT", "REAL", "DOUBLE", "BOOLEAN":
		return colBind{placeholder: "CAST(? AS " + base + ")"}, nil
	case "STRING", "VARCHAR", "CHAR":
		return colBind{placeholder: "?", conv: stringConv, size: stringSize}, nil
	default:
		return colBind{placeholder: "?"}, nil
	}
}

// binaryConv returns the conversion for BINARY column col of type typ: a
// []byte or string as hex, for unhex. Any other value is an error.
func binaryConv(col, typ string) func(any) (any, error) {
	return func(v any) (any, error) {
		switch v := v.(type) {
		case []byte:
			return hex.EncodeToString(v), nil
		case string:
			return hex.EncodeToString([]byte(v)), nil
		default:
			return nil, newBindError(col, typ, fmt.Sprintf("can't write a value of type {%T}", v))
		}
	}
}

// ntzLayout is the layout of a TIMESTAMP_NTZ value: no offset, and
// microsecond precision, Databricks' own.
const ntzLayout = "2006-01-02 15:04:05.999999"

// ntzConv formats a time.Time from its own wall clock, without an offset. It
// truncates to microseconds client-side, while TIMESTAMP (timestampConv)
// leaves sub-microsecond precision to the server.
func ntzConv(v any) (any, error) {
	if t, ok := v.(time.Time); ok {
		return t.Format(ntzLayout), nil
	}
	return v, nil
}

// timestampConv returns a time.Time in UTC. The instant is unchanged.
func timestampConv(v any) (any, error) {
	if t, ok := v.(time.Time); ok {
		return t.UTC(), nil
	}
	return v, nil
}

// dateConv formats a time.Time as its own date.
func dateConv(v any) (any, error) {
	if t, ok := v.(time.Time); ok {
		return t.Format(time.DateOnly), nil
	}
	return v, nil
}

// timeLayout is the layout of a TIME value: Databricks' TIME holds
// microseconds.
const timeLayout = "15:04:05.999999"

// timePrecisionRe matches the precision of a TIME type, such as "time(3)".
var timePrecisionRe = regexp.MustCompile(`(?i)^\s*time\s*\(\s*([0-9])\s*\)`)

// timeType returns the TIME type, with its precision if fullType has one,
// such as "TIME(3)" for "time(3)", and "TIME" for "time".
func timeType(fullType string) string {
	if m := timePrecisionRe.FindStringSubmatch(fullType); m != nil {
		return "TIME(" + m[1] + ")"
	}
	return "TIME"
}

// timeConv formats a time.Time as its own time of day, truncated to
// microseconds.
func timeConv(v any) (any, error) {
	if t, ok := v.(time.Time); ok {
		return t.Format(timeLayout), nil
	}
	return v, nil
}

// stringConv returns a []byte as its string, and a time.Time as UTC RFC 3339
// text with fractional seconds (time.RFC3339Nano).
func stringConv(v any) (any, error) {
	switch v := v.(type) {
	case []byte:
		return string(v), nil
	case time.Time:
		return v.UTC().Format(time.RFC3339Nano), nil
	default:
		return v, nil
	}
}

// decimalConv returns the conversion for DECIMAL column col of type typ,
// with precision and scale: a number as its exact string, checked to fit
// typ. A string that isn't a number goes as is, for the server's CAST, which
// rejects it, or gives NULL if ansi_mode is off.
func decimalConv(col, typ string, precision, scale int) func(any) (any, error) {
	return func(v any) (any, error) {
		var (
			d   decimal.Decimal
			out string
		)
		switch v := v.(type) {
		case decimal.Decimal:
			d, out = v, v.String()
		case int64:
			d, out = decimal.NewFromInt(v), strconv.FormatInt(v, 10)
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, newBindError(col, typ, "value isn't a finite number")
			}
			out = strconv.FormatFloat(v, 'f', -1, 64)
			var err error
			if d, err = decimal.NewFromString(out); err != nil {
				return nil, newBindError(col, typ, "value isn't a decimal")
			}
		case string:
			parsed, err := decimal.NewFromString(strings.TrimSpace(v))
			if err != nil {
				return v, nil //nolint:nilerr // The server's CAST handles it.
			}
			d, out = parsed, v
		default:
			return v, nil
		}

		if !decimalFits(d, precision, scale) {
			return nil, newBindError(col, typ, "value doesn't fit")
		}
		return out, nil
	}
}

// decimalFits reports whether d, rounded half up to scale, as Databricks'
// CAST rounds it, fits DECIMAL(precision,scale): that is, whether its
// integer part has at most precision-scale digits. Databricks allows scales
// from 0 to 38.
func decimalFits(d decimal.Decimal, precision, scale int) bool {
	if scale < 0 || scale > 38 {
		return false
	}
	intPart := d.Round(int32(scale)).Abs().Truncate(0)
	digits := 0
	if !intPart.IsZero() {
		digits = len(intPart.BigInt().String())
	}
	return digits <= precision-scale
}

// wireLen returns the length of non-nil v as databricks-sql-go sends a
// parameter's value: a string or []byte as is, a time.Time in RFC 3339 with
// nanoseconds, a number in decimal without an exponent, and anything else
// as fmt formats it. A pointer counts as the value it points to.
func wireLen(v any) int64 {
	var buf [64]byte
	switch v := v.(type) {
	case string:
		return int64(len(v))
	case []byte:
		return int64(len(v))
	case bool:
		return int64(len(strconv.AppendBool(buf[:0], v)))
	case int64:
		return int64(len(strconv.AppendInt(buf[:0], v, 10)))
	case int:
		return int64(len(strconv.AppendInt(buf[:0], int64(v), 10)))
	case float64:
		return int64(len(strconv.AppendFloat(buf[:0], v, 'f', -1, 64)))
	case float32:
		// It arrives at databricks-sql-go widened to float64.
		return int64(len(strconv.AppendFloat(buf[:0], float64(v), 'f', -1, 64)))
	case time.Time:
		return int64(len(v.AppendFormat(buf[:0], time.RFC3339Nano)))
	case decimal.Decimal:
		return int64(len(v.String()))
	}

	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return 0
		}
		return wireLen(rv.Elem().Interface())
	}
	return int64(len(fmt.Sprintf("%v", v)))
}

// binarySize is the size of a value for a BINARY column: twice the length
// of a []byte or string, sent as hex.
func binarySize(v any) int64 {
	switch v := v.(type) {
	case []byte:
		return 2 * int64(len(v))
	case string:
		return 2 * int64(len(v))
	default:
		return wireLen(v)
	}
}

// stringSize is the size of a value for a STRING, VARCHAR or CHAR column.
// See stringConv.
func stringSize(v any) int64 {
	if t, ok := v.(time.Time); ok {
		return wireLen(t.UTC())
	}
	return wireLen(v)
}

// ntzSize is the size of a value for a TIMESTAMP_NTZ column. See ntzConv.
func ntzSize(v any) int64 {
	if t, ok := v.(time.Time); ok {
		var buf [64]byte
		return int64(len(t.AppendFormat(buf[:0], ntzLayout)))
	}
	return wireLen(v)
}

// timestampSize is the size of a value for a TIMESTAMP column. See
// timestampConv.
func timestampSize(v any) int64 {
	if t, ok := v.(time.Time); ok {
		return wireLen(t.UTC())
	}
	return wireLen(v)
}

// dateSize is the size of a value for a DATE column. See dateConv.
func dateSize(v any) int64 {
	if t, ok := v.(time.Time); ok {
		var buf [32]byte
		return int64(len(t.AppendFormat(buf[:0], time.DateOnly)))
	}
	return wireLen(v)
}

// timeSize is the size of a value for a TIME column. See timeConv.
func timeSize(v any) int64 {
	if t, ok := v.(time.Time); ok {
		var buf [32]byte
		return int64(len(t.AppendFormat(buf[:0], timeLayout)))
	}
	return wireLen(v)
}

// placeholderRow returns the parenthesized placeholders of plan, such as
// "(CAST(? AS INT), ?)".
func placeholderRow(plan bindPlan) string {
	phs := make([]string, len(plan))
	for i, b := range plan {
		phs[i] = b.placeholder
	}
	return "(" + strings.Join(phs, driver.Comma) + ")"
}

// quotedColNames returns the names of cols, backtick-quoted.
func quotedColNames(cols []destCol) []string {
	names := make([]string, len(cols))
	for i, col := range cols {
		names[i] = stringz.BacktickQuote(col.Name)
	}
	return names
}

// insertSQL returns the INSERT statement for numRows rows of values for cols
// of tbl, with the placeholders of plan.
func insertSQL(tbl string, cols []destCol, plan bindPlan, numRows int) string {
	rows := make([]string, numRows)
	row := placeholderRow(plan)
	for i := range rows {
		rows[i] = row
	}
	return "INSERT INTO " + stringz.BacktickQuote(tbl) + " (" + strings.Join(quotedColNames(cols), driver.Comma) +
		") VALUES " + strings.Join(rows, driver.Comma)
}

// updateSQL returns the UPDATE statement that sets cols of tbl, with the
// placeholders of plan, where where, if not empty.
func updateSQL(tbl string, cols []destCol, plan bindPlan, where string) string {
	names := quotedColNames(cols)
	sets := make([]string, len(cols))
	for i := range cols {
		sets[i] = names[i] + " = " + plan[i].placeholder
	}
	query := "UPDATE " + stringz.BacktickQuote(tbl) + " SET " + strings.Join(sets, driver.Comma)
	if where != "" {
		query += " WHERE " + where
	}
	return query
}

// prepareCols returns the columns of tbl named by colNames, and their bind
// plan.
func prepareCols(ctx context.Context, db sqlz.DB, tbl string, colNames []string) ([]destCol, bindPlan, error) {
	if len(colNames) == 0 {
		return nil, nil, errz.Errorf("databricks: table {%s}: no columns to write", tbl)
	}
	all, _, err := destColumns(ctx, db, tbl)
	if err != nil {
		return nil, nil, err
	}
	return resolveCols(all, colNames)
}

// resolveCols returns the columns of all named by colNames, and their bind
// plan.
func resolveCols(all []destCol, colNames []string) ([]destCol, bindPlan, error) {
	cols, err := selectDestCols(all, colNames)
	if err != nil {
		return nil, nil, err
	}
	plan, err := planFor(cols)
	if err != nil {
		return nil, nil, err
	}
	return cols, plan, nil
}

// maxBatchParamBytes is the budget for the parameters of one statement,
// with headroom under the server's cap on their combined size, 1,048,576
// characters.
const maxBatchParamBytes = 1_000_000

// paramTypeOverhead is the size counted for each parameter on top of its
// value's length. The server counts the parameter's type name too, such as
// "STRING", or "VOID" for NULL. It covers the longest name that
// databricks-sql-go sends, "INTERVAL MONTH".
const paramTypeOverhead = 16

// batchDriver is the driver.SQLDriver that one batch insert into a single
// table uses. The batch inserter prepares a statement per batch row count
// (the full batch, and shorter batches split by parameter size or left
// over), and batchDriver describes the table once for all of them, instead
// of once per statement. It lives for a single insert, never longer: the
// table can change between commands. It implements driver.BatchByteLimiter.
type batchDriver struct {
	*driveri

	// all holds the columns of the destination table, once loaded. It is set
	// only on success.
	all []destCol

	// plan is the bind plan of the insert's columns, from the first
	// successful resolution in PrepareInsertStmt. The batch inserter's
	// first PrepareInsertStmt call returns before its goroutine starts, and
	// later calls don't set plan, so ParamSize reads it without a lock.
	plan bindPlan

	// delta is true if the destination table is known to be a Delta table.
	// It is set with all, and so, like plan, before the batch inserter's
	// goroutine starts.
	delta bool
}

// ExecErrClassifier implements driver.ExecErrClassifierProvider. It is the
// driver's classifyExecErr, except that a failed statement is rejected only
// if the destination is a Delta table, whose failed write commits nothing.
// For any other table, or one whose format is unknown, it is unconfirmed.
func (b *batchDriver) ExecErrClassifier() driver.ExecErrClassifier {
	return func(err error, submitted bool) driver.ExecErrClass {
		class := classifyExecErr(err, submitted)
		if class == driver.ExecErrRejected && !b.delta {
			return driver.ExecErrUnconfirmed
		}
		return class
	}
}

// MaxBatchParamBytes implements driver.BatchByteLimiter.
func (b *batchDriver) MaxBatchParamBytes() int64 {
	return maxBatchParamBytes
}

// ParamSize implements driver.BatchByteLimiter. It is the length of v as
// sent for column colIdx, after the bind plan's conversion (wireLen for a
// column beyond the plan), plus paramTypeOverhead. The plan's conversions
// pass a pointer through as is (BINARY's refuses it), and databricks-sql-go
// sends the value it points to, so a pointer counts wireLen of that value
// (0 for a nil pointer), plus paramTypeOverhead. A nil v counts
// paramTypeOverhead only.
func (b *batchDriver) ParamSize(colIdx int, v any) int64 {
	if v == nil {
		return paramTypeOverhead
	}
	if reflect.ValueOf(v).Kind() == reflect.Pointer {
		return wireLen(v) + paramTypeOverhead
	}

	size := wireLen
	if colIdx >= 0 && colIdx < len(b.plan) && b.plan[colIdx].size != nil {
		size = b.plan[colIdx].size
	}
	return size(v) + paramTypeOverhead
}

// PrepareInsertStmt implements driver.SQLDriver. It describes destTbl on its
// first call only.
func (b *batchDriver) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	numRows int,
) (*driver.StmtExecer, error) {
	if numRows <= 0 {
		return nil, errz.Errorf("databricks: numRows must be a positive integer but got %d", numRows)
	}
	if len(destColNames) == 0 {
		return nil, errz.Errorf("databricks: table {%s}: no columns to write", destTbl)
	}
	if b.all == nil {
		all, delta, err := destColumns(ctx, db, destTbl)
		if err != nil {
			return nil, err
		}
		b.all, b.delta = all, delta
	}
	cols, plan, err := resolveCols(b.all, destColNames)
	if err != nil {
		return nil, err
	}
	if b.plan == nil {
		b.plan = plan
	}
	return b.prepareInsert(ctx, db, destTbl, cols, plan, numRows)
}

// newStmtExecFunc returns a StmtExecFunc that converts its args with conv,
// and then executes stmt with them. A conversion failure is a bindError,
// returned before stmt executes.
func newStmtExecFunc(stmt *sql.Stmt, conv func([]any) ([]any, error)) driver.StmtExecFunc {
	return func(ctx context.Context, args ...any) (int64, error) {
		vals, err := conv(args)
		if err != nil {
			return 0, err
		}
		res, err := stmt.ExecContext(ctx, vals...)
		if err != nil {
			return 0, errw(err)
		}
		affected, err := res.RowsAffected()
		return affected, errw(err)
	}
}

// mungeFunc returns the InsertMungeFunc for destMeta, the columns of
// destTbl. It is driver.DefaultInsertMungeFunc without the zero value for
// NULL: it checks the record's length, and sets an empty string for a column
// whose kind is neither kind.Text nor kind.Bytes to nil (as CSV represents
// NULL), but a nil value stays nil, even for a NOT NULL column, whose NOT
// NULL violation is the server's error. An empty string for a BINARY column
// is written as empty bytes.
func mungeFunc(destTbl string, destMeta record.Meta) driver.InsertMungeFunc {
	return func(rec record.Record) error {
		if len(rec) != len(destMeta) {
			return errz.Errorf("insert record has %d vals but dest table %s has %d cols (%s)",
				len(rec), destTbl, len(destMeta), strings.Join(destMeta.Names(), driver.Comma))
		}

		for i := range rec {
			if k := destMeta[i].Kind(); k == kind.Text || k == kind.Bytes {
				continue
			}
			switch val := rec[i].(type) {
			case string:
				if val == "" {
					rec[i] = nil
				}
			case *string:
				if val != nil && *val == "" {
					rec[i] = nil
				}
			}
		}
		return nil
	}
}

// failedStateText is in the text of a databricks-sql-go execution error for
// a statement that ended in the server's ERROR_STATE.
var failedStateText = dbsqlerr.ErrUnexpectedOperationState("ERROR_STATE")

// classifyExecErr is the driver's driver.ExecErrClassifier. A failure before
// submission, or sq's own bindError (from the exec func's value conversion,
// which runs before the statement executes), is driver.ExecErrLocal. A
// statement that the server failed, which databricks-sql-go reports as an
// execution error with a SQLSTATE for a statement in the ERROR_STATE, is
// driver.ExecErrRejected. Any other failure, including a cancellation, is
// driver.ExecErrUnconfirmed. A batch insert narrows it (see
// batchDriver.ExecErrClassifier): a failed write commits nothing only on a
// Delta table.
func classifyExecErr(err error, submitted bool) driver.ExecErrClass {
	if !submitted || isBindError(err) {
		return driver.ExecErrLocal
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return driver.ExecErrUnconfirmed
	}

	var execErr dbsqlerr.DBExecutionError
	if errors.As(err, &execErr) && execErr.SqlState() != "" && strings.Contains(execErr.Error(), failedStateText) {
		return driver.ExecErrRejected
	}
	return driver.ExecErrUnconfirmed
}

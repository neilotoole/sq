package bigquery

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"cloud.google.com/go/bigquery"
	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
)

// destColNames returns the names under which a new table stores columns called
// names. Each character that BigQuery rejects becomes an underscore. If two
// names then clash, ignoring case as BigQuery does, one gets a suffix, such as
// "_1". A name that needs no change is the last to get one.
func destColNames(names []string) []string {
	stored := make([]string, len(names))
	used := make([]string, 0, len(names))
	isUsed := func(name string) bool {
		return slices.ContainsFunc(used, func(s string) bool { return strings.EqualFold(s, name) })
	}

	var changed []int // The indexes of the names that can't be stored as they are.
	for i, name := range names {
		if cleanColName(name) != name || isUsed(name) {
			changed = append(changed, i)
			continue
		}
		stored[i] = name
		used = append(used, name)
	}

	for _, i := range changed {
		base := cleanColName(names[i])
		name := base
		for n := 1; isUsed(name); n++ {
			name = base + "_" + strconv.Itoa(n)
		}
		stored[i] = name
		used = append(used, name)
	}
	return stored
}

// cleanColName returns name with an underscore for each character that BigQuery
// rejects in a column's name, and for each of nameMarker, if name starts with
// that.
func cleanColName(name string) string {
	if name == "" {
		return "_"
	}
	if rest, ok := strings.CutPrefix(name, nameMarker); ok {
		name = "__" + rest
	}
	return strings.Map(func(r rune) rune {
		if legalNameRune(r) {
			return r
		}
		return '_'
	}, name)
}

// resolveDestCols returns the column of schema that each of names is written
// to. A column's position doesn't matter. It's an error if a name matches no
// column or several, or if two names match the same column.
func resolveDestCols(schema bigquery.Schema, names []string) ([]*bigquery.FieldSchema, error) {
	cols := make([]*bigquery.FieldSchema, len(names))
	nameOf := make(map[*bigquery.FieldSchema]string, len(names))
	for i, name := range names {
		matches := matchDestCols(schema, name)
		switch len(matches) {
		case 0:
			return nil, errz.Errorf("bigquery: no column matches {%s}", name)
		case 1:
		default:
			matched := make([]string, len(matches))
			for j, f := range matches {
				matched[j] = "{" + f.Name + "}"
			}
			return nil, errz.Errorf("bigquery: {%s} matches more than one column: %s", name, strings.Join(matched, ", "))
		}

		col := matches[0]
		if other, ok := nameOf[col]; ok {
			return nil, errz.Errorf("bigquery: {%s} and {%s} both match column {%s}", other, name, col.Name)
		}
		nameOf[col] = name
		cols[i] = col
	}
	return cols, nil
}

// matchDestCols returns the columns of schema that name could mean, by the
// first of these rules that finds any:
//
//  1. The column has that name.
//  2. The column was created for name: its description is name, and its own name
//     is what destColNames could have made of it.
//  3. The column has that name, ignoring case.
//  4. The column has the cleaned name, ignoring case, and wasn't created for
//     another name. Such a column with a suffix is then a match too.
func matchDestCols(schema bigquery.Schema, name string) []*bigquery.FieldSchema {
	cleaned := cleanColName(name)
	for _, isMatch := range []func(f *bigquery.FieldSchema) bool{
		func(f *bigquery.FieldSchema) bool { return f.Name == name },
		func(f *bigquery.FieldSchema) bool { return name != "" && createdFor(f) == name },
		func(f *bigquery.FieldSchema) bool { return strings.EqualFold(f.Name, name) },
	} {
		if matches := filterCols(schema, isMatch); len(matches) > 0 {
			return matches
		}
	}

	matches := filterCols(schema, func(f *bigquery.FieldSchema) bool {
		return createdFor(f) == "" && isCleanedForm(f.Name, cleaned)
	})
	if !slices.ContainsFunc(matches, func(f *bigquery.FieldSchema) bool { return strings.EqualFold(f.Name, cleaned) }) {
		// A suffix alone doesn't make a column a match.
		return nil
	}
	return matches
}

// filterCols returns the columns of schema for which keep returns true.
func filterCols(schema bigquery.Schema, keep func(f *bigquery.FieldSchema) bool) []*bigquery.FieldSchema {
	var cols []*bigquery.FieldSchema
	for _, f := range schema {
		if keep(f) {
			cols = append(cols, f)
		}
	}
	return cols
}

// createdFor returns the name that sq created column f for, if that differs from
// f's own. It's f's description, unless that can't be the source of f's name,
// because someone wrote it by hand. If there's no such name, createdFor returns
// an empty string.
func createdFor(f *bigquery.FieldSchema) string {
	if f.Description == f.Name || !isCleanedForm(f.Name, cleanColName(f.Description)) {
		return ""
	}
	return f.Description
}

// nameSuffixRe matches a suffix that destColNames adds.
var nameSuffixRe = regexp.MustCompile(`_[1-9][0-9]*$`)

// isCleanedForm returns true if stored is cleaned, with or without a suffix from
// destColNames. Case is ignored.
func isCleanedForm(stored, cleaned string) bool {
	return strings.EqualFold(stored, cleaned) ||
		strings.EqualFold(nameSuffixRe.ReplaceAllString(stored, ""), cleaned)
}

// rejectRange returns a driver.FeatureUnavailableError if a column of schema is
// a RANGE, or has one inside it. BigQuery fails any load into a table with such
// a column, even if the rows don't have it, and its error doesn't say why.
func rejectRange(schema bigquery.Schema) error {
	for _, f := range schema {
		if hasRange(f) {
			return unavailable(fmt.Sprintf("insert into a table with column {%s} of type %s", f.Name, typeName(f)),
				driver.ReasonDBMS)
		}
	}
	return nil
}

// hasRange returns true if f is a RANGE, or has one inside it.
func hasRange(f *bigquery.FieldSchema) bool {
	return f.Type == bigquery.RangeFieldType || slices.ContainsFunc(f.Schema, hasRange)
}

// rowEncoder encodes records as the JSON lines of a load job.
//
// It returns an error for a value that BigQuery would change silently, such as
// a decimal with too many digits. BigQuery reports most other bad values itself.
type rowEncoder struct {
	cols []*bigquery.FieldSchema
}

// newRowEncoder returns an encoder for records whose values are for cols, in
// that order. It returns a driver.FeatureUnavailableError if one of cols can't
// be written.
func newRowEncoder(cols []*bigquery.FieldSchema) (*rowEncoder, error) {
	if err := rejectRange(cols); err != nil {
		return nil, err
	}
	for _, f := range cols {
		if kindFromTypeName(typeName(f)) == kind.Unknown {
			return nil, unavailable(fmt.Sprintf("insert into column {%s} of type %s", f.Name, typeName(f)),
				driver.ReasonDriver)
		}
	}
	return &rowEncoder{cols: cols}, nil
}

// append appends rec to dst as one line of JSON. If it returns an error, that
// names the column, and dst is returned as it was.
func (e *rowEncoder) append(dst []byte, rec []any) ([]byte, error) {
	if len(rec) != len(e.cols) {
		return dst, errz.Errorf("bigquery: row has %d values for %d columns", len(rec), len(e.cols))
	}

	buf := bytes.NewBuffer(dst)
	buf.WriteByte('{')
	sep := ""
	for i, v := range rec {
		f := e.cols[i]
		if b, ok := v.([]byte); ok && b == nil {
			v = nil
		}
		if v == nil && f.Type == bigquery.JSONFieldType && !f.Repeated {
			// BigQuery would read null as JSON's own null, which isn't NULL. A column
			// without a key is NULL, even if the column has a default.
			continue
		}

		buf.WriteString(sep)
		sep = ","
		if err := writeJSONScalar(buf, f.Name); err != nil {
			return dst, err
		}
		buf.WriteByte(':')
		if err := encodeValue(buf, f, v); err != nil {
			return dst, errz.Wrapf(err, "bigquery: column {%s} of type %s", f.Name, typeName(f))
		}
	}
	buf.WriteString("}\n")
	return buf.Bytes(), nil
}

// encodeValue writes v, a record's value for column f, to buf as JSON.
func encodeValue(buf *bytes.Buffer, f *bigquery.FieldSchema, v any) error {
	if v == nil {
		buf.WriteString("null")
		return nil
	}
	if f.Repeated {
		return embedJSON(buf, f, v)
	}

	switch f.Type { //nolint:exhaustive
	case bigquery.RecordFieldType, bigquery.JSONFieldType:
		return embedJSON(buf, f, v)
	case bigquery.IntegerFieldType, bigquery.FloatFieldType, bigquery.NumericFieldType, bigquery.BigNumericFieldType:
		return encodeNumber(buf, f, v)
	case bigquery.BooleanFieldType:
		return encodeBool(buf, v)
	case bigquery.BytesFieldType:
		return encodeBytes(buf, v)
	case bigquery.DateFieldType, bigquery.TimeFieldType, bigquery.DateTimeFieldType, bigquery.TimestampFieldType:
		return encodeTime(buf, f, v)
	}

	// STRING, GEOGRAPHY and INTERVAL.
	s, err := textOf(v)
	if err != nil {
		return err
	}
	if f.Type == bigquery.IntervalFieldType {
		if s, err = isoInterval(s); err != nil {
			return err
		}
	}
	return writeJSONScalar(buf, s)
}

// errValueType returns the error for a value whose type can't be written to the
// column.
func errValueType(v any) error {
	return errz.Errorf("unsupported value type {%T}", v)
}

// textOf returns the text of v, a record's value. It's the text that a query
// parameter for a STRING has.
func textOf(v any) (string, error) {
	arg, _, err := normalizeArg(v)
	if err != nil {
		return "", err
	}
	s := argText(typeString, arg)
	if !utf8.ValidString(s) {
		return "", errz.New("the text is invalid UTF-8")
	}
	return s, nil
}

// encodeNumber writes v to buf for the number column f.
func encodeNumber(buf *bytes.Buffer, f *bigquery.FieldSchema, v any) error {
	n, isFloat := v.(float64)
	if isFloat && f.Type == bigquery.FloatFieldType {
		return writeJSON(buf, f, n, false)
	}

	var d decimal.Decimal
	switch v := v.(type) {
	case int64:
		d = decimal.NewFromInt(v)
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return errNotFit(f, stringz.FormatFloat(v))
		}
		if f.Type == bigquery.IntegerFieldType && v == math.Trunc(v) && v >= math.MinInt64 && v < math.MaxInt64 {
			// Its shortest text can be another integer.
			d = decimal.NewFromInt(int64(v))
		} else {
			d = decimal.NewFromFloat(v)
		}
	case decimal.Decimal:
		d = v
	case string:
		if f.Type == bigquery.FloatFieldType && isNonFinite(v) {
			return writeJSONScalar(buf, v)
		}
		var err error
		if d, err = parseDecimal(v); err != nil {
			return err
		}
	default:
		return errValueType(v)
	}
	if !numberFits(f, d) {
		return errNotFit(f, d.String())
	}

	switch f.Type { //nolint:exhaustive
	case bigquery.FloatFieldType:
		// The nearest FLOAT64, as its shortest text.
		return writeJSONScalar(buf, d.InexactFloat64())
	case bigquery.IntegerFieldType:
		// A string, as for a decimal, since a JSON number may lose digits.
		return writeJSONScalar(buf, d.StringFixed(0))
	default:
		return writeJSONScalar(buf, d.StringFixed(stringz.DecimalPlaces(d)))
	}
}

// parseDecimal returns the number that s holds.
func parseDecimal(s string) (decimal.Decimal, error) {
	d, err := decimal.NewFromString(strings.TrimSpace(s))
	if err != nil {
		return d, errz.Errorf("invalid number {%s}", s)
	}
	return d, nil
}

// isNonFinite returns true if s is the text of a FLOAT64 that isn't a finite
// number.
func isNonFinite(s string) bool {
	return s == "NaN" || s == "Infinity" || s == "-Infinity"
}

// errNotFit returns the error for a number that f's type can't hold: see
// numberFits.
func errNotFit(f *bigquery.FieldSchema, value string) error {
	return errz.Errorf("value {%s} doesn't fit %s", value, typeName(f))
}

// maxBigNumeric is the magnitude that a BIGNUMERIC without a precision must be
// below, 2^255 / 10^38.
var maxBigNumeric = decimal.NewFromBigInt(new(big.Int).Lsh(big.NewInt(1), 255), -38)

// numberFits returns true if a value of f's type, or a number in it if that's
// JSON, can hold d without losing a digit. BigQuery rounds a value for
// NUMERIC(5,2), or in JSON, without an error. A FLOAT64 is approximate by
// nature, so any d fits that doesn't become infinite.
func numberFits(f *bigquery.FieldSchema, d decimal.Decimal) bool {
	// Trailing zeros aren't a loss.
	d = d.Normalize()
	places := int64(stringz.DecimalPlaces(d))
	var whole int64 // The number of digits before the decimal point.
	if !d.IsZero() {
		whole = max(0, int64(d.NumDigits())+int64(d.Exponent()))
	}

	switch f.Type { //nolint:exhaustive
	case bigquery.FloatFieldType:
		return !math.IsInf(d.InexactFloat64(), 0)
	case bigquery.IntegerFieldType:
		return places == 0 && whole <= 19 && d.BigInt().IsInt64()
	case bigquery.NumericFieldType, bigquery.BigNumericFieldType:
		switch {
		case f.Precision > 0:
			return places <= f.Scale && whole <= f.Precision-f.Scale
		case f.Type == bigquery.NumericFieldType:
			return places <= 9 && whole <= 29
		default:
			return places <= 38 && whole <= 39 && d.Abs().LessThan(maxBigNumeric)
		}
	case bigquery.JSONFieldType:
		// A number in JSON is an INT64, a UINT64 or a FLOAT64.
		if places == 0 && whole <= 20 && (d.BigInt().IsInt64() || d.BigInt().IsUint64()) {
			return true
		}
		// A FLOAT64 holds few decimals exactly, but does return one that has up to
		// about 16 digits as it was.
		_, exact := d.Float64()
		return exact || stringz.DecimalFloatOK(d)
	default:
		return false // Not a number type.
	}
}

// encodeBool writes v to buf for a BOOL column.
func encodeBool(buf *bytes.Buffer, v any) error {
	switch v := v.(type) {
	case bool:
		return writeJSONScalar(buf, v)
	case int64:
		// SQLite has no bool type, and stores a flag as 0 or 1.
		if v != 0 && v != 1 {
			return errz.Errorf("value {%d} isn't 0 or 1", v)
		}
		return writeJSONScalar(buf, v == 1)
	case string:
		b, err := stringz.ParseBool(v)
		if err != nil {
			return err
		}
		return writeJSONScalar(buf, b)
	default:
		return errValueType(v)
	}
}

// encodeBytes writes v to buf for a BYTES column.
func encodeBytes(buf *bytes.Buffer, v any) error {
	switch v := v.(type) {
	case []byte:
		return writeJSONScalar(buf, base64.StdEncoding.EncodeToString(v))
	case string:
		return writeJSONScalar(buf, base64.StdEncoding.EncodeToString([]byte(v)))
	default:
		return errValueType(v)
	}
}

// encodeTime writes v to buf for f, a column of type DATE, TIME, DATETIME or
// TIMESTAMP. A DATETIME, which has no zone, gets v's time in UTC, as a TIMESTAMP
// does. A DATE and a TIME get v's own date and clock time, because the date in
// another zone can be a different day. Digits finer than a microsecond are
// dropped.
func encodeTime(buf *bytes.Buffer, f *bigquery.FieldSchema, v any) error {
	switch v := v.(type) {
	case string:
		if err := checkTimeText(f, v); err != nil {
			return err
		}
		if f.Type == bigquery.TimeFieldType {
			v = cutTimeText(v)
		}
		return writeJSONScalar(buf, v)
	case time.Time:
		if f.Type == bigquery.TimeFieldType {
			return writeJSONScalar(buf, timeText(typeTime, v))
		}
		if f.Type != bigquery.DateFieldType {
			v = v.UTC()
		}
		if v.Year() < 1 || v.Year() > 9999 {
			return errz.Errorf("value {%s} is out of range", v.Format(time.RFC3339Nano))
		}

		switch f.Type { //nolint:exhaustive
		case bigquery.DateFieldType:
			if h, m, s := v.Clock(); h != 0 || m != 0 || s != 0 || v.Nanosecond() != 0 {
				return errz.Errorf("value {%s} has a time of day", v.Format(time.RFC3339Nano))
			}
			return writeJSONScalar(buf, timeText(typeDate, v))
		case bigquery.TimestampFieldType:
			return writeJSONScalar(buf, timeText(typeDatetime, v)+"Z")
		default:
			return writeJSONScalar(buf, timeText(typeDatetime, v))
		}
	default:
		return errValueType(v)
	}
}

// timestampRe matches the start of a TIMESTAMP's text.
var timestampRe = regexp.MustCompile(`^\s*\d{4}-\d{1,2}-\d{1,2}`)

// checkTimeText returns an error if s is text that BigQuery would store as a
// different time in f, a column of type DATE, TIME, DATETIME or TIMESTAMP. It
// reads a number, such as 20240101, as seconds since 1970, and moves a leap
// second to the next minute. It rejects other text that isn't valid.
func checkTimeText(f *bigquery.FieldSchema, s string) error {
	if f.Type == bigquery.TimestampFieldType && !timestampRe.MatchString(s) {
		return errz.Errorf("invalid TIMESTAMP value {%s}", s)
	}
	if strings.Contains(s, ":60") {
		return errz.Errorf("value {%s} has a leap second", s)
	}
	return nil
}

// isoInterval returns s, an INTERVAL in BigQuery's text form, in the ISO 8601
// form that a load job needs. Each part has its own sign: "-0-1 3 -0:30:0"
// becomes "P-1M3DT-30M".
func isoInterval(s string) (string, error) {
	v, err := rawInterval(s)
	if err != nil {
		return "", err
	}
	iv, _ := v.(*bigquery.IntervalValue) // The only type that rawInterval returns.

	part := func(n int32, unit string) string {
		if n == 0 {
			return ""
		}
		return strconv.Itoa(int(n)) + unit
	}
	date := part(iv.Years, "Y") + part(iv.Months, "M") + part(iv.Days, "D")
	clock := part(iv.Hours, "H") + part(iv.Minutes, "M")
	if iv.Seconds != 0 || iv.SubSecondNanos != 0 {
		// A decimal keeps the sign of a fraction of a second.
		secs := decimal.NewFromInt32(iv.Seconds).Add(decimal.New(int64(iv.SubSecondNanos), -9))
		clock += secs.String() + "S"
	}
	switch {
	case clock != "":
		return "P" + date + "T" + clock, nil
	case date != "":
		return "P" + date, nil
	default:
		return "PT0S", nil
	}
}

// embedJSON writes v, whose text must be JSON, to buf on one line, for f, a
// column of type JSON, ARRAY or STRUCT.
func embedJSON(buf *bytes.Buffer, f *bigquery.FieldSchema, v any) error {
	s, err := textOf(v)
	if err != nil {
		return err
	}
	if err = json.Compact(buf, []byte(s)); err != nil {
		return errz.Wrap(err, "invalid JSON")
	}

	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var decoded any
	if err = dec.Decode(&decoded); err != nil {
		return errz.Wrap(err, "invalid JSON")
	}
	return checkNested(f, decoded)
}

// checkNested returns an error if v, decoded from the JSON for f, has a value
// that BigQuery would change silently. Anything that doesn't match f's type is
// left for BigQuery to reject.
func checkNested(f *bigquery.FieldSchema, v any) error {
	switch v := v.(type) {
	case []any:
		for _, elem := range v {
			if err := checkNested(f, elem); err != nil {
				return err
			}
		}
		return nil
	case map[string]any:
		for key, val := range v {
			sub := f // For JSON, which has no fields.
			if f.Type == bigquery.RecordFieldType {
				i := slices.IndexFunc(f.Schema, func(sub *bigquery.FieldSchema) bool {
					return strings.EqualFold(sub.Name, key)
				})
				if i < 0 {
					continue
				}
				sub = f.Schema[i]
			}
			if err := checkNested(sub, val); err != nil {
				return err
			}
		}
		return nil
	case json.Number:
		return checkNestedText(f, v.String())
	case string:
		if f.Type == bigquery.JSONFieldType {
			return nil
		}
		return checkNestedText(f, v)
	default:
		return nil
	}
}

// checkNestedText is checkNested for the text of a number or string.
func checkNestedText(f *bigquery.FieldSchema, s string) error {
	switch f.Type { //nolint:exhaustive
	case bigquery.FloatFieldType, bigquery.NumericFieldType, bigquery.BigNumericFieldType, bigquery.JSONFieldType:
		if f.Type == bigquery.FloatFieldType && isNonFinite(s) {
			return nil
		}
		d, err := parseDecimal(s)
		if err != nil {
			return err
		}
		if !numberFits(f, d) {
			elem := *f
			elem.Repeated = false
			return errNotFit(&elem, s)
		}
	case bigquery.DateFieldType, bigquery.TimeFieldType, bigquery.DateTimeFieldType, bigquery.TimestampFieldType:
		return checkTimeText(f, s)
	}
	return nil
}

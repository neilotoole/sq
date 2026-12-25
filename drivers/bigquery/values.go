package bigquery

import (
	"bytes"
	"context"
	sqldriver "database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strings"
	"time"

	"cloud.google.com/go/bigquery"
	"cloud.google.com/go/civil"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/sqlz"
)

// typeName returns the GoogleSQL name of f's type, with its type parameters,
// such as "NUMERIC(5,2)" or "ARRAY<STRUCT<x INT64>>". The BigQuery API reports
// legacy names, such as INTEGER and RECORD.
func typeName(f *bigquery.FieldSchema) string {
	name := string(f.Type)
	switch f.Type { //nolint:exhaustive
	case bigquery.IntegerFieldType:
		name = "INT64"
	case bigquery.FloatFieldType:
		name = "FLOAT64"
	case bigquery.BooleanFieldType:
		name = "BOOL"
	case bigquery.StringFieldType, bigquery.BytesFieldType:
		if f.MaxLength > 0 {
			name = fmt.Sprintf("%s(%d)", name, f.MaxLength)
		}
	case bigquery.NumericFieldType, bigquery.BigNumericFieldType:
		if f.Precision > 0 {
			name = fmt.Sprintf("%s(%d,%d)", name, f.Precision, f.Scale)
		}
	case bigquery.RecordFieldType:
		fields := make([]string, len(f.Schema))
		for i, sub := range f.Schema {
			fields[i] = sub.Name + " " + typeName(sub)
		}
		name = "STRUCT<" + strings.Join(fields, ", ") + ">"
	case bigquery.RangeFieldType:
		if f.RangeElementType != nil {
			name += "<" + string(f.RangeElementType.Type) + ">"
		}
	}

	if f.Repeated {
		return "ARRAY<" + name + ">"
	}
	return name
}

// kindOf returns the kind of f's values. An unknown type logs a warning and
// returns kind.Unknown.
func kindOf(ctx context.Context, f *bigquery.FieldSchema) kind.Kind {
	return kindOfColumn(ctx, decodeName(f.Name), typeName(f))
}

// kindOfColumn is kindOf for a column with the given name and type name.
func kindOfColumn(ctx context.Context, name, typName string) kind.Kind {
	knd := kindFromTypeName(typName)
	if knd == kind.Unknown {
		lg.FromContext(ctx).Warn("Unknown BigQuery column type: using kind.Unknown", lga.Col, name, lga.DBType, typName)
	}
	return knd
}

// kindFromTypeName returns the kind for a type name as returned by typeName.
// Type parameters and type arguments are ignored. An unknown name returns
// kind.Unknown.
func kindFromTypeName(name string) kind.Kind {
	if i := strings.IndexAny(name, "(<"); i >= 0 {
		name = name[:i]
	}

	switch name {
	case "INT64":
		return kind.Int
	case "FLOAT64":
		return kind.Float
	case "NUMERIC", "BIGNUMERIC":
		return kind.Decimal
	case "BOOL":
		return kind.Bool
	case "STRING":
		return kind.Text
	case "BYTES":
		return kind.Bytes
	case "DATE":
		return kind.Date
	case "TIME":
		return kind.Time
	case "DATETIME", "TIMESTAMP":
		return kind.Datetime
	case "JSON", "ARRAY", "STRUCT", "INTERVAL", "GEOGRAPHY", "RANGE":
		// toDriverValue returns these as text.
		return kind.Text
	default:
		return kind.Unknown
	}
}

// scanType returns the scan type for knd. Every scan type accepts NULL.
func scanType(knd kind.Kind) reflect.Type {
	switch knd { //nolint:exhaustive
	case kind.Int:
		return sqlz.RTypeNullInt64
	case kind.Float:
		return sqlz.RTypeNullFloat64
	case kind.Decimal:
		return sqlz.RTypeNullDecimal
	case kind.Bool:
		return sqlz.RTypeNullBool
	case kind.Date, kind.Datetime, kind.Time:
		return sqlz.RTypeNullTime
	case kind.Bytes:
		return sqlz.RTypeBytes
	default:
		return sqlz.RTypeNullString
	}
}

// toDriverValue converts v, a value of field f as returned by Google's client,
// to a value that database/sql accepts. A decimal becomes its exact text, and
// an array or struct becomes JSON text. A DATE, TIME or DATETIME becomes a
// time.Time in UTC, a TIME on 0001-01-01.
func toDriverValue(f *bigquery.FieldSchema, v bigquery.Value) (sqldriver.Value, error) {
	if v == nil {
		return nil, nil //nolint:nilnil
	}

	got, err := convertValue(f, v)
	if err != nil {
		return nil, errz.Wrapf(err, "bigquery: column {%s}", decodeName(f.Name))
	}
	return got, nil
}

// convertValue is toDriverValue for a non-nil v.
func convertValue(f *bigquery.FieldSchema, v bigquery.Value) (sqldriver.Value, error) {
	if f.Repeated || f.Type == bigquery.RecordFieldType {
		buf := &bytes.Buffer{}
		if err := writeJSON(buf, f, v, f.Repeated); err != nil {
			return nil, err
		}
		return buf.String(), nil
	}

	switch v := v.(type) {
	case int64, float64, bool, string, []byte, time.Time:
		return v, nil
	case *big.Rat:
		return decimalText(v)
	case civil.Date:
		return v.In(time.UTC), nil
	case civil.DateTime:
		return v.In(time.UTC), nil
	case civil.Time:
		return time.Date(1, time.January, 1, v.Hour, v.Minute, v.Second, v.Nanosecond, time.UTC), nil
	case *bigquery.IntervalValue:
		return intervalText(v), nil
	case *bigquery.RangeValue:
		return rangeText(v)
	default:
		return nil, errz.Errorf("unhandled value type {%T}", v)
	}
}

// writeJSON writes v, a value of field f, to buf as JSON. If repeated is true,
// v is an array of f's type.
func writeJSON(buf *bytes.Buffer, f *bigquery.FieldSchema, v bigquery.Value, repeated bool) error {
	if v == nil {
		buf.WriteString("null")
		return nil
	}

	if repeated || f.Type == bigquery.RecordFieldType {
		elems, ok := v.([]bigquery.Value)
		if !ok {
			return errz.Errorf("unhandled value type {%T} for %s", v, typeName(f))
		}
		if repeated {
			return writeJSONArray(buf, f, elems)
		}
		return writeJSONObject(buf, f, elems)
	}

	switch v := v.(type) {
	case string:
		if f.Type == bigquery.JSONFieldType {
			// Already JSON: embed it, don't quote it.
			buf.WriteString(v)
			return nil
		}
		return writeJSONScalar(buf, v)
	case int64, bool, time.Time:
		return writeJSONScalar(buf, v)
	case float64:
		// JSON has no NaN or infinity. Use the strings that BigQuery's
		// TO_JSON_STRING does.
		switch {
		case math.IsNaN(v):
			return writeJSONScalar(buf, "NaN")
		case math.IsInf(v, 1):
			return writeJSONScalar(buf, "Infinity")
		case math.IsInf(v, -1):
			return writeJSONScalar(buf, "-Infinity")
		}
		return writeJSONScalar(buf, v)
	case []byte:
		return writeJSONScalar(buf, base64.StdEncoding.EncodeToString(v))
	case *big.Rat:
		// A JSON number, written directly so that it keeps every digit.
		s, err := decimalText(v)
		buf.WriteString(s)
		return err
	case civil.Date:
		return writeJSONScalar(buf, v.String())
	case civil.Time:
		return writeJSONScalar(buf, bigquery.CivilTimeString(v))
	case civil.DateTime:
		return writeJSONScalar(buf, v.Date.String()+"T"+bigquery.CivilTimeString(v.Time))
	case *bigquery.IntervalValue:
		return writeJSONScalar(buf, intervalText(v))
	case *bigquery.RangeValue:
		s, err := rangeText(v)
		if err != nil {
			return err
		}
		return writeJSONScalar(buf, s)
	default:
		return errz.Errorf("unhandled value type {%T}", v)
	}
}

// writeJSONArray writes elems, the elements of an array of f's type.
func writeJSONArray(buf *bytes.Buffer, f *bigquery.FieldSchema, elems []bigquery.Value) error {
	buf.WriteByte('[')
	for i, elem := range elems {
		if i > 0 {
			buf.WriteString(", ")
		}
		if err := writeJSON(buf, f, elem, false); err != nil {
			return err
		}
	}
	buf.WriteByte(']')
	return nil
}

// writeJSONObject writes elems, the field values of the struct f.
func writeJSONObject(buf *bytes.Buffer, f *bigquery.FieldSchema, elems []bigquery.Value) error {
	if len(elems) != len(f.Schema) {
		return errz.Errorf("struct has %d values for %d fields", len(elems), len(f.Schema))
	}

	buf.WriteByte('{')
	for i, sub := range f.Schema {
		if i > 0 {
			buf.WriteString(", ")
		}
		if err := writeJSONScalar(buf, sub.Name); err != nil {
			return err
		}
		buf.WriteString(": ")
		if err := writeJSON(buf, sub, elems[i], sub.Repeated); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

// writeJSONScalar writes v without HTML escaping.
func writeJSONScalar(buf *bytes.Buffer, v any) error {
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return errz.Err(err)
	}
	buf.Truncate(buf.Len() - 1) // Encode appends a newline.
	return nil
}

// decimalText returns every digit of r. It returns an error if r has no finite
// decimal form, which no NUMERIC or BIGNUMERIC value lacks.
func decimalText(r *big.Rat) (string, error) {
	digits, exact := r.FloatPrec()
	if !exact {
		return "", errz.Errorf("value {%s} isn't a finite decimal", r)
	}
	return r.FloatString(digits), nil
}

// intervalText returns iv in BigQuery's text form, "[sign]Y-M [sign]D
// [sign]H:M:S[.F]". IntervalValue.String isn't used: it drops the sign when
// the years or hours are zero, and garbles a negative fraction.
func intervalText(iv *bigquery.IntervalValue) string {
	var ymSign, timeSign string
	if iv.Years < 0 || iv.Months < 0 {
		ymSign = "-"
	}
	if iv.Hours < 0 || iv.Minutes < 0 || iv.Seconds < 0 || iv.SubSecondNanos < 0 {
		timeSign = "-"
	}
	abs := func(n int32) int64 { return max(int64(n), -int64(n)) }

	s := fmt.Sprintf("%s%d-%d %d %s%d:%d:%d", ymSign, abs(iv.Years), abs(iv.Months), iv.Days,
		timeSign, abs(iv.Hours), abs(iv.Minutes), abs(iv.Seconds))
	return s + fractionText(abs(iv.SubSecondNanos))
}

// fractionText returns the fraction of a second as BigQuery's CAST to STRING
// writes it: nothing if zero, 3 digits if that's exact, else 6. BigQuery's
// precision is the microsecond, but the client's parsing of an INTERVAL can be
// 1ns short of it, so nanos is rounded.
func fractionText(nanos int64) string {
	switch micros := (nanos + 500) / 1000; {
	case micros == 0:
		return ""
	case micros%1000 == 0:
		return fmt.Sprintf(".%03d", micros/1000)
	default:
		return fmt.Sprintf(".%06d", micros)
	}
}

// rangeText returns v in BigQuery's text form, such as
// "[2024-01-01, UNBOUNDED)".
func rangeText(v *bigquery.RangeValue) (string, error) {
	start, err := rangeEndText(v.Start)
	if err != nil {
		return "", err
	}
	end, err := rangeEndText(v.End)
	if err != nil {
		return "", err
	}
	return "[" + start + ", " + end + ")", nil
}

// secondsText returns the date and time of t, with its fraction of a second.
func secondsText(t time.Time) string {
	return t.Format(time.DateTime) + fractionText(int64(t.Nanosecond()))
}

// rangeEndText returns the text of one end of a range. A nil v is an open end.
func rangeEndText(v bigquery.Value) (string, error) {
	switch v := v.(type) {
	case nil:
		return "UNBOUNDED", nil
	case civil.Date:
		return v.String(), nil
	case civil.DateTime:
		return secondsText(v.In(time.UTC)), nil
	case time.Time:
		return secondsText(v.UTC()) + "+00", nil
	default:
		return "", errz.Errorf("unhandled range value type {%T}", v)
	}
}
